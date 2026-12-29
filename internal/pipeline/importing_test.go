package pipeline

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/drive"
	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/selector"
	"github.com/sourcequality/media-ripper/internal/store"
)

// byLabel identifies discs by their label.
type byLabel map[string]*metadata.Identity

func (p byLabel) Identify(_ context.Context, h metadata.Hint, _ metadata.DiscHints) (*metadata.Identity, error) {
	if id := p[h.Raw]; id != nil {
		c := *id
		c.Hint, c.Disc = h, h.Disc
		return &c, nil
	}
	return &metadata.Identity{Kind: metadata.KindUnknown, Hint: h, Title: h.Query}, nil
}

func film(title string, year, tmdb int) *metadata.Identity {
	return &metadata.Identity{Kind: metadata.KindMovie, Title: title, Year: year, TMDBID: tmdb, Runtime: 136 * time.Minute, Confidence: 1, Source: "test"}
}

// twoFilms has a Radarr that knows two films, on discs named after them.
func twoFilms(t *testing.T) (*env, *fakeApp) {
	t.Helper()
	e := setup(t, movieInfo, byLabel{"WRONG_MOVIE": film("Wrong Movie", 2000, 1), "RIGHT_MOVIE": film("Right Movie", 2001, 2)})
	app, url := newFakeApp(t, false, filepath.Join(e.out, "radarr"), movie("Wrong Movie", 2000, 1), movie("Right Movie", 2001, 2), movie("Third Movie", 2002, 3))
	e.cfg.Arr.Radarr = config.ArrApp{Enabled: true, URL: url, APIKey: "k", RootFolder: app.root, AddMissing: true, ImportMode: "move"}
	e.cfg.Arr.ImportPolicy = PolicyAlways
	e.set(t)
	return e, app
}

// set applies the settings and has the apps polled quickly.
func (e *env) set(t *testing.T) {
	t.Helper()
	e.m.SetConfig(e.cfg)
	rt := e.m.rt.Load()
	if rt.radarr != nil {
		rt.radarr.Poll = 10 * time.Millisecond
	}
	if rt.sonarr != nil {
		rt.sonarr.Poll = 10 * time.Millisecond
	}
}

// insert puts in a disc with the label.
func (e *env) insert(t *testing.T, fp, label string) {
	t.Helper()
	if err := os.WriteFile(e.info, []byte(strings.ReplaceAll(movieInfo, "THE_MATRIX", label)), 0o644); err != nil {
		t.Fatal(err)
	}
	e.drv.insert(fp, label)
}

func (e *env) run(t *testing.T) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = e.m.Run(ctx); close(done) }()
	stop = func() {
		cancel()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Error("Run did not stop")
		}
	}
	t.Cleanup(stop)
	return stop
}

func titleIs(title string) func(Job) bool {
	return func(j Job) bool { return j.Stage == StageDone && j.Identity != nil && j.Identity.Title == title }
}

// A large import takes hours. The drive must not wait for it.
func TestDriveTakesNextDiscDuringImport(t *testing.T) {
	e, app := twoFilms(t)
	app.hold = true
	e.run(t)
	e.insert(t, "fp-a", "WRONG_MOVIE")
	app.waitStarted(t, 1)

	s := e.m.Snapshot()
	if len(s.Finishing) != 1 || s.Finishing[0].Stage != StageHandoff || s.Drives[0].Job != nil || s.Drives[0].Status != drive.TrayOpen.String() {
		t.Fatalf("finishing = %+v, drive = %+v", s.Finishing, s.Drives[0])
	}
	first := s.Finishing[0].ID
	if j, ok := e.m.Record(first); !ok || j.Stage != StageHandoff {
		t.Fatalf("record = %+v, %v", j.Stage, ok)
	}
	if err := e.m.Eject("/dev/fake0"); err != nil {
		t.Fatalf("the drive is free: %v", err)
	}
	if _, ok := e.st.Disc("fp-a"); !ok {
		t.Fatal("the disc counts as ripped once it is out")
	}
	if _, err := e.m.RetryImport(context.Background(), first); err == nil || err.Error() != "already importing" {
		t.Fatalf("retry during the import: %v", err)
	}
	if _, _, err := e.m.CorrectTitle(context.Background(), first, ReviewEdit{Kind: metadata.KindMovie, Title: "Right Movie", Year: 2001, TMDBID: 2}); err == nil || !strings.Contains(err.Error(), "import in progress") {
		t.Fatalf("correction during the import: %v", err)
	}

	e.insert(t, "fp-b", "RIGHT_MOVIE")
	app.waitStarted(t, 2)
	if h, _ := e.st.History(0); len(h) != 0 {
		t.Fatalf("recorded before the import ended: %s", h)
	}
	app.letGo()
	for _, title := range []string{"Wrong Movie", "Right Movie"} {
		j := e.waitHistory(t, titleIs(title))
		if importFailed(j) || len(j.Warnings) != 0 {
			t.Fatalf("%s: %+v %v", title, j.Outputs, j.Warnings)
		}
		if _, err := os.Stat(j.Outputs[0].Path); !os.IsNotExist(err) {
			t.Fatalf("%s still staged", title)
		}
	}
	// Once done, the drive shows its last disc again.
	for deadline := time.Now().Add(5 * time.Second); e.m.Snapshot().Drives[0].Job == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the drive forgot its last disc")
		}
	}
	if n := len(e.m.Snapshot().Finishing); n != 0 {
		t.Fatalf("%d still finishing", n)
	}
	if entries, _ := os.ReadDir(e.cfg.RipDir()); len(entries) != 0 {
		t.Fatalf("workspace left: %v", entries)
	}
}

