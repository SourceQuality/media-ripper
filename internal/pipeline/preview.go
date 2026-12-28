package pipeline

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Previews of a disc being labelled are read straight from the disc by
// ffmpeg through libbluray, which MakeMKV's libmmbd decrypts for (the same
// way video players use it). One read at a time per manager: the drive
// has one head. Once a title is ripped its previews are read from the file
// instead (filepreview.go), which works for every kind of disc.

var (
	previewOnce sync.Once
	ffmpegErr   error // ffmpeg does not run
	previewErr  error // it cannot read Blu-rays
)

// previewEnv points libbluray at MakeMKV's libmmbd for decryption.
func previewEnv() []string {
	return append(os.Environ(), "LIBAACS_PATH=libmmbd", "LIBBDPLUS_PATH=libmmbd")
}

// discReader runs ffmpeg reading the disc. libmmbd starts a helper
// (makemkvcon guiserver) that inherits ffmpeg's output and outlives it, so
// the whole process group is killed when the read ends or is cancelled,
// and its pipes are not waited on past a few seconds.
func (m *Manager) discReader(ctx context.Context, args ...string) *exec.Cmd {
	cmd := m.ffmpegCmd(ctx, args...)
	cmd.Env = previewEnv()
	return cmd
}

// ffmpegCmd runs ffmpeg in a process group of its own, which is killed
// whole when ctx ends.
func (m *Manager) ffmpegCmd(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, m.ffmpeg(), args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// endGroup kills what is left of a finished read's process group.
func endGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

func (m *Manager) ffmpeg() string {
	if m.deps.FFmpeg != "" {
		return m.deps.FFmpeg
	}
	return "ffmpeg"
}

// PreviewsAvailable reports why previews cannot be made, if they cannot:
// ffmpeg needs Blu-ray (libbluray) support.
func (m *Manager) PreviewsAvailable() error {
	if err := m.PicturesAvailable(); err != nil {
		return err
	}
	if m.deps.FFmpeg != "" {
		return nil // tests
	}
	return previewErr
}

// PicturesAvailable reports why no picture can be made of a ripped file
// or a rip in progress, if none can: that takes ffmpeg, of any build.
func (m *Manager) PicturesAvailable() error {
	if m.deps.FFmpeg != "" {
		return nil // tests
	}
	previewOnce.Do(func() {
		out, err := exec.Command(m.ffmpeg(), "-hide_banner", "-protocols").Output()
		switch {
		case err != nil:
			ffmpegErr = fmt.Errorf("ffmpeg not found: %w", err)
		case !bytes.Contains(out, []byte("bluray")):
			previewErr = errors.New("ffmpeg has no Blu-ray (libbluray) support")
		}
	})
	return ffmpegErr
}

// playlistOf returns the playlist number of a title from its source
// ("00800.mpls" → 800). Titles that are a lone clip have none.
func playlistOf(source string) (int, bool) {
	name, ok := strings.CutSuffix(strings.ToLower(source), ".mpls")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(name)
	return n, err == nil
}

// labelling reports whether a job's disc waits in the drive to be labelled.
func (m *Manager) labelling(id string) bool {
	job := m.recentJob(id)
	return job != nil && job.Snapshot().Stage == StageLabelling
}

// previewTitle finds a title of a disc being labelled.
func (m *Manager) previewTitle(id string, titleID int) (*Job, TitleSummary, int, error) {
	job := m.recentJob(id)
	if job == nil || job.Snapshot().Stage != StageLabelling {
		return nil, TitleSummary{}, 0, errors.New("previews are only available while labeling")
	}
	for _, t := range job.Snapshot().Titles {
		if t.ID != titleID {
			continue
		}
		pl, ok := playlistOf(t.Source)
		if !ok {
			return nil, TitleSummary{}, 0, errors.New("no preview for clips outside a playlist")
		}
		return job, t, pl, nil
	}
	return nil, TitleSummary{}, 0, errors.New("title not found")
}

func (m *Manager) thumbFile(id string, titleID, place int) string {
	name := strconv.Itoa(titleID)
	if place > 0 {
		name += "-" + strconv.Itoa(place)
	}
	return filepath.Join(m.previewDir(id), name+".jpg")
}

// stillPlaces is where the stills of a ripped title are taken, as shares of
// its length: the title card, two from the middle, and the credits. The page
// shows the same times (PLACES in pictures.js). Place 0 is a third of the
// way in, the one still a disc in the drive gives.
var stillPlaces = []float64{1. / 3, .04, .25, .5, .985}

// Thumbnail is a still from a title, at one of stillPlaces: from the disc
// while it waits to be labelled (place 0 only: every seek costs the drive
// seconds), from the ripped file afterwards. It is made once and kept until
// the job, or its review, ends.
func (m *Manager) Thumbnail(ctx context.Context, id string, titleID, place int) ([]byte, error) {
	if place < 0 || place >= len(stillPlaces) {
		return nil, errors.New("picture not found")
	}
	if b, err := os.ReadFile(m.thumbFile(id, titleID, place)); err == nil {
		return b, nil
	}
	if !m.labelling(id) {
		return m.fileThumbnail(ctx, id, titleID, place)
	}
	if place > 0 {
		return nil, errors.New("only one picture per title while in the drive")
	}
	if err := m.PreviewsAvailable(); err != nil {
		return nil, err
	}
	job, t, pl, err := m.previewTitle(id, titleID)
	if err != nil {
		return nil, err
	}
	ctx, done := m.trackPreview(ctx)
	defer done()
	m.discRead.Lock()
	defer m.discRead.Unlock()
	if b, err := os.ReadFile(m.thumbFile(id, titleID, 0)); err == nil {
		return b, nil // made while this waited
	}
	if job.Snapshot().Stage != StageLabelling {
		return nil, errors.New("disc is no longer waiting for labels")
	}
	at := max(t.Duration/3, time.Second)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	out, err := still(func(args ...string) *exec.Cmd { return m.discReader(ctx, args...) }, nil, stillWidth,
		"-playlist", strconv.Itoa(pl), "-ss", seconds(at), "-i", "bluray:"+job.Drive)
	if err != nil {
		return nil, err
	}
	m.keepStill(id, titleID, 0, out)
	return out, nil
}

// keepStill saves a still for the next time it is asked for.
func (m *Manager) keepStill(id string, titleID, place int, jpg []byte) {
	p := m.thumbFile(id, titleID, place)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err == nil {
		_ = atomicWriteFile(p, jpg)
	}
}

// stillWidth is how wide the stills in a list are, in pixels.
const stillWidth = 480

func seconds(d time.Duration) string { return strconv.FormatFloat(d.Seconds(), 'f', 0, 64) }

// still runs ffmpeg on an input and returns the first keyframe as a JPEG.
// Keyframes only: a frame decoded without its reference is grey. started,
// if set, is called once ffmpeg runs.
func still(command func(args ...string) *exec.Cmd, started func(*exec.Cmd), width int, input ...string) ([]byte, error) {
	// Output to files, not pipes: libmmbd's helper keeps whatever ffmpeg
	// had open, and nothing should wait on it.
	tmp, err := os.MkdirTemp("", "mr-thumb-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	run := func(name string, args ...string) (jpg, log []byte, err error) {
		out := filepath.Join(tmp, name)
		errFile, err := os.Create(out + ".log")
		if err != nil {
			return nil, nil, err
		}
		cmd := command(append(args, "-f", "image2", "-c:v", "mjpeg", "-q:v", "4", "-y", out)...)
		cmd.Stderr = errFile
		if err = cmd.Start(); err == nil {
			if started != nil {
				started(cmd)
			}
			err = cmd.Wait()
		}
		errFile.Close()
		endGroup(cmd)
		jpg, _ = os.ReadFile(out)
		log, _ = os.ReadFile(out + ".log")
		return jpg, log, err
	}
	// The display shape, which on a DVD is not that of its pixels.
	shape, small := fmt.Sprintf("scale=%d:trunc(%d/dar/2)*2", width, width), filepath.Join(tmp, "small.mkv")
	one := []string{"-map", "0:v:0", "-frames:v", "1", "-vf"}
	args := append([]string{"-hide_banner", "-loglevel", "level+info", "-skip_frame", "nokey"}, input...)
	args = append(append(args, one...), shape+",setsar=1", "-f", "matroska", "-c:v", "ffv1", "-y", small)
	args = append(append(args, one...), shape+jpegColours+",setsar=1")
	jpg, log, err := run("t.jpg", args...)
	if len(jpg) == 0 {
		return nil, fmt.Errorf("ffmpeg: %v %s", err, lastLine(string(log)))
	}
	// A JPEG cannot say that it is HDR, and would look grey. When this
	// ffmpeg cannot convert it, a grey picture is better than none.
	if curve := hdrCurve(string(log)); curve != "" {
		if sdr, _, _ := run("sdr.jpg", append(append([]string{"-hide_banner", "-nostdin", "-loglevel", "level+error", "-i", small}, one...), fmt.Sprintf(toSDR, curve)+jpegColours)...); len(sdr) > 0 {
			jpg = sdr
		}
	}
	return jpg, nil
}

const (
	// jpegColours, on a scale filter, converts to the colours of a JPEG.
	jpegColours = ":out_color_matrix=bt601:out_range=pc"
	// toSDR shows HDR's 203 nits as white, and what is brighter up to about
	// 1000 without washing it out.
	toSDR = "zscale=tin=%s:min=2020_ncl:pin=bt2020:rin=tv:t=linear:npl=203,format=gbrpf32le,zscale=p=bt709,tonemap=mobius:desat=0:peak=5," +
		"zscale=t=bt709:m=bt709:r=tv,format=yuv420p,scale=in_color_matrix=bt709"
)

// hdrCurve finds in ffmpeg's log which of the HDR curves its first video
// has, or "".
func hdrCurve(log string) string {
	_, after, _ := strings.Cut(log, " Video: ")
	line, _, _ := strings.Cut(after, "\n")
	for _, curve := range []string{"smpte2084", "arib-std-b67"} {
		if strings.Contains(line, curve) {
			return curve
		}
	}
	return ""
}

// makeThumbnails prepares a still of every title while the disc waits.
func (m *Manager) makeThumbnails(ctx context.Context, job *Job) {
	if m.PreviewsAvailable() != nil {
		return
	}
	for _, t := range job.Snapshot().Titles {
		if ctx.Err() != nil || job.Snapshot().Stage != StageLabelling {
			return
		}
		if _, ok := playlistOf(t.Source); !ok {
			continue
		}
		if _, err := m.Thumbnail(ctx, job.ID, t.ID, 0); err != nil && ctx.Err() == nil {
			job.logf("preview of title %d: %v", t.ID, err)
		}
	}
}

// trackPreview makes a disc read cancellable by stopPreviews.
func (m *Manager) trackPreview(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	if m.previews == nil {
		m.previews = map[*context.CancelFunc]bool{}
	}
	m.previews[&cancel] = true
	m.previewed.Store(time.Now().UnixNano())
	m.mu.Unlock()
	return ctx, func() {
		m.mu.Lock()
		delete(m.previews, &cancel)
		m.mu.Unlock()
		cancel()
	}
}

// stopPreviews ends every preview read of the disc and waits until none
// runs, so ripping has the drive to itself.
func (m *Manager) stopPreviews() {
	m.mu.Lock()
	for c := range m.previews {
		(*c)()
	}
	m.mu.Unlock()
	m.discRead.Lock()
	m.discRead.Unlock() //nolint:staticcheck // waiting for the reader
}

// is4K reports whether a title is UHD: too heavy to convert whole while it
// plays, so only its keyframes are.
func is4K(t TitleSummary) bool {
	return strings.Contains(t.Video, "2160") || strings.Contains(t.Video, "3840")
}

// Preview streams a title, from start, as a small browser-playable MP4
// (H.264, AAC), converted live: from the disc while it waits to be
// labelled, from the ripped file afterwards. 4K is shown a keyframe at a
// time, about one a second, with its sound.
func (m *Manager) Preview(ctx context.Context, id string, titleID int, start time.Duration, w io.Writer) error {
	if !m.labelling(id) {
		return m.filePreview(ctx, id, titleID, start, w)
	}
	if err := m.PreviewsAvailable(); err != nil {
		return err
	}
	job, t, pl, err := m.previewTitle(id, titleID)
	if err != nil {
		return err
	}
	ctx, done := m.trackPreview(ctx)
	defer done()
	m.discRead.Lock()
	defer m.discRead.Unlock()
	if job.Snapshot().Stage != StageLabelling {
		return errors.New("disc is no longer waiting for labels")
	}
	return m.stream(ctx, m.discReader(ctx, streamArgs(is4K(t),
		"-playlist", strconv.Itoa(pl), "-ss", seconds(start), "-i", "bluray:"+job.Drive)...), nil, w)
}

// streamArgs converts an input for the browser, ten minutes at a time.
func streamArgs(uhd bool, input ...string) []string {
	args := []string{"-hide_banner", "-loglevel", "error"}
	// Only frames marked as interlaced (DVDs, some extras) are touched.
	filter, group := "yadif=deint=interlaced,", "48"
	if uhd {
		args = append(args, "-skip_frame", "nokey")
		filter, group = "fps=4,", "8"
	}
	args = append(args, input...)
	return append(args, "-t", "600", "-map", "0:v:0", "-map", "0:a:0?",
		"-vf", filter+"scale=trunc(540*dar/2)*2:540,setsar=1,format=yuv420p",
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "28", "-g", group,
		"-c:a", "aac", "-b:a", "128k", "-ac", "2",
		"-movflags", "frag_keyframe+empty_moov+default_base_moof", "-f", "mp4", "pipe:1")
}

// stream runs ffmpeg and copies what it writes to w. started, if set, is
// called once ffmpeg runs.
func (m *Manager) stream(ctx context.Context, cmd *exec.Cmd, started func(*exec.Cmd), w io.Writer) error {
	// A pipe of our own: when ffmpeg exits its group is killed, which
	// closes the helper's copy too, and the stream ends.
	pr, pw, err := os.Pipe()
	if err != nil {
		return err
	}
	defer pr.Close()
	errFile, err := os.CreateTemp("", "mr-preview-")
	if err != nil {
		pw.Close()
		return err
	}
	defer os.Remove(errFile.Name())
	defer errFile.Close()
	cmd.Stdout, cmd.Stderr = pw, errFile
	if err := cmd.Start(); err != nil {
		pw.Close()
		return err
	}
	pw.Close()
	if started != nil {
		started(cmd)
	}
	// A paused browser takes no more: a write to it would wait for ever, and
	// so would whoever ended this to have the disc or the file.
	if d, ok := w.(interface{ SetWriteDeadline(time.Time) error }); ok {
		cut := make(chan struct{})
		stop := context.AfterFunc(ctx, func() { _ = d.SetWriteDeadline(time.Now()); close(cut) })
		defer func() {
			if !stop() {
				<-cut
			}
		}()
	}
	copied := make(chan error, 1)
	go func() { _, err := io.Copy(w, sending{pr, &m.previewed}); copied <- err }()
	err = cmd.Wait()
	endGroup(cmd)
	<-copied
	if err != nil && ctx.Err() == nil {
		log, _ := os.ReadFile(errFile.Name())
		return fmt.Errorf("ffmpeg: %v %s", err, lastLine(string(log)))
	}
	return nil
}

// sending notes when a preview was last read on: it is not while the browser
// takes no more.
type sending struct {
	io.Reader
	at *atomic.Int64
}

func (s sending) Read(p []byte) (int, error) {
	s.at.Store(time.Now().UnixNano())
	return s.Reader.Read(p)
}

// lastLine is the last line of ffmpeg's log, or the last error in it when
// it says which lines are.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for _, l := range slices.Backward(lines) {
		for _, level := range []string{"[error] ", "[fatal] "} {
			if _, text, ok := strings.Cut(l, level); ok {
				return text
			}
		}
	}
	return lines[len(lines)-1]
}
