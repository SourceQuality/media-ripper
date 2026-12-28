package pipeline

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/selector"
)

// logFFmpeg replaces ffmpeg and returns the file its calls are logged to.
func logFFmpeg(t *testing.T, e *env) (log string) {
	t.Helper()
	dir := t.TempDir()
	ff := filepath.Join(dir, "ffmpeg")
	if err := os.WriteFile(ff, []byte(fakeBlurayFFmpeg), 0o755); err != nil {
		t.Fatal(err)
	}
	e.m.deps.FFmpeg = ff
	log = filepath.Join(dir, "calls")
	t.Setenv("FAKE_FFMPEG_LOG", log)
	return log
}

func callsIn(log string) []string {
	b, _ := os.ReadFile(log)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// A disc held for a person has left the drive: its stills and previews come
// from the ripped files, whatever the kind of disc (this one is a DVD).
func TestPreviewsWhileCheckingTitles(t *testing.T) {
	e, _ := sonarrEnv(t, sonarrOpts{})
	e.cfg.Arr.ImportPolicy = PolicyConfident
	e.m.SetConfig(e.cfg)
	log := logFFmpeg(t, e)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	e.drv.insert("fp-friends-2", "FRIENDS_S1_D2")
	j := e.waitDone(t)
	if j.Stage != StageReview {
		t.Fatalf("stage = %s, want review", j.Stage)
	}
	file := j.Outputs[0].Path
	for range 2 {
		img, err := e.m.Thumbnail(ctx, j.ID, j.Outputs[0].TitleID, 0)
		if err != nil || string(img) != "JPEGDATA" {
			t.Fatalf("still %q %v", img, err)
		}
	}
	// A third of the way into 22:10, and only made once.
	if c := callsIn(log); len(c) != 1 || !strings.Contains(c[0], "-ss 443 -i file:"+file) {
		t.Fatalf("calls: %q", c)
	}
	var vid bytes.Buffer
	if err := e.m.Preview(ctx, j.ID, j.Outputs[0].TitleID, 90*time.Second, &vid); err != nil || vid.String() != "MP4DATA" {
		t.Fatalf("preview %q %v", vid.String(), err)
	}
	if c := callsIn(log); len(c) != 2 || !strings.Contains(c[1], "-ss 90 -i file:"+file) || strings.Contains(c[1], "bluray:") {
		t.Fatalf("calls: %q", c)
	}
	// The titles that were left out have no file.
	if _, err := e.m.Thumbnail(ctx, j.ID, 3, 0); err == nil {
		t.Fatal("a still of a title that was not ripped")
	}
	if _, err := e.m.Thumbnail(ctx, "20000101-000000-000", 1, 0); err == nil {
		t.Fatal("a still of an unknown disc")
	}
	// The other stills are taken elsewhere in the title.
	if img, err := e.m.Thumbnail(ctx, j.ID, j.Outputs[0].TitleID, 3); err != nil || string(img) != "JPEGDATA" {
		t.Fatalf("another still %q %v", img, err)
	}
	if c := callsIn(log); len(c) != 3 || strings.Contains(c[2], "-ss 443 ") {
		t.Fatalf("calls: %q", c)
	}
	if _, err := e.m.Thumbnail(ctx, j.ID, j.Outputs[0].TitleID, 99); err == nil {
		t.Fatal("a still from nowhere")
	}

	// Importing ends a preview that has the file open, then moves the file.
	t.Setenv("FAKE_FFMPEG_SLOW", "30")
	playing := make(chan error, 1)
	go func() { playing <- e.m.Preview(ctx, j.ID, j.Outputs[0].TitleID, 0, &bytes.Buffer{}) }()
	for len(callsIn(log)) < 4 {
		time.Sleep(5 * time.Millisecond)
	}
	start := time.Now()
	done, err := e.m.ApproveReview(ctx, j.ID, nil)
	if err != nil || len(done.Warnings) != 0 || time.Since(start) > 8*time.Second {
		t.Fatalf("approved in %s: %v %v", time.Since(start), err, done.Warnings)
	}
	select {
	case <-playing:
	case <-time.After(time.Second):
		t.Fatal("still playing after the import")
	}
	if _, err := os.Stat(e.m.previewDir(j.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stills kept after the import: %v", err)
	}
	if err := e.m.Preview(ctx, j.ID, j.Outputs[0].TitleID, 0, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "moved to the library") {
		t.Fatalf("preview of a file that is gone: %v", err)
	}
	if len(e.m.fileReads) != 0 {
		t.Fatalf("left behind: %v", e.m.fileReads)
	}
}

// Without Radarr and Sonarr nothing is held; the files can still be played.
func TestPreviewOfADeliveredFile(t *testing.T) {
	uhd := strings.Replace(movieInfo, "1920x1080", "3840x2160", 1)
	e := setup(t, uhd, fakeProvider{matrixID()})
	log := logFFmpeg(t, e)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	j := e.waitDone(t)
	if err := e.m.Preview(ctx, j.ID, 0, 0, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	// 4K is too heavy to convert whole: its keyframes are.
	if c := callsIn(log); !strings.Contains(c[len(c)-1], "-skip_frame nokey -ss 0 -i file:"+j.Outputs[0].Path) {
		t.Fatalf("calls: %q", c)
	}
	if _, err := e.m.Thumbnail(ctx, j.ID, 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(e.m.previewDir(j.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stills of a finished disc are kept: %v", err)
	}
	if err := os.Remove(j.Outputs[0].Path); err != nil {
		t.Fatal(err)
	}
	if err := e.m.Preview(ctx, j.ID, 0, 0, &bytes.Buffer{}); err == nil {
		t.Fatal("preview of a deleted file")
	}
}

func TestOnlySoManyPreviewsAtOnce(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrixID()})
	log := logFFmpeg(t, e)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	j := e.waitDone(t)
	t.Setenv("FAKE_FFMPEG_SLOW", "30")
	playCtx, stop := context.WithCancel(ctx)
	ended := make(chan error, maxPlaying)
	for range maxPlaying {
		go func() { ended <- e.m.Preview(playCtx, j.ID, 0, 0, &bytes.Buffer{}) }()
	}
	for len(callsIn(log)) < maxPlaying {
		time.Sleep(5 * time.Millisecond)
	}
	third := make(chan error, 1)
	go func() { third <- e.m.Preview(ctx, j.ID, 0, 0, &bytes.Buffer{}) }()
	if err := <-third; err == nil || !strings.Contains(err.Error(), "previews reached") {
		t.Fatalf("one too many: %v", err)
	}
	stop() // the pages are closed
	for range maxPlaying {
		<-ended
	}
	t.Setenv("FAKE_FFMPEG_SLOW", "")
	if err := e.m.Preview(ctx, j.ID, 0, 0, &bytes.Buffer{}); err != nil {
		t.Fatalf("after the others were closed: %v", err)
	}
}

func TestStillsLeftByARestartAreRemoved(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrixID()})
	if err := e.st.SaveReview("held", Job{ID: "held"}); err != nil {
		t.Fatal(err)
	}
	e.m.keepStill("held", 1, 0, []byte("x"))
	e.m.keepStill("gone", 1, 0, []byte("x"))
	e.m.cleanStills()
	if _, err := os.Stat(e.m.thumbFile("held", 1, 0)); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(e.m.previewDir("gone")); err == nil {
		t.Error("kept the stills of a disc nobody waits for")
	}
}

func TestLowPriority(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	lowPriority(cmd)
	// The system call returns 20 minus the nice value.
	if p, err := syscall.Getpriority(syscall.PRIO_PROCESS, cmd.Process.Pid); err != nil || p != 1 {
		t.Errorf("nice %d, %v", 20-p, err)
	}
	if v, _, errno := syscall.Syscall(syscall.SYS_IOPRIO_GET, 1, uintptr(cmd.Process.Pid), 0); errno != 0 || v>>13 != 3 {
		t.Errorf("io class %d, %v", v>>13, errno)
	}
}

// ---- with the real ffmpeg, where it is installed ----

// sampleFilm makes a short film of the given shape with ffmpeg.
func sampleFilm(t *testing.T, name string, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	path := filepath.Join(t.TempDir(), name)
	out, err := exec.Command("ffmpeg", append(append([]string{"-hide_banner", "-loglevel", "error"}, args...), "-y", path)...).CombinedOutput()
	if err != nil {
		t.Skipf("this ffmpeg cannot make the sample: %v %s", err, out)
	}
	return path
}

var sound = []string{"-f", "lavfi", "-i", "sine=duration=6"}

func dvdSample(t *testing.T) string {
	return sampleFilm(t, "dvd: s01e01.mkv", append([]string{"-f", "lavfi", "-i", "testsrc2=size=720x480:rate=30000/1001:duration=6"}, append(sound,
		"-vf", "setsar=32/27", "-c:v", "mpeg2video", "-b:v", "4M", "-g", "15", "-flags", "+ildct+ilme", "-c:a", "ac3")...)...)
}

func bluraySample(t *testing.T) string {
	return sampleFilm(t, "bd.mkv", append([]string{"-f", "lavfi", "-i", "testsrc2=size=1920x1080:rate=24:duration=6"}, append(sound,
		"-c:v", "libx264", "-preset", "ultrafast", "-g", "24", "-pix_fmt", "yuv420p", "-c:a", "ac3")...)...)
}

func TestRealPreviewsOfFiles(t *testing.T) {
	for name, tc := range map[string]struct {
		file func(*testing.T) string
		uhd  bool
	}{"dvd": {dvdSample, false}, "blu-ray": {bluraySample, false}, "keyframes only": {bluraySample, true}} {
		t.Run(name, func(t *testing.T) {
			path := tc.file(t)
			e := setup(t, movieInfo, fakeProvider{matrixID()})
			size := "1920x1080"
			if tc.uhd {
				size = "3840x2160"
			}
			if err := e.st.SaveReview("held", Job{ID: "held", Outputs: []Output{{Path: path, TitleID: 1, Duration: 6 * time.Second}}, Titles: []TitleSummary{{ID: 1, Video: size}}}); err != nil {
				t.Fatal(err)
			}
			img, err := e.m.Thumbnail(context.Background(), "held", 1, 0)
			if err != nil {
				t.Fatal(err)
			}
			if c, err := jpeg.DecodeConfig(bytes.NewReader(img)); err != nil || c.Width != stillWidth || c.Height != stillWidth*9/16 {
				t.Errorf("still: %dx%d %v", c.Width, c.Height, err)
			}
			var vid bytes.Buffer
			if err := e.m.Preview(context.Background(), "held", 1, time.Second, &vid); err != nil {
				t.Fatal(err)
			}
			if b := vid.Bytes(); len(b) < 5000 || string(b[4:8]) != "ftyp" {
				t.Errorf("preview: %d bytes", len(b))
			}
			mp4 := filepath.Join(t.TempDir(), "p.mp4")
			if err := os.WriteFile(mp4, vid.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name,width,height,pix_fmt", "-of", "csv=p=0", mp4).CombinedOutput()
			if err != nil || !strings.Contains(string(out), "h264,960,540,yuv420p") || !strings.Contains(string(out), "aac") {
				t.Errorf("preview holds %s %v", out, err)
			}
		})
	}
}

func TestHDRStillsHaveTrueColours(t *testing.T) {
	// The same yellow as a Blu-ray has it and as a 4K disc does.
	yellow := []string{"-f", "lavfi", "-i", "color=c=0xBFBF00:size=640x360:rate=4:duration=1,format=gbrp"}
	sdr := "zscale=pin=bt709:tin=bt709:min=gbr:rin=pc:p=bt709:t=bt709:m=bt709:r=tv"
	for name, tc := range map[string]struct{ filter, format string }{
		"sdr": {sdr, "yuv420p"},
		"hdr": {sdr + ",format=yuv444p,zscale=t=linear:npl=203,format=gbrpf32le,zscale=p=bt2020:t=smpte2084:m=2020_ncl:r=tv:npl=203", "yuv420p10le"},
	} {
		t.Run(name, func(t *testing.T) {
			path := sampleFilm(t, "c.mkv", append(yellow, "-vf", tc.filter+",format="+tc.format, "-c:v", "ffv1")...)
			e := setup(t, movieInfo, fakeProvider{matrixID()})
			img, err := still(func(args ...string) *exec.Cmd { return e.m.ffmpegCmd(context.Background(), args...) }, nil, 160, "-i", path)
			if err != nil {
				t.Fatal(err)
			}
			pic, err := jpeg.Decode(bytes.NewReader(img))
			if err != nil {
				t.Fatal(err)
			}
			r, g, b, _ := pic.At(80, 45).RGBA()
			for i, d := range []int{int(r>>8) - 0xBF, int(g>>8) - 0xBF, int(b >> 8)} {
				if d < -14 || d > 14 {
					t.Errorf("colour %d is off by %d", i, d)
				}
			}
		})
	}
}

// ---- who waits for whom ----

// pausedBrowser takes nothing until its deadline is set, as a paused player.
type pausedBrowser struct {
	asked, deadline chan struct{}
	once            sync.Once
}

func newPausedBrowser() *pausedBrowser {
	return &pausedBrowser{asked: make(chan struct{}), deadline: make(chan struct{})}
}

func (p *pausedBrowser) Write([]byte) (int, error) {
	p.once.Do(func() { close(p.asked) })
	<-p.deadline
	return 0, os.ErrDeadlineExceeded
}

func (p *pausedBrowser) SetWriteDeadline(time.Time) error { close(p.deadline); return nil }

func TestPausedPlayerHoldsUpNobody(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrixID()})
	dir := t.TempDir()
	e.m.deps.FFmpeg = filepath.Join(dir, "ffmpeg")
	if err := os.WriteFile(e.m.deps.FFmpeg, []byte("#!/bin/sh\nexec cat /dev/zero\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	film := filepath.Join(dir, "film.mkv")
	if err := os.WriteFile(film, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SaveReview("held", Job{ID: "held", Outputs: []Output{{Path: film, TitleID: 1}}}); err != nil {
		t.Fatal(err)
	}
	paused, ended := newPausedBrowser(), make(chan error, 1)
	go func() { ended <- e.m.Preview(context.Background(), "held", 1, 0, paused) }()
	<-paused.asked
	start := time.Now()
	e.m.holdFiles("held")()
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("waited %s for a paused player", took)
	}
	if err := <-ended; err != nil {
		t.Error(err)
	}
}

// Files that are playing are let go of before they are handed over: when an
// import is retried, and when a film's discs are put together.
func TestPlayingEndsWhenFilesMove(t *testing.T) {
	play := func(t *testing.T, e *env, ctx context.Context, j Job) (ended func()) {
		t.Helper()
		log := logFFmpeg(t, e)
		t.Setenv("FAKE_FFMPEG_SLOW", "30")
		playing := make(chan error, 1)
		go func() { playing <- e.m.Preview(ctx, j.ID, j.Outputs[0].TitleID, 0, &bytes.Buffer{}) }()
		for callsIn(log)[0] == "" {
			select {
			case err := <-playing:
				t.Fatalf("does not play: %v", err)
			case <-time.After(5 * time.Millisecond):
			}
		}
		return func() {
			t.Helper()
			select {
			case <-playing:
			case <-time.After(2 * time.Second):
				t.Error("still playing")
			}
		}
	}
	t.Run("import", func(t *testing.T) {
		var up atomic.Bool
		e, _ := radarrEnv(t, func(r *http.Request) bool { return !up.Load() })
		waits := handoffRetryWaits
		handoffRetryWaits = nil
		defer func() { handoffRetryWaits = waits }()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go e.m.Run(ctx)
		e.drv.insert("fp-matrix", "THE_MATRIX")
		j := e.waitDone(t)
		ended := play(t, e, ctx, j)
		up.Store(true)
		if r, err := e.m.RetryImport(ctx, j.ID); err != nil || importFailed(r) {
			t.Fatalf("%+v %v", r.Outputs, err)
		}
		ended()
	})
	t.Run("join", func(t *testing.T) {
		d1, d2 := halfInfo("LONG_FILM_DISC_1", "1:40:00"), halfInfo("LONG_FILM_DISC_2", "1:47:00")
		e, _ := filmEnv(t, d1, longFilm())
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go e.m.Run(ctx)
		ended := play(t, e, ctx, e.rip(t, "fp-1", d1, "LONG_FILM_DISC_1"))
		if last := e.rip(t, "fp-2", d2, "LONG_FILM_DISC_2"); last.Part.State != partJoined {
			t.Fatalf("%+v %v", last.Part, last.Warnings)
		}
		ended()
	})
}

// A film from several discs lists files of the others too.
func TestOutputOfATitle(t *testing.T) {
	pick := func(id int, extra string) selector.Pick {
		return selector.Pick{Title: &makemkv.Title{ID: id}, Extra: extra}
	}
	film, bonus, theirs := Output{Path: "film", TitleID: 0}, Output{Path: "bonus", TitleID: 3, Extra: "Featurettes"}, Output{Path: "theirs", TitleID: 0, Extra: "Featurettes"}
	joined := Job{Selection: &selector.Selection{Picks: []selector.Pick{pick(0, ""), pick(3, "Featurettes")}}, Outputs: []Output{film, bonus, theirs}, Part: &DiscPart{Number: 2, Total: 2}}
	parts := joined
	parts.Outputs = []Output{{Path: "part1", TitleID: 0}, {Path: "part2", TitleID: 0}}
	first := parts
	first.Part = &DiscPart{Number: 1, Total: 2}
	for _, tc := range []struct {
		job   Job
		title int
		want  string
	}{
		{joined, 0, "film"}, {joined, 3, "bonus"}, {joined, 7, ""},
		{parts, 0, "part2"}, {first, 0, "part1"},
		{Job{Outputs: []Output{theirs}}, 0, "theirs"},
	} {
		if got := outputOf(tc.job, tc.title).Path; got != tc.want {
			t.Errorf("title %d: %q, want %q", tc.title, got, tc.want)
		}
	}
}