// A stop during an import leaves a record to resume from; the app goes on
// meanwhile, and the next start waits for that import instead of sending
// another.
func TestStopDuringImport(t *testing.T) {
	e, app := twoFilms(t)
	app.hold = true
	stop := e.run(t)
	e.insert(t, "fp-a", "WRONG_MOVIE")
	app.waitStarted(t, 1)
	stop()
	j := e.waitHistory(t, titleIs("Wrong Movie"))
	if j.Outputs[0].Import != "not imported: interrupted" || len(e.st.PendingImports()) != 1 {
		t.Fatalf("import = %q, pending %v", j.Outputs[0].Import, e.st.PendingImports())
	}

	go func() { time.Sleep(300 * time.Millisecond); app.letGo() }()
	e.m.resumeImports(context.Background())
	if j, _ = e.m.Record(j.ID); importFailed(j) || len(j.Warnings) != 0 || app.started() != 1 {
		t.Fatalf("after the start: %+v %v, %d imports", j.Outputs, j.Warnings, app.started())
	}
}

// The import can also end between the look at the library and the one at what
// the app is working on.
func TestImportEndsWhileItIsResumed(t *testing.T) {
	e, app := twoFilms(t)
	app.hold = true
	stop := e.run(t)
	e.insert(t, "fp-a", "WRONG_MOVIE")
	app.waitStarted(t, 1)
	stop()
	app.set(func() { app.endsAsked = true })
	e.m.resumeImports(context.Background())
	if j := e.waitHistory(t, titleIs("Wrong Movie")); importFailed(j) || app.started() != 1 {
		t.Fatalf("%+v, %d imports", j.Outputs, app.started())
	}
}

// crash returns the program started again on the state and workspace as they
// are now, with no disc in the drive.
func (e *env) crash(t *testing.T) *env {
	t.Helper()
	cfg := *e.cfg
	cfg.Workspace = filepath.Join(t.TempDir(), "work")
	for try := 1; ; try++ { // a temporary file can go while it is copied
		out, err := exec.Command("cp", "-a", e.cfg.Workspace, cfg.Workspace).CombinedOutput()
		if err == nil {
			break
		}
		if try == 5 {
			t.Fatalf("%v: %s", err, out)
		}
		_ = os.RemoveAll(cfg.Workspace)
	}
	st, err := store.Open(cfg.StateDir())
	if err != nil {
		t.Fatal(err)
	}
	deps := e.m.deps
	drv := &fakeDrive{path: "/dev/fake0", status: drive.NoDisc}
	deps.Config, deps.Store = &cfg, st
	deps.OpenDrive = func(string) (drive.Drive, error) { return drv, nil }
	after := &env{cfg: &cfg, st: st, m: New(deps), out: e.out, info: e.info, drv: drv}
	after.set(t)
	return after
}

