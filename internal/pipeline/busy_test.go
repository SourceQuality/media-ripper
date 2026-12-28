package pipeline

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/drive"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/updates"
)

func (e *env) waitBusy(t *testing.T, want string) {
	t.Helper()
	got := ""
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if got = e.m.Busy(); got == want {
			return
		}
	}
	t.Fatalf("busy with %q, want %q", got, want)
}

// An update must not restart the app while any of this is going on.
func TestBusy(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{&metadata.Identity{Kind: metadata.KindMovie, Title: "The Matrix", Year: 1999, Runtime: 136 * time.Minute, Confidence: 1, Source: "test"}})
	t.Setenv("FAKE_SLOW", "1")
	if why := e.m.Busy(); why != "" {
		t.Fatalf("before the start: %q", why)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go e.m.Run(ctx)
	e.waitBusy(t, "")

	e.drv.insert("fp-matrix", "THE_MATRIX")
	e.waitBusy(t, "rip in progress")
	e.waitDone(t)
	e.waitEject(t, 1)
	e.waitBusy(t, "")

	// A disc nobody took out would be ripped again after a restart.
	e.drv.insert("fp-other", "THE_MATRIX")
	e.waitBusy(t, "rip in progress")
	if err := e.m.Cancel(e.m.Snapshot().Drives[0].Job.ID); err != nil {
		t.Fatal(err)
	}
	e.waitBusy(t, "disc in drive")
	if err := e.drv.Eject(); err != nil {
		t.Fatal(err)
	}
	e.waitBusy(t, "")

	if err := e.m.NextDisc("/dev/fake0", "label"); err != nil {
		t.Fatal(err)
	}
	e.waitBusy(t, "next disc mode set")
	if err := e.m.NextDisc("/dev/fake0", ""); err != nil {
		t.Fatal(err)
	}
	e.waitBusy(t, "")

	// A drive that is away is found again after a restart. What is to happen
	// to its next disc is not, but nobody waits for ever.
	if err := e.m.NextDisc("/dev/fake0", "label"); err != nil {
		t.Fatal(err)
	}
	e.waitBusy(t, "next disc mode set")
	e.drv.setGone(true)
	e.waitBusy(t, "drive not responding")
	old := lostFor
	lostFor = 0
	e.waitBusy(t, "")
	lostFor = old
	e.waitBusy(t, "drive not responding")
	if err := e.m.NextDisc("/dev/fake0", ""); err != nil {
		t.Fatal(err)
	}
	e.waitBusy(t, "")
	e.drv.setGone(false)
	e.waitBusy(t, "")

	before := time.Now()
	done := e.m.Begin()
	e.waitBusy(t, "task running")
	finished := make(chan struct{})
	go func() { e.m.Finish(); close(finished) }()
	select {
	case <-finished:
		t.Fatal("not finished yet")
	case <-time.After(100 * time.Millisecond):
	}
	done()
	<-finished
	if used := e.m.Used(); used.Before(before.Add(100 * time.Millisecond)) {
		t.Fatalf("last used at %v, began at %v", used, before)
	}
	reviewMu.Lock()
	e.waitBusy(t, "importing")
	reviewMu.Unlock()
	e.waitBusy(t, "")
}

// A preview that plays is not interrupted; one that was paused and forgotten
// does not hold an update back for ever.
func TestBusyWithPreviews(t *testing.T) {
	old := previewPaused
	previewPaused = 200 * time.Millisecond
	defer func() { previewPaused = old }()
	e := setup(t, movieInfo, nil)
	ctx, done := e.m.trackPreview(context.Background())
	defer done()
	var (
		more = make(chan struct{})
		sent = make(chan error, 1)
	)
	go func() {
		sent <- e.m.stream(ctx, exec.CommandContext(ctx, "sh", "-c", "while echo; do sleep 0.02; done"), nil, writes(func(p []byte) (int, error) {
			<-more
			return len(p), nil
		}))
	}()
	playing := time.After(500 * time.Millisecond)
	for on := true; on; {
		select {
		case more <- struct{}{}:
			if why := e.m.Busy(); why != "loading previews" {
				t.Fatalf("playing: %q", why)
			}
		case <-playing:
			on = false
		}
	}
	e.waitBusy(t, "")
	more <- struct{}{} // played on
	e.waitBusy(t, "loading previews")
	close(more)
	done()
	<-sent
}

type writes func(p []byte) (int, error)

func (w writes) Write(p []byte) (int, error) { return w(p) }

// With resume off, a failed rip that is kept for a person outlives an update,
// but not a restart of the service.
func TestUpdateKeepsFailedRips(t *testing.T) {
	e := setup(t, movieInfo, nil)
	e.cfg.Output.Resume, e.cfg.Output.KeepWorkspaceOnError = false, true
	failed, stopped := filepath.Join(e.cfg.RipDir(), "failed"), filepath.Join(e.cfg.RipDir(), "stopped")
	for _, dir := range []string{failed, stopped} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(stopped, jobFile), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	there := func(dir string) bool { _, err := os.Stat(dir); return err == nil }
	e.m.deps.Updated = true
	e.m.cleanWorkspace()
	if !there(failed) || there(stopped) {
		t.Fatalf("after an update: failed rip kept %v, stopped rip kept %v", there(failed), there(stopped))
	}
	e.m.deps.Updated = false
	e.m.cleanWorkspace()
	if there(failed) {
		t.Fatal("kept after a restart")
	}
}

func TestUpdateLeavesTraysOpen(t *testing.T) {
	for _, updated := range []bool{false, true} {
		e := setup(t, movieInfo, nil)
		e.cfg.Eject.CloseTrayOnStart = true
		e.m.deps.Updated = updated
		e.m.SetConfig(e.cfg)
		ctx, stop := context.WithCancel(context.Background())
		go e.m.Run(ctx)
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if d := e.m.Snapshot().Drives; len(d) > 0 && d[0].Status == drive.NoDisc.String() {
				break
			}
		}
		stop()
		e.drv.mu.Lock()
		closed := e.drv.closed
		e.drv.mu.Unlock()
		if (closed == 0) != updated {
			t.Fatalf("updated %v: trays closed %d times", updated, closed)
		}
	}
}

func TestTellUpdate(t *testing.T) {
	e := setup(t, movieInfo, nil)
	l := listen(t, e)
	e.m.TellUpdate("v1.1.0", updates.Notice{Version: "v1.1.0"})
	e.m.TellUpdate("v1.1.0", updates.Notice{Version: "v1.2.0", Failed: true})
	l.wait(t, "updated")
	l.wait(t, "update_failed")
	l.mu.Lock()
	defer l.mu.Unlock()
	if ev := l.events[0]; ev.Title != "Updated to v1.1.0" || ev.URL != "https://github.com/SourceQuality/media-ripper/releases/tag/v1.1.0" {
		t.Fatalf("%+v", ev)
	}
	if ev := l.events[1]; ev.Title != "Update to v1.2.0 failed" || ev.Summary != "v1.2.0 did not start. v1.1.0 is running again." {
		t.Fatalf("%+v", ev)
	}
}
