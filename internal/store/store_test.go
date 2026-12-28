package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if n := s.NextEpisode("tmdb:1", 1); n != 1 {
		t.Fatalf("fresh next = %d", n)
	}
	if err := s.SetNextEpisode("tmdb:1", 1, 5, 2); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkDisc(DiscRecord{Fingerprint: "abc", Label: "X", Title: "X (2000)"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendHistory(map[string]string{"id": "1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendHistory(map[string]string{"id": "2"}); err != nil {
		t.Fatal(err)
	}

	// Reopen: everything persisted.
	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if n := s2.NextEpisode("TMDB:1", 1); n != 5 {
		t.Fatalf("next after reopen = %d", n)
	}
	if r, ok := s2.Disc("abc"); !ok || r.Title != "X (2000)" || r.RippedAt.IsZero() {
		t.Fatalf("disc = %+v %v", r, ok)
	}
	h, err := s2.History(1)
	if err != nil || len(h) != 1 || string(h[0]) != `{"id":"2"}` {
		t.Fatalf("history = %s %v", h, err)
	}
	if err := s2.ResetSeries("tmdb:1", 0); err != nil {
		t.Fatal(err)
	}
	if n := s2.NextEpisode("tmdb:1", 1); n != 1 {
		t.Fatalf("after reset = %d", n)
	}
	if err := s2.ForgetDisc("abc"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s2.Disc("abc"); ok {
		t.Fatal("disc still known")
	}
}

func TestCorruptFile(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "series.json"), []byte("{not json"), 0o644)
	if _, err := Open(dir); err == nil {
		t.Fatal("expected error for corrupt state")
	}
}

func TestReviewsAndMatchesPersist(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.SaveReview("20261003-230000-002", map[string]string{"id": "b"})
	_ = s.SaveReview("20261003-220000-001", map[string]string{"id": "a"})
	_ = s.SetDiscMatch("fp", DiscMatch{Kind: "tv", Title: "The Twilight Zone", Year: 1959, Season: 1, Episodes: map[int]int{3: 16, 4: 17}})
	s2, _ := Open(dir)
	got := s2.Reviews()
	var first map[string]string
	if len(got) == 2 {
		_ = json.Unmarshal(got[0], &first)
	}
	if first["id"] != "a" {
		t.Fatalf("reviews = %s", got)
	}
	if m, ok := s2.DiscMatch("fp"); !ok || m.Episodes[4] != 17 || m.ConfirmedAt.IsZero() {
		t.Fatalf("match = %+v %v", m, ok)
	}
	_ = s2.DeleteReview("20261003-220000-001")
	if _, ok := s2.Review("20261003-220000-001"); ok || len(s2.Reviews()) != 1 {
		t.Fatal("review not deleted")
	}
}

func TestHistoryNewestRecordWins(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range []map[string]string{{"id": "a", "v": "old"}, {"id": "b"}, {"id": "a", "v": "new"}} {
		if err := s.AppendHistory(rec); err != nil {
			t.Fatal(err)
		}
	}
	h, _ := s.History(0)
	if len(h) != 2 || !strings.Contains(string(h[0]), `"new"`) || !strings.Contains(string(h[1]), `"b"`) {
		t.Fatalf("history = %s", h)
	}
	if h, _ := s.History(1); len(h) != 1 || !strings.Contains(string(h[0]), `"new"`) {
		t.Fatalf("limited history = %s", h)
	}
}

func TestPendingImportsPersist(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir)
	_ = s.SetImportPending("job-2", true)
	_ = s.SetImportPending("job-1", true)
	_ = s.SetImportPending("job-2", false)
	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := s2.PendingImports(); len(got) != 1 || got[0] != "job-1" {
		t.Fatalf("pending = %v", got)
	}
}