// After a crash during an import there is no record, only the workspace.
func TestCrashDuringImport(t *testing.T) {
	e, app := twoFilms(t)
	app.hold = true
	e.run(t)
	e.insert(t, "fp-a", "WRONG_MOVIE")
	app.waitStarted(t, 1)

	id := e.m.Snapshot().Finishing[0].ID
	after := e.crash(t).crash(t) // twice in a row
	go func() { time.Sleep(300 * time.Millisecond); app.letGo() }()
	after.run(t)
	j := after.waitHistory(t, titleIs("Wrong Movie"))
	if j.ID != id || importFailed(j) || app.started() != 1 {
		t.Fatalf("job %s (want %s): %+v, %d imports", j.ID, id, j.Outputs, app.started())
	}
}

// By the time of the import, the files can have other names than they were
// delivered under: the title was corrected while the disc was ripped, or the
// disc completed a film on two.
func TestCrashDuringImportOfRenamedFiles(t *testing.T) {
	t.Run("corrected", func(t *testing.T) {
		e, app := twoFilms(t)
		app.hold = true
		// Corrected as soon as the job is there.
		e.run(t)
		e.insert(t, "fp-a", "WRONG_MOVIE")
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
			if j := e.m.Snapshot().Drives; len(j) > 0 && j[0].Job != nil && j[0].Job.Selection != nil {
				if _, _, err := e.m.CorrectTitle(context.Background(), j[0].Job.ID, ReviewEdit{Kind: metadata.KindMovie, Title: "Right Movie", Year: 2001, TMDBID: 2}); err != nil {
					t.Skipf("too late to correct it: %v", err)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("no job")
			}
		}
		app.waitStarted(t, 1)
		resumesImport(t, e, app, "Right Movie")
	})
	t.Run("joined", func(t *testing.T) {
		d1, d2 := halfInfo("LONG_FILM_DISC_1", "1:40:00"), halfInfo("LONG_FILM_DISC_2", "1:47:00")
		e, app := filmEnv(t, d1, longFilm())
		e.set(t)
		app.hold = true
		e.run(t)
		e.rip(t, "fp-1", d1, "LONG_FILM_DISC_1")
		if err := os.WriteFile(e.info, []byte(d2), 0o644); err != nil {
			t.Fatal(err)
		}
		e.drv.insert("fp-2", "LONG_FILM_DISC_2")
		app.waitStarted(t, 1)
		j := resumesImport(t, e, app, "Long Film")
		if j.Part == nil || j.Part.State != partJoined || j.Outputs[0].Size != 200000 {
			t.Fatalf("part = %+v, outputs = %+v", j.Part, j.Outputs)
		}
	})
}

// resumesImport has e crash while app imports, and checks that the next start
// waits for that import.
func resumesImport(t *testing.T, e *env, app *fakeApp, title string) Job {
	t.Helper()
	after := e.crash(t)
	go func() { time.Sleep(300 * time.Millisecond); app.letGo() }()
	after.run(t)
	j := after.waitHistory(t, func(j Job) bool {
		return j.Part == nil && j.Stage.Terminal() || j.Part != nil && j.Part.State == partJoined && len(j.Outputs) > 0
	})
	if !titleIs(title)(j) || importFailed(j) || len(j.Outputs) != 1 || app.started() != 1 {
		t.Fatalf("%s %q: %+v, %d imports", j.Stage, j.Error, j.Outputs, app.started())
	}
	return j
}

// The app has taken the files, but the crash came before that was recorded.
func TestCrashAfterImport(t *testing.T) {
	e, app := twoFilms(t)
	app.hold = true
	e.run(t)
	e.insert(t, "fp-a", "WRONG_MOVIE")
	app.waitStarted(t, 1)
	after := e.crash(t)
	staged := e.m.Snapshot().Finishing[0].Outputs[0].Path
	app.letGo()
	e.waitHistory(t, titleIs("Wrong Movie"))
	if _, err := os.Stat(staged); !os.IsNotExist(err) {
		t.Fatal("still staged")
	}
	after.run(t)
	if j := after.waitHistory(t, func(j Job) bool { return true }); !titleIs("Wrong Movie")(j) || importFailed(j) || app.started() != 1 {
		t.Fatalf("%s %q: %+v, %d imports", j.Stage, j.Error, j.Outputs, app.started())
	}
}

