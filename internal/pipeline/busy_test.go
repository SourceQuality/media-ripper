package pipeline

import (
	"context"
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
	e.waitBusy(t, "disc in progress")
	e.waitDone(t)
	e.waitEject(t, 1)
	e.waitBusy(t, "")

	// A disc nobody took out would be ripped again after a restart.
	e.drv.insert("fp-other", "THE_MATRIX")
	e.waitBusy(t, "disc in progress")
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
	e.waitBusy(t, "choice made for the next disc")
	if err := e.m.NextDisc("/dev/fake0", ""); err != nil {
		t.Fatal(err)
	}
	e.waitBusy(t, "")

	e.drv.setGone(true)
	e.waitBusy(t, "drive not responding")
	e.drv.setGone(false)
	e.waitBusy(t, "")

	done := e.m.Begin()
	e.waitBusy(t, "working")
	done()
	reviewMu.Lock()
	e.waitBusy(t, "importing")
	reviewMu.Unlock()
	e.waitBusy(t, "")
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
