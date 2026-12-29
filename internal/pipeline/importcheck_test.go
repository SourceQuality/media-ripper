package pipeline

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/arr"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/notify"
)

const timedOut = "not imported: radarr: ManualImport did not finish within 10m0s"

func write(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if filepath.Ext(path) == ".mkv" && size >= 21 {
		cutMKV(t, path, size, size) // a whole one
		return
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
}

// failed records a disc whose import did not go through, with its files in
// staging: their names and sizes, in pairs.
func (e *env) failed(t *testing.T, id string, ident *metadata.Identity, why string, files ...any) Job {
	t.Helper()
	j := Job{ID: id, Fingerprint: "fp-" + id, Stage: StageDone, Identity: ident, FinishedAt: time.Now().Add(time.Second).Truncate(time.Second), Elapsed: "1h2m",
		Warnings: []string{"radarr import: ManualImport did not finish within 10m0s"}}
	for i := 0; i < len(files); i += 2 {
		p := filepath.Join(e.out, "_incoming", files[i].(string))
		write(t, p, files[i+1].(int))
		j.Outputs = append(j.Outputs, Output{Path: p, Size: int64(files[i+1].(int)), TitleID: i / 2, RippedAs: "Disc_t00.mkv", Import: why})
	}
	if err := e.st.AppendHistory(historyRecord(j)); err != nil {
		t.Fatal(err)
	}
	return j
}

func (e *env) check(t *testing.T, want ImportCheck) {
	t.Helper()
	got, err := e.m.CheckImports(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got.Error = strings.SplitN(got.Error, ":", 2)[0]
	if got != want {
		t.Fatalf("check = %+v, want %+v", got, want)
	}
}

func (e *env) staged() StagedCopies { return e.m.Snapshot().Staged }

// Of all the imports that were given up, those that Radarr went on with and
// finished are marked; the others keep their error and their retry.
func TestCheckImports(t *testing.T) {
	e, app := twoFilms(t)
	made := e.failed(t, "made", film("Wrong Movie", 2000, 1), timedOut, "Wrong Movie (2000)/a.mkv", 1000)
	other := e.failed(t, "other", film("Right Movie", 2001, 2), timedOut, "Right Movie (2001)/b.mkv", 2000)
	e.failed(t, "absent", film("Third Movie", 2002, 3), timedOut, "Third Movie (2002)/c.mkv", 3000)
	e.failed(t, "nobody", &metadata.Identity{Kind: metadata.KindUnknown, Title: "X"}, timedOut, "X/x.mkv", 10)
	fine := e.failed(t, "fine", film("Third Movie", 2002, 3), "imported", "Third Movie (2002)/d.mkv", 5)
	before, _ := e.st.History(0)

	// In the library under Radarr's own name, and the other one as another
	// release of the same movie.
	write(t, filepath.Join(app.add(1, true)["path"].(string), "Wrong.Movie.2000.Remux.mkv"), 1000)
	write(t, filepath.Join(app.add(2, true)["path"].(string), "Right.Movie.2001.WEB.mkv"), 1999)

	e.check(t, ImportCheck{Imported: 1, Missing: 2, Unknown: 1, Error: "Radarr or Sonarr is not configured"})
	got, _ := e.m.Record("made")
	if importFailed(got) || len(got.Warnings) != 0 || got.Outputs[0].RippedAs != "Disc_t00.mkv" || got.Elapsed != made.Elapsed || !got.FinishedAt.Equal(made.FinishedAt) {
		t.Fatalf("made: %+v", got)
	}
	if got, _ := e.m.Record("other"); got.Outputs[0].Import != timedOut || len(got.Warnings) != 1 {
		t.Fatalf("other: %+v", got)
	}
	// In place: the order stays, and nobody is told or asked twice.
	after, _ := e.st.History(0)
	if len(after) != len(before) {
		t.Fatalf("%d records, had %d", len(after), len(before))
	}
	for i := range after {
		if recordOf(t, after[i]).ID != recordOf(t, before[i]).ID || recordOf(t, after[i]).ID != "made" && string(after[i]) != string(before[i]) {
			t.Errorf("record %d changed: %s", i, after[i])
		}
	}
	if app.started() != 0 || app.item(3) != nil {
		t.Fatal("a check only looks")
	}
	e.check(t, ImportCheck{Missing: 2, Unknown: 1, Error: "Radarr or Sonarr is not configured"})

	// Its staged copy is reported and stays, as does that of the disc whose
	// file is in no library.
	if s := e.staged(); s != (StagedCopies{Files: 2, Bytes: 1005}) {
		t.Fatalf("staged = %+v", s)
	}
	for _, j := range []Job{made, other, fine} {
		if _, err := os.Stat(j.Outputs[0].Path); err != nil {
			t.Fatal(err)
		}
	}
	res, err := e.m.DeleteStaged(context.Background())
	if err != nil || res.StagedCopies != (StagedCopies{Files: 1, Bytes: 1000}) || res.Kept != 1 || res.Error != "d.mkv is not in Radarr" {
		t.Fatalf("deleted = %+v, %v", res, err)
	}
	if _, err := os.Stat(filepath.Dir(made.Outputs[0].Path)); !os.IsNotExist(err) {
		t.Fatalf("folder left: %v", err)
	}
	for _, j := range []Job{other, fine} {
		if _, err := os.Stat(j.Outputs[0].Path); err != nil {
			t.Fatal(err)
		}
	}
	if s := e.staged(); s != (StagedCopies{Files: 1, Bytes: 5}) {
		t.Fatalf("staged = %+v", s)
	}
}

// Radarr's list can be older than a deleted file, and Radarr can be away.
func TestCheckImportsNeedsTheFile(t *testing.T) {
	e, app := twoFilms(t)
	e.failed(t, "gone", film("Wrong Movie", 2000, 1), timedOut, "Wrong Movie (2000)/a.mkv", 1000)
	it := app.add(1, true)
	app.set(func() {
		app.ghosts = map[int][]map[string]any{1: {{"id": 9, "path": filepath.Join(it["path"].(string), "a.mkv"), "size": 1000}}}
	})
	e.check(t, ImportCheck{Missing: 1})

	write(t, filepath.Join(it["path"].(string), "a.mkv"), 1000)
	app.set(func() { app.down = true })
	e.check(t, ImportCheck{Unknown: 1, Error: "radarr"})
	app.set(func() { app.down = false })
	e.check(t, ImportCheck{Imported: 1})

	// Away again: nothing is deleted on an old answer.
	app.set(func() { app.down = true })
	if res, err := e.m.DeleteStaged(context.Background()); err != nil || res.Files != 0 || res.Kept != 1 || res.Error == "" {
		t.Fatalf("res = %+v, %v", res, err)
	}
	if e.staged().Files != 1 {
		t.Fatal("deleted while Radarr was away")
	}
}

// Of a season's disc, each episode is looked for. One that is missing keeps
// the disc failed, and a retry brings in only that one.
func TestCheckImportsPartOfDisc(t *testing.T) {
	e, _, sonarr := titleEnv(t, movieInfo, fakeProvider{friendsTV()})
	e.set(t)
	id := friendsTV()
	id.Season = 1
	j := e.failed(t, "disc", id, strings.Replace(timedOut, "radarr", "sonarr", 1), "Friends (1994)/Season 01/e1.mkv", 1000, "Friends (1994)/Season 01/e2.mkv", 2000)
	it := sonarr.add(79168, true)
	write(t, filepath.Join(it["path"].(string), "Season 01", "one.mkv"), 1000)
	e.check(t, ImportCheck{Missing: 1})
	got, _ := e.m.Record("disc")
	if got.Outputs[0].Import != "imported" || got.Outputs[1].Import == "imported" || len(got.Warnings) != 1 || !importFailed(got) {
		t.Fatalf("outputs = %+v", got.Outputs)
	}
	if s := e.staged(); s != (StagedCopies{Files: 1, Bytes: 1000}) {
		t.Fatalf("staged = %+v", s)
	}
	r, err := e.m.RetryImport(context.Background(), "disc")
	if err != nil || importFailed(r) || sonarr.started() != 1 || len(sonarr.commands[0].files) != 1 {
		t.Fatalf("retry: %v %+v", err, r.Outputs)
	}
	if _, err := os.Stat(j.Outputs[1].Path); !os.IsNotExist(err) {
		t.Fatal("e2 still staged")
	}
}

// A disc's extras wait for its movie. They follow when the check finds it.
func TestCheckImportsPlacesExtras(t *testing.T) {
	e, app := twoFilms(t)
	j := e.failed(t, "film", film("Wrong Movie", 2000, 1), timedOut, "Wrong Movie (2000)/a.mkv", 1000, "_extras/film/Making Of.mkv", 50)
	if _, err := e.st.UpdateHistory(func(string, json.RawMessage) any {
		j.Outputs[1].Extra, j.Outputs[1].Import = "Featurettes", ""
		return historyRecord(j)
	}); err != nil {
		t.Fatal(err)
	}
	dir := app.add(1, true)["path"].(string)
	write(t, filepath.Join(dir, "x.mkv"), 1000)
	e.check(t, ImportCheck{Imported: 1})
	got, _ := e.m.Record("film")
	if importFailed(got) {
		t.Fatalf("outputs = %+v", got.Outputs)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "Featurettes", "Making Of.mkv")); len(m) != 1 {
		t.Fatalf("extras next to the movie: %v", m)
	}
}

// Whatever happens to a record while its disc is looked up wins.
func TestCheckImportsLeavesRecordsInUse(t *testing.T) {
	e, app := twoFilms(t)
	e.failed(t, "busy", film("Wrong Movie", 2000, 1), timedOut, "Wrong Movie (2000)/a.mkv", 1000)
	write(t, filepath.Join(app.add(1, true)["path"].(string), "a.mkv"), 1000)
	e.failed(t, "sent", film("Right Movie", 2001, 2), timedOut, "Right Movie (2001)/b.mkv", 2000)
	release, err := e.m.claim("busy")
	if err != nil {
		t.Fatal(err)
	}
	release2, err := e.m.claim("sent") // not found, but on its way
	if err != nil {
		t.Fatal(err)
	}
	e.check(t, ImportCheck{})
	release()
	release2()
	e.clear(t, 1, "sent")
	clearing := e.m.claimRecords([]string{"busy"})
	e.check(t, ImportCheck{})
	e.m.releaseRecords(clearing)
	e.clear(t, 1, "busy")
	e.check(t, ImportCheck{})
	if h, _ := e.st.History(0); len(h) != 0 {
		t.Fatalf("a cleared record is back: %s", h)
	}
}

// What is in the staging folder stays when the library is there too, when a
// later rip or another record needs it, or when imports are to copy.
func TestStagedCopiesKept(t *testing.T) {
	e, app := twoFilms(t)
	in := e.failed(t, "in", film("Wrong Movie", 2000, 1), "imported", "Wrong Movie (2000)/a.mkv", 1000)
	it := app.add(1, true)
	app.set(func() { it["path"] = filepath.Dir(in.Outputs[0].Path) }) // the library is the staging folder
	e.m.findStaged()
	if e.staged().Files != 1 {
		t.Fatalf("staged = %+v", e.staged())
	}
	res, err := e.m.DeleteStaged(context.Background())
	if err != nil || res.Files != 0 || res.Kept != 1 || !strings.HasPrefix(res.Error, "Radarr uses the staged file") {
		t.Fatalf("res = %+v, %v", res, err)
	}
	if _, err := os.Stat(in.Outputs[0].Path); err != nil {
		t.Fatal(err)
	}

	count := func(want int) {
		t.Helper()
		if e.m.findStaged(); e.staged().Files != want {
			t.Fatalf("staged = %+v, want %d", e.staged(), want)
		}
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(in.Outputs[0].Path, later, later); err != nil {
		t.Fatal(err)
	}
	count(0) // ripped again since
	past := time.Now().Add(-time.Hour)
	_ = os.Chtimes(in.Outputs[0].Path, past, past)
	count(1)
	e.failed(t, "again", film("Wrong Movie", 2000, 1), timedOut, "Wrong Movie (2000)/a.mkv", 1000)
	_ = os.Chtimes(in.Outputs[0].Path, past, past)
	count(0) // another disc's import needs it
	if res := e.clearAll(t, "again"); res.Cleared != 0 || !strings.HasPrefix(res.Error, "Radarr uses the staged file") {
		t.Fatalf("cleared = %+v", res)
	}
	if _, err := e.st.RemoveHistory(func(id string, _ json.RawMessage) bool { return id == "again" }); err != nil {
		t.Fatal(err)
	}
	count(1)
	e.cfg.Arr.Radarr.ImportMode = "copy"
	e.set(t)
	count(0)
}

// The first check, a minute after the start, is of everything; people hear
// of an import only when they were told that it was still going on.
func TestWatchImportChecks(t *testing.T) {
	first, every := importCheckFirst, importCheckEvery
	importCheckFirst, importCheckEvery = 10*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { importCheckFirst, importCheckEvery = first, every })
	e, app := twoFilms(t)
	hook := &fakeForum{}
	srv := httptest.NewServer(hook)
	t.Cleanup(srv.Close)
	e.m.deps.Notifier = &notify.Notifier{WebhookURL: srv.URL}
	e.set(t)
	e.failed(t, "old", film("Wrong Movie", 2000, 1), timedOut, "Wrong Movie (2000)/a.mkv", 1000)
	e.failed(t, "new", film("Right Movie", 2001, 2), "not imported: radarr: still importing after 5h", "Right Movie (2001)/b.mkv", 2000)
	write(t, filepath.Join(app.add(1, true)["path"].(string), "a.mkv"), 1000)
	it := app.add(2, true)
	app.set(func() {
		app.commands = []*fakeCommand{{id: 1, status: "started", files: []fakeImport{{Path: filepath.Join(e.out, "_incoming", "Right Movie (2001)/b.mkv")}}}}
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.m.watchImportChecks(ctx); close(done) }()
	defer cancel()
	wait := func(id string) {
		t.Helper()
		e.waitHistory(t, func(j Job) bool { return j.ID == id && !importFailed(j) })
	}
	wait("old")
	if j, _ := e.m.Record("new"); !importFailed(j) {
		t.Fatal("marked too early")
	}
	write(t, filepath.Join(it["path"].(string), "b.mkv"), 2000)
	wait("new")
	cancel()
	<-done
	if _, told := hook.seen(); len(told) != 1 || told[0].Type != "done" || told[0].ImportFailed || !strings.Contains(told[0].Title, "Right Movie") {
		t.Fatalf("told = %+v", told)
	}
}

// Only extras that could not be placed are missing: the film is there.
func TestCheckImportsIgnoresExtras(t *testing.T) {
	e, _ := twoFilms(t)
	j := e.failed(t, "film", film("Wrong Movie", 2000, 1), "imported", "Wrong Movie (2000)/a.mkv", 1000, "_extras/film/Making Of.mkv", 50)
	j.Outputs[1].Extra, j.Outputs[1].Import = "Featurettes", "not placed: no write permission"
	if err := e.st.AppendHistory(historyRecord(j)); err != nil {
		t.Fatal(err)
	}
	if !importFailed(j) {
		t.Fatal("it is a failed import")
	}
	e.check(t, ImportCheck{})
}

// An import that Radarr was at work on when it was given up, and then lost,
// is not waited for: it is tried again.
func TestCheckImportsRadarrLostIt(t *testing.T) {
	e, app := twoFilms(t)
	still := "not imported: radarr: still importing after 5h"
	j := e.failed(t, "film", film("Wrong Movie", 2000, 1), still, "Wrong Movie (2000)/Wrong Movie (2000).mkv", 1000)
	app.set(func() {
		app.commands = []*fakeCommand{{id: 1, status: "started", files: []fakeImport{{Path: j.Outputs[0].Path}}}}
	})
	e.check(t, ImportCheck{Missing: 1})
	if got, _ := e.m.Record("film"); got.Outputs[0].Import != still {
		t.Fatalf("Radarr is still at it: %q", got.Outputs[0].Import)
	}
	app.set(func() { app.commands[0].status = "orphaned" })
	e.check(t, ImportCheck{Missing: 1})
	got, _ := e.m.Record("film")
	if got.Outputs[0].Import != "not imported: radarr: restarted during the import" || !worthRetrying(got) || len(got.Warnings) != 1 {
		t.Fatalf("%q %v", got.Outputs[0].Import, got.Warnings)
	}
	e.m.retryFailedImports(context.Background(), arr.Sonarr, map[string]int{}, time.Now().Add(24*time.Hour))
	if app.started() != 1 {
		t.Fatal("not Sonarr's")
	}
	e.m.retryFailedImports(context.Background(), arr.Radarr, map[string]int{}, time.Now().Add(24*time.Hour))
	if got, _ := e.m.Record("film"); importFailed(got) || app.started() != 2 {
		t.Fatalf("%+v, %d imports", got.Outputs, app.started())
	}
}