// Finishing an earlier disc after a restart does not take a season back to
// where that disc left it.
func TestResumedDiscKeepsSeason(t *testing.T) {
	e := setup(t, movieInfo, nil)
	id := friendsTV()
	id.Season = 1
	job := func(next int) *Job {
		j := newJob("/dev/fake0", e.m.rt.Load())
		j.Identity, j.Selection = id, &selector.Selection{Kind: metadata.KindTV, NextEpisode: next}
		return j
	}
	next := func() int { return e.st.NextEpisode(seriesKey(id), 1) }
	e.m.countDisc(job(5))
	early := job(3)
	e.m.setFinishing(early, true)
	if e.m.countDisc(early); next() != 5 {
		t.Fatalf("next = %d", next())
	}
	later := job(7)
	e.m.setFinishing(later, true)
	e.m.countDisc(later)
	e.m.countDisc(later)
	if next() != 7 {
		t.Fatalf("next = %d", next())
	}
	if e.m.countDisc(job(3)); next() != 3 { // from the drive: the season is ripped again
		t.Fatalf("next = %d", next())
	}
}

// An update asks all the time whether anything is going on, also at the
// moment a job goes on without its drive.
func TestBusyWhileDriveIsLetGo(t *testing.T) {
	e, _ := twoFilms(t)
	r := &runner{m: e.m, path: "/dev/fake0", job: newJob("/dev/fake0", e.m.rt.Load())}
	e.m.runners = append(e.m.runners, r)
	r.setBusy(true)
	r.release(r.job)
	if why := e.m.Busy(); why != "rip in progress" {
		t.Fatalf("busy = %q", why)
	}
}

// With output.overwrite, another disc of a film replaces its file, but not
// the one that Radarr is still copying.
func TestOverwriteSparesFileBeingImported(t *testing.T) {
	e, app := twoFilms(t)
	e.cfg.Output.Overwrite = true
	e.set(t)
	app.hold = true
	e.run(t)
	e.insert(t, "fp-a", "WRONG_MOVIE")
	app.waitStarted(t, 1)
	first := e.m.Snapshot().Finishing[0].Outputs[0].Path
	e.insert(t, "fp-b", "WRONG_MOVIE")
	eventually(t, "the second disc at its import", func() bool {
		f := e.m.Snapshot().Finishing
		return len(f) == 2 && f[1].Stage == StageHandoff
	})
	second := e.m.Snapshot().Finishing[1].Outputs[0].Path
	if first == second {
		t.Fatalf("both discs' file is %s", first)
	}
	for _, p := range []string{first, second} {
		if _, err := os.Stat(p); err != nil {
			t.Fatal(err)
		}
	}
	app.letGo()

	// Whatever is there by now under the name of an imported file stays.
	p := filepath.Join(t.TempDir(), "film.mkv")
	write(t, p, 20)
	if err := removeStaged(Output{Path: p, Size: 10}); err == nil {
		t.Fatal("removed another file")
	}
	if err := removeStaged(Output{Path: p, Size: 20}); err != nil {
		t.Fatal(err)
	}
	if err := removeStaged(Output{Path: p, Size: 20}); err != nil {
		t.Fatalf("already gone: %v", err)
	}
}

// Disc 2 of a set can hold a long documentary. It is no part of a film that
// disc 1 holds whole, also while disc 1 is still being imported.
func TestBonusDiscDuringImport(t *testing.T) {
	e, _ := twoFilms(t)
	id := film("Wrong Movie", 2000, 1)
	job := newJob("/dev/fake0", e.m.rt.Load())
	job.Identity, job.Stage = id, StageHandoff
	job.Outputs = []Output{{Path: "/x.mkv", Duration: 130 * time.Minute}}
	if e.m.hasWholeFilm(id) {
		t.Fatal("nothing ripped yet")
	}
	e.m.setFinishing(job, true)
	if !e.m.hasWholeFilm(id) || e.m.hasWholeFilm(film("Right Movie", 2001, 2)) {
		t.Fatal("the film is there")
	}
	job.set(func(j *Job) { j.Part = &DiscPart{Number: 1, Total: 2} })
	if e.m.hasWholeFilm(id) {
		t.Fatal("only a part of it")
	}
}

