package pipeline

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/arr"
	"github.com/sourcequality/media-ripper/internal/store"
)

func (e *env) clear(t *testing.T, want int, ids ...string) {
	t.Helper()
	if res := e.clearAll(t, ids...); res.Cleared != want {
		t.Fatalf("cleared %+v of %v, want %d", res, ids, want)
	}
}

// clearAll clears records with the files that a person would be shown.
func (e *env) clearAll(t *testing.T, ids ...string) ClearResult {
	t.Helper()
	files, err := e.m.StagedFiles(ids)
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.m.ClearRecords(context.Background(), ids, files)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func there(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Clearing a failed copy loses the retry, not the rip: the disc put back in
// is finished from the titles that were kept.
func TestClearFailedCopyKeepsRip(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrix()})
	rips := filepath.Join(t.TempDir(), "rips.log")
	t.Setenv("FAKE_LOG", rips)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go e.m.Run(ctx)
	j, unblock := failedCopy(t, e)
	e.waitEject(t, 1)
	if _, err := e.st.Scan(j.ID); err != nil {
		t.Fatalf("no scan kept: %v", err)
	}
	// The disc had been ripped before, which would turn it away.
	if err := e.st.MarkDisc(store.DiscRecord{Fingerprint: "fp-matrix"}); err != nil {
		t.Fatal(err)
	}

	e.clear(t, 1, j.ID)
	if _, ok := e.m.Record(j.ID); ok {
		t.Fatal("record still there")
	}
	for _, r := range e.m.Snapshot().Recent {
		if r.ID == j.ID {
			t.Fatal("still among the recent jobs")
		}
	}
	if _, err := e.st.Scan(j.ID); !os.IsNotExist(err) {
		t.Fatalf("scan left behind: %v", err)
	}
	if _, err := e.m.RetryDelivery(j.ID); err == nil {
		t.Fatal("a cleared job was retried")
	}
	if _, err := os.Stat(filepath.Join(e.cfg.RipDir(), "fp-matrix", resumeFile)); err != nil {
		t.Fatalf("kept rip gone: %v", err)
	}

	unblock()
	before, _ := os.ReadFile(rips)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	assertDelivered(t, e, e.waitHistory(t, func(j Job) bool { return j.Stage == StageDone }))
	if after, _ := os.ReadFile(rips); len(before) == 0 || string(after) != string(before) {
		t.Fatalf("ripped again: %q, was %q", after, before)
	}
}

