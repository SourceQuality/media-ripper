package pipeline

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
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
		img, err := e.m.Thumbnail(ctx, j.ID, j.Outputs[0].TitleID)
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
	if _, err := e.m.Thumbnail(ctx, j.ID, 3); err == nil {
		t.Fatal("a still of a title that was not ripped")
	}
	if _, err := e.m.Thumbnail(ctx, "20000101-000000-000", 1); err == nil {
		t.Fatal("a still of an unknown disc")
	}

	// Importing ends a preview that has the file open, then moves the file.
	t.Setenv("FAKE_FFMPEG_SLOW", "30")
	playing := make(chan error, 1)
	go func() { playing <- e.m.Preview(ctx, j.ID, j.Outputs[0].TitleID, 0, &bytes.Buffer{}) }()
	for len(callsIn(log)) < 3 {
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
	if err := e.m.Preview(ctx, j.ID, j.Outputs[0].TitleID, 0, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "imported") {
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
	if _, err := e.m.Thumbnail(ctx, j.ID, 0); err != nil {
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
	if err := <-third; err == nil || !strings.Contains(err.Error(), "playing already") {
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
	e.m.keepStill("held", 1, []byte("x"))
	e.m.keepStill("gone", 1, []byte("x"))
	e.m.cleanStills()
	if _, err := os.Stat(e.m.thumbFile("held", 1)); err != nil {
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
			img, err := e.m.Thumbnail(context.Background(), "held", 1)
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