// Importing a disc again needs no drive, not even the one it was in last.
func TestRetryLeavesDriveFree(t *testing.T) {
	e, app := twoFilms(t)
	app.set(func() { app.down = true })
	e.cfg.Eject.OnSuccess = false
	e.set(t)
	waits := handoffRetryWaits
	handoffRetryWaits = nil
	t.Cleanup(func() { handoffRetryWaits = waits })
	e.run(t)
	e.insert(t, "fp-a", "WRONG_MOVIE")
	j := e.waitHistory(t, importFailed)
	app.set(func() { app.down, app.hold = false, true })
	ended := make(chan error, 1)
	for deadline := time.Now().Add(5 * time.Second); e.m.Busy() != "disc in drive" && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	go func() { _, err := e.m.RetryImport(context.Background(), j.ID); ended <- err }()
	app.waitStarted(t, 1)
	s := e.m.Snapshot()
	if len(s.Finishing) != 1 || !s.Finishing[0].Ejected || s.Drives[0].Job != nil {
		t.Fatalf("finishing = %+v, in the drive: %+v", s.Finishing, s.Drives[0].Job)
	}
	if err := e.m.Eject("/dev/fake0"); err != nil {
		t.Fatal(err)
	}
	app.letGo()
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	if s := e.m.Snapshot(); len(s.Finishing) != 0 || s.Drives[0].Job == nil || s.Drives[0].Job.ID != j.ID || s.Drives[0].Job.Ejected {
		t.Fatalf("afterwards: %+v", s.Drives[0].Job)
	}
}

// Radarr and Sonarr go on importing while the app restarts, so an update does
// not wait for them. Every import is carried on afterwards, none is sent twice,
// and nobody is told that it failed.
func TestUpdateDuringImports(t *testing.T) {
	e, app := twoFilms(t)
	l := listen(t, e)
	e.set(t)
	app.hold = true
	stop := e.run(t)
	e.insert(t, "fp-a", "WRONG_MOVIE")
	app.waitStarted(t, 1)
	e.insert(t, "fp-b", "RIGHT_MOVIE")
	e.waitBusy(t, "rip in progress")
	app.waitStarted(t, 2)
	e.waitBusy(t, "")
	stop()
	if p := e.st.PendingImports(); len(p) != 2 {
		t.Fatalf("pending = %v", p)
	}
	l.mu.Lock()
	for _, ev := range l.events {
		if ev.Type == "done" {
			t.Errorf("told during the restart: %+v", ev)
		}
	}
	l.mu.Unlock()

	after := e.crash(t)
	after.run(t)
	eventually(t, "both imports resumed", func() bool { return len(after.m.Snapshot().Finishing) == 2 })
	after.waitBusy(t, "") // the next update does not wait either
	app.letGo()
	for _, title := range []string{"Wrong Movie", "Right Movie"} {
		j := after.waitHistory(t, func(j Job) bool { return titleIs(title)(j) && !importFailed(j) })
		if len(j.Warnings) != 0 {
			t.Errorf("%s: %v", title, j.Warnings)
		}
		if _, err := os.Stat(j.Outputs[0].Path); !os.IsNotExist(err) {
			t.Errorf("%s still staged", title)
		}
	}
	if n := app.started(); n != 2 {
		t.Errorf("%d imports", n)
	}
	if p := after.st.PendingImports(); len(p) != 0 {
		t.Errorf("still pending: %v", p)
	}
}

// A film joined without its last disc in a drive is imported by itself. A stop
// or a crash in the middle of that does not lose it either.
func TestStopDuringImportOfJoinedFilm(t *testing.T) {
	for _, crash := range []bool{false, true} {
		d1, d2 := halfInfo("LONG_FILM_DISC_1", "1:40:00"), halfInfo("LONG_FILM_DISC_2", "1:47:00")
		e, app := filmEnv(t, d1, longFilm())
		e.set(t)
		app.hold = true
		t.Setenv("FAKE_JOIN_FAIL", "1")
		stop := e.run(t)
		e.rip(t, "fp-1", d1, "LONG_FILM_DISC_1")
		last := e.rip(t, "fp-2", d2, "LONG_FILM_DISC_2")
		os.Unsetenv("FAKE_JOIN_FAIL")
		if err := e.m.FinishFilmSet(e.m.FilmSets()[0].ID); err != nil {
			t.Fatal(err)
		}
		app.waitStarted(t, 1)
		e.waitBusy(t, "")
		if !crash {
			stop()
		}
		after := e.crash(t)
		after.run(t)
		eventually(t, "the import resumed", func() bool { return len(after.m.Snapshot().Finishing) == 1 })
		app.letGo()
		j := after.waitHistory(t, func(j Job) bool { return j.ID == last.ID && len(j.Outputs) == 1 && j.Outputs[0].Import == "imported" })
		if j.Part == nil || j.Part.State != partJoined || app.started() != 1 {
			t.Fatalf("crash %v: part = %+v, %d imports", crash, j.Part, app.started())
		}
	}
}

