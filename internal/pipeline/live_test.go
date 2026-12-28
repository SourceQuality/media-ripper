package pipeline

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// halfWritten is what a Matroska file looks like while it is written: a
// segment of unknown size, the tracks, and a cluster 40 seconds in.
var halfWritten = "\x1A\x45\xDF\xA3\x84EBML" + "\x18\x53\x80\x67\x01\x00\x00\x00\x00\x00\x00\x00" +
	"\x16\x54\xAE\x6B\x86tracks" + "\x1F\x43\xB6\x75\x01\x00\x00\x00\x00\x00\x10\x00" + "\xE7\x82\x9C\x40" + "\xA3\x01\x00\x00\x00\x00\x00\x0F\xF0" + strings.Repeat("v", 2000)

// growing makes the fake rip hold on for a while with content written.
func growing(t *testing.T, content, seconds string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "growing")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_GROWING", path)
	t.Setenv("FAKE_SLOW", seconds)
}

func (e *env) waitLive(t *testing.T, id string) LivePicture {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		p, ok, err := e.m.LivePicture(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			return p
		}
		// The file was not there yet: do not wait for the next try.
		job := e.m.recentJob(id)
		job.set(func(j *Job) {
			if j.view != nil {
				j.view.next = time.Time{}
			}
		})
	}
	t.Fatal("no picture of the rip")
	return LivePicture{}
}

// While a title is ripped its picture comes from the end of the file being
// written, and never from the disc.
func TestLivePictureOfARip(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrixID()})
	log := logFFmpeg(t, e)
	growing(t, halfWritten, "2")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	j := e.waitStage(t, StageRipping)
	p := e.waitLive(t, j.ID)
	if string(p.JPEG) != "JPEGDATA" || p.Title != 0 || p.At != 40*time.Second {
		t.Fatalf("%+v", p)
	}
	c := callsIn(log)
	if len(c) != 1 || !strings.Contains(c[0], "-threads 1 -f matroska -i pipe:0") || strings.Contains(c[0], "/dev/") {
		t.Fatalf("calls: %q", c)
	}
	// However often it is asked for, it is not made again so soon.
	for range 20 {
		if again, ok, err := e.m.LivePicture(ctx, j.ID); err != nil || !ok || !again.Taken.Equal(p.Taken) {
			t.Fatalf("%+v %v %v", again, ok, err)
		}
	}
	if c := callsIn(log); len(c) != 1 {
		t.Fatalf("made %d times", len(c))
	}
	if done := e.waitDone(t); done.Stage != StageDone {
		t.Fatalf("%s %s", done.Stage, done.Error)
	}
	if _, ok, err := e.m.LivePicture(ctx, j.ID); ok || err != nil {
		t.Fatalf("a live picture after the rip: %v", err)
	}
	if _, _, err := e.m.LivePicture(ctx, "nope"); err == nil {
		t.Fatal("a picture of an unknown job")
	}
}

// Nobody looking, nothing done.
func TestNoLivePictureUnlessAsked(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrixID()})
	log := logFFmpeg(t, e)
	growing(t, halfWritten, "0.3")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	if j := e.waitDone(t); j.Stage != StageDone {
		t.Fatal(j.Error)
	}
	if b, err := os.ReadFile(log); err == nil {
		t.Fatalf("ffmpeg ran: %s", b)
	}
}

// A file laid out in a way that cannot be shown costs a line in the log,
// and the rip nothing.
func TestLivePictureOfAnUnreadableFile(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrixID()})
	log := logFFmpeg(t, e)
	growing(t, strings.Repeat("\x00", 5000), "1.5")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	j := e.waitStage(t, StageRipping)
	var err error
	for err == nil {
		_, _, err = e.m.LivePicture(ctx, j.ID)
		if job := e.m.recentJob(j.ID); err == nil {
			job.set(func(j *Job) {
				if j.view != nil {
					j.view.next = time.Time{}
				}
			})
			time.Sleep(10 * time.Millisecond)
		}
	}
	if !errors.Is(err, ErrNoPicture) {
		t.Fatal(err)
	}
	for range 5 {
		_, _, _ = e.m.LivePicture(ctx, j.ID)
	}
	done := e.waitDone(t)
	if done.Stage != StageDone || len(done.Warnings) != 0 {
		t.Fatalf("%s %v", done.Stage, done.Warnings)
	}
	n := 0
	for _, l := range done.Log {
		if strings.Contains(l.Message, "no live picture") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("logged %d times", n)
	}
	if b, err := os.ReadFile(log); err == nil {
		t.Fatalf("ffmpeg ran: %s", b)
	}
}

// With the real ffmpeg: pictures from files cut off anywhere.
func TestRealLivePicture(t *testing.T) {
	for name, file := range map[string]func(*testing.T) string{"dvd": dvdSample, "blu-ray": bluraySample} {
		t.Run(name, func(t *testing.T) {
			whole, err := os.ReadFile(file(t))
			if err != nil {
				t.Fatal(err)
			}
			e := setup(t, movieInfo, fakeProvider{matrixID()})
			last := time.Duration(-1)
			for _, share := range []float64{.3, .65, 1} {
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, "title_t00.mkv"), whole[:int(float64(len(whole))*share)], 0o644); err != nil {
					t.Fatal(err)
				}
				defer func(w []int64) { liveWindows = w }(liveWindows)
				liveWindows = []int64{int64(len(whole)) / 50, int64(len(whole)) / 4}
				p, err := e.m.takeLive(context.Background(), &ripView{dir: dir, title: 4})
				if err != nil {
					t.Fatalf("%.0f%%: %v", share*100, err)
				}
				c, err := jpeg.DecodeConfig(bytes.NewReader(p.JPEG))
				if err != nil || c.Width != liveWidth || c.Height != liveWidth*9/16 || p.Title != 4 {
					t.Errorf("%.0f%%: %dx%d of title %d, %v", share*100, c.Width, c.Height, p.Title, err)
				}
				if p.At <= last || p.At > 6*time.Second {
					t.Errorf("%.0f%%: at %s, after %s", share*100, p.At, last)
				}
				last = p.At
			}
		})
	}
}