// A failed import can be cleared; what it left in staging goes with it, and
// the disc is ripped again when it goes back in.
func TestClearFailedImport(t *testing.T) {
	var up atomic.Bool
	e, _ := radarrEnv(t, func(*http.Request) bool { return !up.Load() })
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go e.m.Run(ctx)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	j := e.waitDone(t)
	if !importFailed(j) {
		t.Fatalf("import should have failed: %+v", j.Outputs)
	}

	e.waitFinalized(t, j.ID)
	e.waitEject(t, 1)

	// While its import runs again it is not to be cleared.
	release, err := e.m.claim(j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if res := e.clearAll(t, j.ID, "unknown"); res != (ClearResult{Kept: 1}) || !there(j.Outputs[0].Path) {
		t.Errorf("%+v during a retry", res)
	}
	release()
	// Nor the other way round.
	clearing := e.m.claimRecords([]string{j.ID})
	if _, err := e.m.RetryImport(ctx, j.ID); err != errCleared {
		t.Errorf("retry of a record being cleared: %v", err)
	}
	e.m.releaseRecords(clearing)
	if _, err := e.m.RetryImport(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetImportPending(j.ID, true); err != nil {
		t.Fatal(err)
	}
	e.clear(t, 0, j.ID)
	if err := e.st.SetImportPending(j.ID, false); err != nil {
		t.Fatal(err)
	}

	up.Store(true)
	e.clear(t, 1, j.ID)
	if _, ok := e.m.Record(j.ID); ok {
		t.Fatal("record still there")
	}
	if there(j.Outputs[0].Path) || there(filepath.Dir(j.Outputs[0].Path)) {
		t.Fatal("staged file left behind")
	}
	tried := map[string]int{}
	e.m.retryFailedImports(ctx, arr.Radarr, tried, time.Now().Add(24*time.Hour))
	if len(tried) != 0 {
		t.Fatalf("a cleared import was retried: %v", tried)
	}
	e.drv.insert("fp-matrix", "THE_MATRIX")
	if again := e.waitDone(t); again.ID == j.ID || again.Stage != StageDone {
		t.Fatalf("ripped again: %+v", again)
	}
}

// A disc stays known as ripped when another record has it in the library.
func TestClearFailedImportOfRippedDisc(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrix()})
	for id, im := range map[string]string{"first": "imported", "second": "not imported: timeout"} {
		if err := e.st.AppendHistory(historyRecord(Job{ID: id, Fingerprint: "fp", Stage: StageDone, Outputs: []Output{{Path: "/x/" + id, Import: im}}})); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.st.MarkDisc(store.DiscRecord{Fingerprint: "fp"}); err != nil {
		t.Fatal(err)
	}
	e.clear(t, 1, "first", "second")
	if _, ok := e.st.Disc("fp"); !ok {
		t.Fatal("a disc in the library would be ripped again")
	}
}

// A job counts as busy until its new record is written, and one that waits to
// be carried on after a restart from the start.
func TestClearRecordsSparesUnfinishedWork(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrix()})
	failed := func(id string) Job {
		j := Job{ID: id, Fingerprint: "fp-" + id, Stage: StageFailed}
		if err := e.st.AppendHistory(historyRecord(j)); err != nil {
			t.Fatal(err)
		}
		return j
	}
	copied := newJob("/dev/fake0", e.m.rt.Load())
	copied.ID, copied.Stage = failed("copied").ID, StageDone // its record still says failed
	e.m.remember(copied)
	e.m.setFinishing(copied, true)
	e.clear(t, 0, "copied")
	e.m.setFinishing(copied, false)

	e.drv.insert("fp-matrix", "THE_MATRIX")
	scan, err := e.m.ScanOnly(context.Background(), "/dev/fake0")
	if err != nil || scan.Selection == nil {
		t.Fatalf("scan: %v %+v", err, scan)
	}
	_ = e.drv.Eject()
	ids := []string{"paused1", "paused2"}
	for _, id := range ids {
		j := scan.Snapshot()
		j.ID, j.Fingerprint, j.Ejected, j.DryRun = id, failed(id).Fingerprint, true, false
		ws := workDir(e.cfg, &j)
		if err := os.MkdirAll(ws, 0o755); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(ws, "Disc_t00.mkv")
		if err := os.WriteFile(file, []byte(id), 0o644); err != nil {
			t.Fatal(err)
		}
		rs := openResume(ws, &j, true)
		if err := rs.begin(id, j.StartedAt); err != nil {
			t.Fatal(err)
		}
		if err := rs.markRipped(j.Selection.Picks[0].Title.ID, file); err != nil {
			t.Fatal(err)
		}
		if err := markInterrupted(ws, j); err != nil {
			t.Fatal(err)
		}
	}
	e.m.deliverSlot <- struct{}{} // another job is copying
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go e.m.Run(ctx)
	eventually(t, "the first one to be carried on", func() bool { return e.m.finishingDisc("fp-paused1") })
	if e.m.finishingDisc("fp-paused2") {
		t.Fatal("both at once: the second one is to wait")
	}
	e.clear(t, 0, ids...)
	<-e.m.deliverSlot
	for _, id := range ids {
		if j := e.waitJobStage(t, id, StageDone); len(j.Outputs) != 1 {
			t.Fatalf("%s: %+v", id, j.Outputs)
		}
	}
}