// Only the wait for the app is nothing to wait for: an import that is not saved
// for the next start is, and so is work on a disc's files.
func TestBusyWithImport(t *testing.T) {
	e, _ := twoFilms(t)
	job := newJob("/dev/fake0", e.m.rt.Load())
	job.Stage = StageHandoff
	release, err := e.m.claim(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	busy := func(want string) {
		t.Helper()
		if got := e.m.Busy(); got != want {
			t.Fatalf("busy = %q, want %q", got, want)
		}
	}
	busy("importing") // a check, or a file being deleted
	e.m.setFinishing(job, true)
	busy("importing")
	job.set(func(j *Job) { j.atApp = true })
	busy("")
	other, err := e.m.claim("other")
	if err != nil {
		t.Fatal(err)
	}
	busy("importing")
	other()

	// A button on Discord is answered when the import is done.
	done := e.m.Begin()
	busy("task running")
	e.m.answering = map[string]int{job.ID: 1}
	busy("")
	done()
	e.m.answering = nil

	// The kept rips are copied one after the other, each with its import.
	e.m.redelivering.Store(true)
	busy("copying")
	job.set(func(j *Job) { j.retried = true })
	busy("")
	job.set(func(j *Job) { j.atApp = false })
	busy("copying")
	e.m.redelivering.Store(false)
	busy("importing")
	e.m.setFinishing(job, false)
	release()
	busy("")
}

// What a stop cut short is carried on for both apps at once.
func TestResumeImportsOfBothApps(t *testing.T) {
	e, radarr, sonarr := titleEnv(t, movieInfo, nil)
	e.set(t)
	radarr.hold, sonarr.hold = true, true
	id := friendsTV()
	id.Season = 1
	e.failed(t, "film", film("Wrong Movie", 2000, 1), "not imported: interrupted", "Wrong Movie (2000)/a.mkv", 1000)
	e.failed(t, "show", id, "not imported: interrupted", "Friends (1994)/Season 01/e1.mkv", 2000)
	for _, id := range []string{"film", "show", "forgotten"} {
		if err := e.st.SetImportPending(id, true); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan struct{})
	go func() { e.m.resumeImports(context.Background()); close(done) }()
	radarr.waitStarted(t, 1)
	sonarr.waitStarted(t, 1)
	radarr.letGo()
	sonarr.letGo()
	<-done
	for _, id := range []string{"film", "show"} {
		if j, _ := e.m.Record(id); importFailed(j) {
			t.Fatalf("%s: %+v", id, j.Outputs)
		}
	}
	if p := e.st.PendingImports(); len(p) != 0 {
		t.Fatalf("pending = %v", p)
	}
}

// Sonarr took episode 1 before its import was cut short. Then a person says
// that the disc holds episodes 5 and 6: the file it has is not episode 5.
func TestRenumberedEpisodesAreSentAgain(t *testing.T) {
	e, _, sonarr := titleEnv(t, movieInfo, nil)
	e.set(t)
	id := friendsTV()
	id.Season = 1
	j := e.failed(t, "disc", id, "not imported: interrupted", "Friends (1994)/Season 01/Friends (1994) - S01E01.mkv", 1000, "Friends (1994)/Season 01/Friends (1994) - S01E02.mkv", 2000)
	pick := func(title, ep int) selector.Pick {
		return selector.Pick{Title: &makemkv.Title{ID: title}, Season: 1, Episode: ep}
	}
	j.Selection = &selector.Selection{Kind: metadata.KindTV, Picks: []selector.Pick{pick(0, 1), pick(1, 2)}}
	if err := e.st.AppendHistory(historyRecord(j)); err != nil {
		t.Fatal(err)
	}
	season := filepath.Join(sonarr.add(79168, true)["path"].(string))
	write(t, filepath.Join(season, "Friends (1994) - S01E01.mkv"), 1000)

	edit := toTV
	edit.Episodes = map[int]int{0: 5, 1: 6}
	got, _, err := e.m.CorrectTitle(context.Background(), "disc", edit)
	if err != nil || importFailed(got) || !got.Renumbered {
		t.Fatalf("%v: %+v", err, got.Outputs)
	}
	for _, name := range []string{"S01E01", "S01E05", "S01E06"} {
		if m, _ := filepath.Glob(filepath.Join(season, "*"+name+"*")); len(m) != 1 {
			t.Errorf("%s in the library: %v", name, m)
		}
	}
	if left := filesUnder(filepath.Join(e.out, "_incoming")); len(left) != 0 {
		t.Errorf("left in staging: %v", left)
	}

	// The check of failed imports goes by the episode too.
	k := e.failed(t, "next", id, "not imported: interrupted", "Friends (1994)/Season 01/Friends (1994) - S01E07.mkv", 1000)
	k.Selection, k.Renumbered = &selector.Selection{Kind: metadata.KindTV, Picks: []selector.Pick{pick(0, 7)}}, true
	if err := e.st.AppendHistory(historyRecord(k)); err != nil {
		t.Fatal(err)
	}
	e.check(t, ImportCheck{Missing: 1})
	write(t, filepath.Join(season, "Friends (1994) - S01E07.mkv"), 1000)
	e.check(t, ImportCheck{Imported: 1})
}

// Radarr may still be at it when the time is up. That is told from a real
// failure, and the disc is marked imported when Radarr is done.
func TestImportGivenUpButFinished(t *testing.T) {
	e, app := twoFilms(t)
	e.cfg.Arr.ImportTimeout = config.Duration(50 * time.Millisecond)
	e.set(t)
	app.hold = true
	e.run(t)
	e.insert(t, "fp-a", "WRONG_MOVIE")
	j := e.waitHistory(t, titleIs("Wrong Movie"))
	if !strings.HasPrefix(j.Outputs[0].Import, "not imported: radarr: still importing after ") || !stillImporting(j) || worthRetrying(j) {
		t.Fatalf("import = %q", j.Outputs[0].Import)
	}
	ctx := context.Background()
	if res, err := e.m.checkImports(ctx, false); err != nil || res != (ImportCheck{Missing: 1}) {
		t.Fatalf("too early: %+v, %v", res, err)
	}
	app.letGo()
	if res, err := e.m.checkImports(ctx, false); err != nil || res != (ImportCheck{Imported: 1}) {
		t.Fatalf("res = %+v, %v", res, err)
	}
	got, _ := e.m.Record(j.ID)
	if importFailed(got) || len(got.Warnings) != 0 || !got.FinishedAt.Equal(j.FinishedAt) && got.FinishedAt.Sub(j.FinishedAt).Abs() > time.Second {
		t.Fatalf("record = %+v %v", got.Outputs, got.Warnings)
	}
	if _, err := os.Stat(j.Outputs[0].Path); err != nil {
		t.Fatalf("the staged copy stays until a person says so: %v", err)
	}
}

// Only this disc's files go to the app: the season folder in staging is
// shared by all the discs of a season.
func TestImportSendsOnlyThisDisc(t *testing.T) {
	e, app := twoFilms(t)
	e.run(t)
	other := filepath.Join(e.out, "_incoming", "Wrong Movie (2000)", "Wrong Movie (2000) - other disc.mkv")
	_ = os.MkdirAll(filepath.Dir(other), 0o755)
	if err := os.WriteFile(other, []byte("half a file"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.insert(t, "fp-a", "WRONG_MOVIE")
	j := e.waitHistory(t, titleIs("Wrong Movie"))
	if importFailed(j) {
		t.Fatalf("outputs = %+v", j.Outputs)
	}
	if _, err := os.Stat(other); err != nil || len(app.commands[0].files) != 1 {
		t.Fatalf("files sent: %+v, %v", app.commands[0].files, err)
	}
}

// Approving one disc does not wait for another one's import, and a disc being
// imported does not wait for review any more.
func TestApproveDuringAnotherImport(t *testing.T) {
	e, app := twoFilms(t)
	e.cfg.Arr.ImportPolicy = PolicyVerified
	e.set(t)
	app.hold = true
	e.run(t)
	e.insert(t, "fp-a", "WRONG_MOVIE")
	e.waitReviews(t, 1)
	e.insert(t, "fp-b", "RIGHT_MOVIE")
	e.waitReviews(t, 2)
	ids := []string{e.m.Reviews()[0].ID, e.m.Reviews()[1].ID}

	ctx := context.Background()
	ends := make(chan error, 2)
	approve := func(id string) { _, err := e.m.ApproveReview(ctx, id, nil); ends <- err }
	go approve(ids[0])
	app.waitStarted(t, 1)
	if r := e.m.Reviews(); len(r) != 1 || r[0].ID != ids[1] {
		t.Fatalf("waiting for review: %+v", r)
	}
	if _, err := e.m.ApproveReview(ctx, ids[0], nil); err == nil || err.Error() != "already importing" {
		t.Fatalf("approved twice: %v", err)
	}
	if err := e.m.DiscardReview(ids[0]); err == nil {
		t.Fatal("discarded during its import")
	}
	go approve(ids[1])
	app.waitStarted(t, 2)
	app.letGo()
	for range 2 {
		if err := <-ends; err != nil {
			t.Fatal(err)
		}
	}
	if len(e.st.Reviews()) != 0 {
		t.Fatal("reviews left")
	}
	for _, id := range ids {
		if j, _ := e.m.Record(id); j.Stage != StageDone || importFailed(j) {
			t.Fatalf("%s: %s %+v", id, j.Stage, j.Outputs)
		}
	}
}

// A Discord message says how an import ended, however long it takes.
func TestDiscordLongImport(t *testing.T) {
	e, app := twoFilms(t)
	e.cfg.Arr.ImportPolicy = PolicyVerified
	e.set(t)
	app.hold = true
	stop := e.run(t)
	e.insert(t, "fp-a", "WRONG_MOVIE")
	e.waitReviews(t, 1)
	id := e.m.Reviews()[0].ID
	answer := make(chan string, 1)
	go func() { answer <- e.m.DiscordAction(context.Background(), "mr:approve:"+id) }()
	app.waitStarted(t, 1)
	select {
	case got := <-answer:
		t.Fatalf("answered %q during the import", got)
	case <-time.After(100 * time.Millisecond):
	}
	app.letGo()
	if got := <-answer; got != "✅ Imported 1 title(s)" {
		t.Fatalf("answer = %q", got)
	}
	stop()
	if got := e.m.DiscordAction(context.Background(), "mr:retry:"+id); got != "Failed: Media Ripper is stopping" {
		t.Fatalf("answer = %q", got)
	}
}

func (e *env) waitReviews(t *testing.T, n int) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); len(e.m.Reviews()) < n; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d reviews, want %d", len(e.m.Reviews()), n)
		}
	}
}

