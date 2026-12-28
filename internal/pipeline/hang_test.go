package pipeline

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/drive"
	"github.com/sourcequality/media-ripper/internal/store"
)

// stuckDrive does not answer while it is stuck.
type stuckDrive struct {
	*fakeDrive
	stuck, ejecting *atomic.Bool
	asked           *atomic.Int32
	answer          chan struct{}
}

func (d stuckDrive) Status() (drive.Status, error) {
	if d.stuck.Load() {
		d.asked.Add(1)
		<-d.answer
	}
	return d.fakeDrive.Status()
}

func (d stuckDrive) Eject() error {
	if d.ejecting.Load() {
		d.asked.Add(1)
		<-d.answer
	}
	return d.fakeDrive.Eject()
}

func stick(e *env) stuckDrive {
	d := stuckDrive{e.drv, &atomic.Bool{}, &atomic.Bool{}, &atomic.Int32{}, make(chan struct{})}
	e.m.deps.OpenDrive = func(string) (drive.Drive, error) { return d, nil }
	return d
}

// answers fails the test when f takes too long for a web page.
func answers(t *testing.T, what string, f func()) {
	t.Helper()
	ok := make(chan struct{})
	go func() { f(); close(ok) }()
	select {
	case <-ok:
	case <-time.After(3 * time.Second):
		t.Fatalf("%s does not answer", what)
	}
}

func webAnswers(t *testing.T, m *Manager) {
	t.Helper()
	for range 2 {
		answers(t, "status", func() { m.Snapshot() })
	}
	answers(t, "busy", func() { m.Busy() })
	answers(t, "reviews", func() { m.Reviews() })
	answers(t, "sets", func() { m.FilmSets() })
	answers(t, "config", func() { m.Config() })
}

// The web UI stays up when a drive does not answer, and leaves it in peace.
func TestDriveThatDoesNotAnswer(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrix()})
	d := stick(e)
	defer e.start(t)()
	e.drv.insert("fp-matrix", "THE_MATRIX")
	e.waitDone(t)
	d.stuck.Store(true)
	webAnswers(t, e.m)
	asked := d.asked.Load()
	go e.m.runners[0].plugged()
	time.Sleep(20 * time.Millisecond)
	webAnswers(t, e.m)
	if n := d.asked.Load(); n != asked {
		t.Errorf("asked %d more times without an answer", n-asked)
	}
	d.stuck.Store(false)
	close(d.answer)
	e.drv.setStatus(drive.TrayOpen)
	eventually(t, "the drive to answer again", func() bool { return e.m.Snapshot().Drives[0].Status == "tray-open" })
}

// Nor does a tray that takes its time to open keep the web UI away.
func TestEjectThatDoesNotEnd(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrix()})
	d := stick(e)
	if err := e.st.MarkDisc(store.DiscRecord{Fingerprint: "fp-matrix", Label: "THE_MATRIX", Title: "The Matrix", RippedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	d.ejecting.Store(true)
	defer e.start(t)()
	e.drv.insert("fp-matrix", "THE_MATRIX")
	eventually(t, "the disc to be ejected", func() bool { return d.asked.Load() > 0 })
	webAnswers(t, e.m)
	close(d.answer)
	e.waitEject(t, 1)
}

// A drive that is slow to answer is shown as it was at its last answer, and
// with its tray open once a job has ejected the disc.
func TestDriveThatAnswersLate(t *testing.T) {
	was := trayWait
	trayWait = 20 * time.Millisecond
	t.Cleanup(func() { trayWait = was })
	drv := &fakeDrive{}
	drv.setStatus(drive.DiscOK)
	d := stuckDrive{drv, &atomic.Bool{}, &atomic.Bool{}, &atomic.Int32{}, make(chan struct{})}
	job := &Job{mu: &sync.Mutex{}, ID: "1", Stage: StageDelivering}
	r := &runner{drv: d, job: job}
	want := func(want string) {
		t.Helper()
		if got := r.status().Status; got != want {
			t.Fatalf("status %s, want %s", got, want)
		}
	}
	want("disc-ok")
	d.stuck.Store(true)
	want("disc-ok")
	job.set(func(j *Job) { j.Ejected = true })
	want("tray-open")
	drv.setStatus(drive.NoDisc)
	d.answer <- struct{}{}
	eventually(t, "the late answer", func() bool { return r.status().Status == "no-disc" })
	d.stuck.Store(false)
	close(d.answer)
}

// A web page does not wait for a library that does not answer, and does not
// ask it again before it has.
func TestLibraryThatDoesNotAnswer(t *testing.T) {
	was := libraryWait
	libraryWait = 20 * time.Millisecond
	t.Cleanup(func() { libraryWait = was })
	e := setup(t, movieInfo, fakeProvider{matrix()})
	back := make(chan struct{})
	answers(t, "a look at the library", func() {
		if e.m.lookAtLibrary(func() { <-back }) {
			t.Error("ended without an answer")
		}
	})
	looked := false
	look := func() bool { return e.m.lookAtLibrary(func() { looked = true }) }
	if look() || looked {
		t.Error("asked a library that does not answer")
	}
	close(back)
	eventually(t, "the library to be back", look)
	// A probe that takes long says so too, with a library that is fine.
	e.m.setStorage(StorageStatus{State: "unreachable"})
	if !look() {
		t.Error("no look at a library that answers")
	}
}

// A failed copy stays one while the library does not answer: as a failed rip,
// its record would be cleared with the others.
func TestFailedCopyWhileLibraryDoesNotAnswer(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrix()})
	stop := e.start(t)
	j, unblock := failedCopy(t, e)
	defer unblock()
	stop()
	offered := func() bool { return e.m.RetryDeliveries([]Job{j})[j.ID] }
	e.m.storage.hanging.Add(1)
	if !offered() {
		t.Error("not offered without the library")
	}
	// The same with a title that was copied before.
	dir := filepath.Join(e.cfg.RipDir(), "fp-matrix")
	rs := openResume(dir, &j, true)
	for _, p := range j.Selection.Picks {
		if err := rs.markDelivered(p.Title.ID, Output{Path: filepath.Join(e.cfg.Output.Path, "gone.mkv"), Size: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if !offered() {
		t.Error("not offered with a copied title and without the library")
	}
	e.m.storage.hanging.Add(-1)
	if offered() {
		t.Error("offered although the copied title is gone")
	}
}

// The web UI is up before Run: an import that a person starts there ends when
// the service is told to stop, and Run waits for it.
func TestImportBeforeRun(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrix()})
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	e.m.Until(ctx)
	importing, end, err := e.m.startImport()
	if err != nil {
		t.Fatal(err)
	}
	stop()
	if importing.Err() == nil {
		t.Error("import goes on")
	}
	if _, _, err := e.m.startImport(); err == nil {
		t.Error("import begun while stopping")
	}
	ran := make(chan error, 1)
	go func() { ran <- e.m.Run(ctx) }()
	select {
	case <-ran:
		t.Error("Run did not wait for the import")
	case <-time.After(50 * time.Millisecond):
	}
	end()
	if err := <-ran; !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}