// Only discs that came to nothing go, and none that something still needs.
func TestClearRecordsKeepsTheRest(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrix()})
	add := func(id string, stage Stage, imports ...string) {
		j := Job{ID: id, Stage: stage, Label: id}
		for _, im := range imports {
			j.Outputs = append(j.Outputs, Output{Path: "/x/" + id, Import: im})
		}
		if err := e.st.AppendHistory(historyRecord(j)); err != nil {
			t.Fatal(err)
		}
	}
	add("failed", StageFailed)
	add("cancelled", StageCancelled)
	add("skipped", StageSkipped)
	add("discarded", StageReview)
	add("imported", StageDone, "imported")
	add("staged", StageDone, "")
	add("one-left-out", StageDone, "imported", "not imported: not an upgrade")
	if err := e.st.AppendHistory(historyRecord(Job{ID: "extra-left-out", Stage: StageDone, Outputs: []Output{{Import: "imported"}, {Extra: "Trailers", Import: "not placed: permission"}}})); err != nil {
		t.Fatal(err)
	}
	if err := e.st.AppendHistory(historyRecord(Job{ID: "extra-waits", Stage: StageDone, Outputs: []Output{{Import: "not imported: timeout"}, {Extra: "Trailers"}}})); err != nil {
		t.Fatal(err)
	}
	add("review", StageReview)
	add("part", StageFailed)
	add("running", StageFailed)
	add("later-imported", StageDone, "not imported: timeout")
	add("later-imported", StageDone, "imported")
	add("other", StageFailed) // not asked for
	if err := e.st.SaveReview("review", Job{ID: "review"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.UpdateFilmSet("tmdb-1", func(f *store.FilmSet) error {
		f.Total, f.Parts[1] = 2, store.FilmPart{JobID: "part"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	live := newJob("/dev/fake0", e.m.rt.Load())
	live.ID, live.Stage = "running", StageDelivering
	e.m.remember(live)

	e.clear(t, 5, "failed", "cancelled", "skipped", "discarded", "extra-waits", "one-left-out", "extra-left-out", "imported", "staged", "review", "part", "running", "later-imported", "unknown")
	for id, want := range map[string]bool{"failed": false, "cancelled": false, "skipped": false, "discarded": false, "extra-waits": false,
		"one-left-out": true, "extra-left-out": true,
		"imported": true, "staged": true, "review": true, "part": true, "running": true, "later-imported": true, "other": true} {
		if _, ok := e.m.Record(id); ok != want {
			t.Errorf("%s: kept = %v, want %v", id, ok, want)
		}
	}
	e.clear(t, 0, "failed", "imported")
}

// Only files in the staging folder go, and none that anything else needs or
// that the person was not shown.
func TestClearDeletesOnlyItsStagedFiles(t *testing.T) {
	e, app := twoFilms(t)
	at := func(p string) string { return filepath.Join(e.out, "_incoming", p) }
	mine := e.failed(t, "mine", film("Wrong Movie", 2000, 1), timedOut, "Mine/a.mkv", 1000, "_extras/mine/Mine/Trailers/t.mkv", 100, "Shared/s.mkv", 10, "Mine/again.mkv", 30)
	e.failed(t, "other", film("Right Movie", 2001, 2), timedOut, "Shared/s.mkv", 10)
	write(t, at("Mine/again.mkv"), 31) // another rip by now
	write(t, at("Mine/notes.txt"), 5)
	library := filepath.Join(e.out, "movies", "Library", "l.mkv")
	write(t, library, 50)
	outside := Job{ID: "outside", Stage: StageFailed, Outputs: []Output{{Path: library, Size: 50}, {Path: at("../movies/Library/l.mkv"), Size: 50}, {Path: at("") + "/../movies/Library/l.mkv", Size: 50}}}
	if err := e.st.AppendHistory(historyRecord(outside)); err != nil {
		t.Fatal(err)
	}

	files, err := e.m.StagedFiles([]string{"mine", "outside"})
	if err != nil || len(files) != 2 || files[0].Path != mine.Outputs[0].Path || files[0].Size != 1000 || files[0].Library != "none" {
		t.Fatalf("files = %+v, %v", files, err)
	}
	// Not shown, or not all of them: everything stays.
	for _, shown := range [][]StagedFile{nil, files[:1]} {
		res, err := e.m.ClearRecords(context.Background(), []string{"mine"}, shown)
		if err != nil || res.Cleared != 0 || res.Kept != 1 || res.Files != 0 || res.Error == "" || !there(files[0].Path) {
			t.Fatalf("%+v, %v", res, err)
		}
	}
	// Nor while Radarr does not answer, or has the staged file as its own.
	app.set(func() { app.down = true })
	if res := e.clearAll(t, "mine"); res.Cleared != 0 || res.Error == "" || !there(files[0].Path) {
		t.Fatalf("%+v while Radarr was away", res)
	}
	app.set(func() { app.down = false })
	app.add(1, true)
	app.set(func() {
		app.ghosts = map[int][]map[string]any{1: {{"id": 9, "path": files[0].Path, "size": 1000}}}
	})
	if res := e.clearAll(t, "mine"); res.Cleared != 0 || !there(files[0].Path) {
		t.Fatalf("%+v of a library file", res)
	}
	app.set(func() { app.ghosts = nil })

	if res := e.clearAll(t, "mine", "outside"); res != (ClearResult{Cleared: 2, Files: 2, Bytes: 1100}) {
		t.Fatalf("%+v", res)
	}
	for p, want := range map[string]bool{files[0].Path: false, at("_extras"): false, at("Shared/s.mkv"): true, at("Mine/again.mkv"): true, at("Mine/notes.txt"): true, library: true} {
		if there(p) != want {
			t.Errorf("%s: there = %v, want %v", p, !want, want)
		}
	}
	// The last record that lists a file takes it along.
	if res := e.clearAll(t, "other"); res.Files != 1 || there(at("Shared")) {
		t.Fatalf("%+v", res)
	}
}

// A share that is not mounted has no files, which does not mean that they are
// gone.
func TestClearWithoutStagingFolder(t *testing.T) {
	e, _ := twoFilms(t)
	e.failed(t, "a", film("Wrong Movie", 2000, 1), timedOut, "A/a.mkv", 1000)
	away := e.out + "-away"
	if err := os.Rename(e.out, away); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(e.out, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.StagedFiles([]string{"a"}); err != errNoStaging {
		t.Fatal(err)
	}
	if _, err := e.m.ClearRecords(context.Background(), []string{"a"}, nil); err != errNoStaging {
		t.Fatal(err)
	}
	if _, ok := e.m.Record("a"); !ok {
		t.Fatal("cleared")
	}
}
