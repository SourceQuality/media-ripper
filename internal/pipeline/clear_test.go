package pipeline

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/store"
)

func (e *env) clear(t *testing.T, want int, ids ...string) {
	t.Helper()
	if n, err := e.m.ClearRecords(ids); err != nil || n != want {
		t.Fatalf("cleared %d of %v, want %d (err %v)", n, ids, want, err)
	}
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

// A failed import can be cleared; what it left in staging stays there.
func TestClearFailedImport(t *testing.T) {
	e, _ := radarrEnv(t, func(*http.Request) bool { return true })
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go e.m.Run(ctx)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	j := e.waitDone(t)
	if !importFailed(j) {
		t.Fatalf("import should have failed: %+v", j.Outputs)
	}

	// While its import runs again, it is not to be cleared.
	if err := e.st.SetImportPending(j.ID, true); err != nil {
		t.Fatal(err)
	}
	e.clear(t, 0, j.ID)
	if err := e.st.SetImportPending(j.ID, false); err != nil {
		t.Fatal(err)
	}

	e.clear(t, 1, j.ID)
	if _, ok := e.m.Record(j.ID); ok {
		t.Fatal("record still there")
	}
	if _, err := os.Stat(j.Outputs[0].Path); err != nil {
		t.Fatalf("staged file gone: %v", err)
	}
	if _, ok := e.st.Disc("fp-matrix"); !ok {
		t.Fatal("the disc is no longer known as ripped")
	}
	tried := map[string]int{}
	e.m.retryFailedImports(ctx, tried, time.Now().Add(24*time.Hour))
	if len(tried) != 0 {
		t.Fatalf("a cleared import was retried: %v", tried)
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

	e.clear(t, 4, "failed", "cancelled", "skipped", "discarded", "imported", "staged", "review", "part", "running", "later-imported", "unknown")
	for id, want := range map[string]bool{"failed": false, "cancelled": false, "skipped": false, "discarded": false,
		"imported": true, "staged": true, "review": true, "part": true, "running": true, "later-imported": true, "other": true} {
		if _, ok := e.m.Record(id); ok != want {
			t.Errorf("%s: kept = %v, want %v", id, ok, want)
		}
	}
	e.clear(t, 0, "failed", "imported")
}
