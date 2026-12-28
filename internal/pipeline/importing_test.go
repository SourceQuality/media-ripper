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
	"github.com/sourcequality/media-ripper/internal/metadata"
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

// After a crash during an import there is no record, only the workspace.
func TestCrashDuringImport(t *testing.T) {
	e, app := twoFilms(t)
	app.hold = true
	e.run(t)
	e.insert(t, "fp-a", "WRONG_MOVIE")
	app.waitStarted(t, 1)

	// The state and workspace as a crash would leave them.
	cfg := *e.cfg
	cfg.Workspace = filepath.Join(t.TempDir(), "work")
	if out, err := exec.Command("cp", "-a", e.cfg.Workspace, cfg.Workspace).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	st, err := store.Open(cfg.StateDir())
	if err != nil {
		t.Fatal(err)
	}
	id := e.m.Snapshot().Finishing[0].ID
	deps := e.m.deps
	deps.Config, deps.Store = &cfg, st
	deps.OpenDrive = func(string) (drive.Drive, error) { return &fakeDrive{path: "/dev/fake0", status: drive.NoDisc}, nil }
	after := &env{cfg: &cfg, st: st, m: New(deps), out: e.out}
	after.set(t)
	go func() { time.Sleep(300 * time.Millisecond); app.letGo() }()
	after.run(t)
	j := after.waitHistory(t, titleIs("Wrong Movie"))
	if j.ID != id || importFailed(j) || app.started() != 1 {
		t.Fatalf("job %s (want %s): %+v, %d imports", j.ID, id, j.Outputs, app.started())
	}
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
	if !strings.HasPrefix(j.Outputs[0].Import, "not imported: radarr: still importing after ") || !stillImporting(j) || transientFailure(j) {
		t.Fatalf("import = %q", j.Outputs[0].Import)
	}
	ctx := context.Background()
	if res, err := e.m.checkImports(ctx, stillImporting); err != nil || res != (ImportCheck{Missing: 1}) {
		t.Fatalf("too early: %+v, %v", res, err)
	}
	app.letGo()
	if res, err := e.m.checkImports(ctx, stillImporting); err != nil || res != (ImportCheck{Imported: 1}) {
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

// Discord takes no answer after 15 minutes, so a long import is announced
// first; its own message says how it ended.
func TestDiscordLongImport(t *testing.T) {
	was := discordWait
	discordWait = 50 * time.Millisecond
	t.Cleanup(func() { discordWait = was })
	e, app := twoFilms(t)
	e.cfg.Arr.ImportPolicy = PolicyVerified
	e.set(t)
	app.hold = true
	e.run(t)
	e.insert(t, "fp-a", "WRONG_MOVIE")
	e.waitReviews(t, 1)
	id := e.m.Reviews()[0].ID
	if got := e.m.DiscordAction(context.Background(), "mr:approve:"+id); got != "📥 Importing" {
		t.Fatalf("answer = %q", got)
	}
	app.waitStarted(t, 1)
	app.letGo()
	e.waitHistory(t, func(j Job) bool { return j.ID == id && j.Stage == StageDone && !importFailed(j) })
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
	if !e.m.Background(5*time.Second, func(context.Context) {}) {
		t.Fatal("a quick one is waited for")
	}
	if e.m.Background(10*time.Millisecond, slow) {
		t.Fatal("a slow one is not")
	}
	stop() // Run waits for it
	select {
	case <-ended:
	default:
		t.Fatal("Run returned before the import had ended")
	}
	if e.m.Background(time.Second, func(context.Context) { t.Error("started while stopping") }) {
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