// A person's request is answered while its import goes on.
func TestBackground(t *testing.T) {
	e := setup(t, movieInfo, nil)
	ended := make(chan error, 1)
	slow := func(ctx context.Context) { <-ctx.Done(); ended <- ctx.Err() }
	stop := e.run(t)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		e.m.mu.Lock()
		on := e.m.runCtx != nil
		e.m.mu.Unlock()
		if on {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("not running")
		}
	}
	if done, err := e.m.Background(5*time.Second, func(context.Context) {}); !done || err != nil {
		t.Fatal("a quick one is waited for")
	}
	if done, err := e.m.Background(10*time.Millisecond, slow); done || err != nil {
		t.Fatal("a slow one is not")
	}
	stop() // Run waits for it
	select {
	case <-ended:
	default:
		t.Fatal("Run returned before the import had ended")
	}
	if done, err := e.m.Background(time.Second, func(context.Context) { t.Error("started while stopping") }); done || err == nil {
		t.Fatal("nothing starts while stopping")
	}
}

func TestImportWait(t *testing.T) {
	cfg := config.Default()
	rt := &runtime{cfg: &cfg}
	if got := importWait(rt, []Output{{Size: 1 << 20}}); got != 10*time.Minute {
		t.Errorf("small file: %s", got)
	}
	if got := importWait(rt, []Output{{Size: 60e9}, {Size: 20e9}}); got < 4*time.Hour || got > 5*time.Hour {
		t.Errorf("80 GB: %s", got)
	}
}

func recordOf(t *testing.T, raw json.RawMessage) Job {
	t.Helper()
	var j Job
	if err := json.Unmarshal(raw, &j); err != nil {
		t.Fatal(err)
	}
	return j
}