func TestRemoveHistory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "history.jsonl")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	all := func(string, json.RawMessage) bool { return true }
	if gone, err := s.RemoveHistory(all); err != nil || gone != nil {
		t.Fatalf("no history yet: %v %v", gone, err)
	}
	// Records may be edited by hand: a line that is none stays as it is.
	lines := `{"id":"a","n":1}
{"id":"b","n":1}
{"id":"a","n":2}
half a rec
{"n":3}
{"id":"c","n":1}
`
	if err := os.WriteFile(path, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	for slug, id := range map[string]string{"d1": "a", "d2": "b"} {
		if err := s.MarkBoxSetDisc(BoxSet{Title: "Set"}, slug, RippedDisc{JobID: id}); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]string{}
	gone, err := s.RemoveHistory(func(id string, newest json.RawMessage) bool {
		seen[id] = string(newest)
		return id == "a"
	})
	if err != nil || len(gone) != 1 || gone[0] != "a" {
		t.Fatalf("gone = %v %v", gone, err)
	}
	if seen["a"] != `{"id":"a","n":2}` {
		t.Fatalf("judged by %s, not the newest record", seen["a"])
	}
	want := strings.NewReplacer(`{"id":"a","n":1}`+"\n", "", `{"id":"a","n":2}`+"\n", "").Replace(lines)
	if data, _ := os.ReadFile(path); string(data) != want {
		t.Fatalf("history is now:\n%s", data)
	}
	// The box set still has the disc, but no link to its page.
	if s, err = Open(dir); err != nil {
		t.Fatal(err)
	}
	if r := s.BoxSets()[0].Ripped; len(r) != 2 || r["d1"].JobID != "" || r["d2"].JobID != "b" {
		t.Fatalf("box set: %+v", r)
	}
	if err := s.AppendHistory(map[string]string{"id": "d"}); err != nil {
		t.Fatal(err)
	}
	if h, _ := s.History(1); len(h) != 1 || string(h[0]) != `{"id":"d"}` {
		t.Fatalf("newest = %s", h)
	}

	// What is still to be finished is not even offered.
	if err := s.SetImportPending("b", true); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveReview("c", map[string]string{"id": "c"}); err != nil {
		t.Fatal(err)
	}
	if gone, err := s.RemoveHistory(all); err != nil || len(gone) != 1 || gone[0] != "d" {
		t.Fatalf("gone = %v %v", gone, err)
	}
}

// The name of a show outlives the records of its discs.
func TestNameSeries(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, series := range []string{"tmdb:1", "tmdb:2"} {
		if err := s.SetNextEpisode(series, 1, 5, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.NameSeries(map[string]string{"tmdb:1": "Friends", "tmdb:3": "Other"}); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, p := range s.Series() {
		got[p.Series] = p.Title
	}
	if len(got) != 2 || got["tmdb:1"] != "Friends" || got["tmdb:2"] != "" || s.NextEpisode("tmdb:1", 1) != 5 {
		t.Fatalf("series: %v", got)
	}
}

func TestUpdateHistory(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if ids, err := s.UpdateHistory(func(string, json.RawMessage) any { return 1 }); err != nil || ids != nil {
		t.Fatalf("no history yet: %v %v", ids, err)
	}
	file := filepath.Join(dir, "history.jsonl")
	old := `{"id":"a","n":1}` + "\n" + `{"id":"b","n":1}` + "\nnot json\n" + `{"id":"a","n":2}` + "\n" + `{"id":"c","n":1}`
	if err := os.WriteFile(file, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if ids, err := s.UpdateHistory(func(string, json.RawMessage) any { return nil }); err != nil || len(ids) != 0 {
		t.Fatalf("nothing to change: %v %v", ids, err)
	}
	if data, _ := os.ReadFile(file); string(data) != old {
		t.Fatalf("changed: %s", data)
	}
	ids, err := s.UpdateHistory(func(id string, newest json.RawMessage) any {
		if id == "b" {
			return nil
		}
		if id == "a" && string(newest) != `{"id":"a","n":2}` {
			t.Errorf("not the newest: %s", newest)
		}
		return map[string]any{"id": id, "n": 3}
	})
	if err != nil || strings.Join(ids, ",") != "a,c" {
		t.Fatalf("ids = %v, %v", ids, err)
	}
	want := `{"id":"a","n":1}` + "\n" + `{"id":"b","n":1}` + "\nnot json\n" + `{"id":"a","n":3}` + "\n" + `{"id":"c","n":3}` + "\n"
	if data, _ := os.ReadFile(file); string(data) != want {
		t.Fatalf("history = %s", data)
	}
	if err := s.AppendHistory(map[string]any{"id": "d"}); err != nil {
		t.Fatal(err)
	}
	if h, _ := s.History(0); len(h) != 4 || string(h[0]) != `{"id":"d"}` {
		t.Fatalf("after an append: %s", h)
	}
}
