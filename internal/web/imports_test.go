package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/pipeline"
)

// An import that takes long does not keep the request waiting: it goes on,
// and the disc shows it. Failed ones can be checked, and what they left in
// staging is reported and deleted on demand.
func TestImportEndpoints(t *testing.T) {
	was := answerWait
	answerWait = 50 * time.Millisecond
	t.Cleanup(func() { answerWait = was })
	lib := t.TempDir()
	busy, slow := make(chan struct{}), make(chan struct{})
	close(slow)
	var gate sync.Mutex
	wait := func() { gate.Lock(); c := slow; gate.Unlock(); <-c }
	hold := func() chan struct{} { c := make(chan struct{}); gate.Lock(); slow = c; gate.Unlock(); return c }
	radarr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		say := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		file := map[string]any{"path": filepath.Join(lib, "film.mkv"), "size": 4}
		switch r.URL.Path {
		case "/api/v3/movie", "/api/v3/movie/lookup":
			say([]any{map[string]any{"id": 7, "title": "Film", "tmdbId": 5, "path": lib}})
		case "/api/v3/command":
			say([]any{})
		case "/api/v3/moviefile":
			<-busy
			say([]any{file})
		case "/api/v3/filesystem":
			wait()
			say(map[string]any{"files": []any{file}})
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(radarr.Close)
	var out string
	st, do := testServer(t, func(cfg *config.Config) {
		out = cfg.Output.Path
		cfg.Arr.Radarr = config.ArrApp{Enabled: true, URL: radarr.URL, APIKey: "k", ImportMode: "move"}
	})
	staged := filepath.Join(out, "_incoming", "Film", "film.mkv")
	record := func(id, why string) {
		t.Helper()
		_ = os.MkdirAll(filepath.Dir(staged), 0o755)
		if err := os.WriteFile(staged, []byte("film"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := st.AppendHistory(pipeline.Job{ID: id, Stage: pipeline.StageDone, FinishedAt: time.Now().Add(time.Minute),
			Identity: &metadata.Identity{Kind: metadata.KindMovie, Title: "Film", TMDBID: 5},
			Outputs:  []pipeline.Output{{Path: staged, Size: 4, Import: why}}}); err != nil {
			t.Fatal(err)
		}
	}
	record("one", "not imported: radarr: ManualImport did not finish within 10m0s")

	code, body := do("POST", "/api/jobs/one/retry-import", "")
	if code != 202 || !strings.Contains(body, `"handoff"`) || !strings.Contains(body, `"one"`) || !strings.Contains(body, `"running": true`) {
		t.Fatalf("a long import: %d %s", code, body)
	}
	if _, body := do("GET", "/api/status?lean=1", ""); !strings.Contains(body, `"finishing"`) || !strings.Contains(body, `"handoff"`) {
		t.Fatalf("status: %s", body)
	}
	if code, body := do("POST", "/api/jobs/one/retry-import", ""); code != 400 || !strings.Contains(body, "already importing") {
		t.Fatalf("a second one: %d %s", code, body)
	}
	close(busy)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, body := do("GET", "/api/history", ""); strings.Contains(body, `"import": "imported"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the import was not carried on")
		}
	}

	record("two", "not imported: radarr: ManualImport did not finish within 10m0s")
	if code, _ := do("GET", "/api/imports/check", ""); code != 404 {
		t.Fatalf("no check yet: %d", code)
	}
	// A slow one answers at once and is asked for again; two are one.
	done := hold()
	for _, method := range []string{"POST", "POST", "GET"} {
		if code, body := do(method, "/api/imports/check", ""); code != 202 || !strings.Contains(body, `"running": true`) {
			t.Fatalf("a slow check: %d %s", code, body)
		}
	}
	answerWait = was // from here on the answers count, however slow the disk is
	close(done)
	if code, body := do("GET", "/api/imports/check", ""); code != 200 || !strings.Contains(body, `"imported": 1`) || !strings.Contains(body, `"missing": 0`) {
		t.Fatalf("check: %d %s", code, body)
	}
	if _, body := do("GET", "/api/status?lean=1", ""); !strings.Contains(strings.Join(strings.Fields(body), ""), `"staged":{"files":1,"bytes":4}`) {
		t.Fatalf("status: %s", body)
	}
	if code, body := do("DELETE", "/api/imports/staged", ""); code != 200 || !strings.Contains(body, `"files": 1`) || !strings.Contains(body, `"kept": 0`) {
		t.Fatalf("delete: %d %s", code, body)
	}
	if _, err := os.Stat(staged); !os.IsNotExist(err) {
		t.Fatal("still there")
	}
}

// A disc whose files the library has as good: a person keeps the library's,
// or asks for something that is no longer there to choose.
func TestLibraryEndpoints(t *testing.T) {
	lib := t.TempDir()
	if err := os.WriteFile(filepath.Join(lib, "film.mp4"), []byte("ninebytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	radarr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		file := map[string]any{"id": 3, "path": filepath.Join(lib, "film.mp4"), "size": 9}
		var v any
		switch r.URL.Path {
		case "/api/v3/movie":
			v = []any{map[string]any{"id": 7, "title": "Film", "tmdbId": 5, "path": lib}}
		case "/api/v3/moviefile":
			v = []any{file}
		case "/api/v3/filesystem":
			v = map[string]any{"files": []any{file}}
		case "/api/v3/command":
			v = []any{}
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
		_ = json.NewEncoder(w).Encode(v)
	}))
	t.Cleanup(radarr.Close)
	var out string
	st, do := testServer(t, func(cfg *config.Config) {
		out = cfg.Output.Path
		cfg.Arr.Radarr = config.ArrApp{Enabled: true, URL: radarr.URL, APIKey: "k", ImportMode: "move"}
	})
	staged := filepath.Join(out, "_incoming", "Film", "film.mkv")
	_ = os.MkdirAll(filepath.Dir(staged), 0o755)
	if err := os.WriteFile(staged, []byte("film"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.AppendHistory(pipeline.Job{ID: "one", Stage: pipeline.StageDone, FinishedAt: time.Now(),
		Identity: &metadata.Identity{Kind: metadata.KindMovie, Title: "Film", TMDBID: 5},
		Outputs: []pipeline.Output{{Path: staged, Size: 4, Import: "not imported: already in library as Remux-1080p, 0.0 GB", Quality: "Remux-1080p",
			Library: []pipeline.AppFile{{ID: 3, Path: filepath.Join(lib, "film.mp4"), Size: 9, Quality: "Remux-1080p"}}}}}); err != nil {
		t.Fatal(err)
	}
	shown := `{"library": [{"id": 3, "size": 9}]}`
	for _, body := range []string{"", "{}", `{"library": [{"id": 3, "size": 8}]}`} {
		for _, path := range []string{"/api/jobs/one/keep-library", "/api/jobs/one/replace-library"} {
			if code, got := do("POST", path, body); code != 400 {
				t.Fatalf("%s %s: %d %s", path, body, code, got)
			}
		}
	}
	if code, body := do("POST", "/api/jobs/one/keep-library", shown); code != 200 || !strings.Contains(body, `"import": "library file kept"`) {
		t.Fatalf("keep: %d %s", code, body)
	}
	if _, err := os.Stat(staged); !os.IsNotExist(err) {
		t.Fatal("still there")
	}
	for _, path := range []string{"/api/jobs/one/keep-library", "/api/jobs/one/replace-library", "/api/jobs/none/keep-library"} {
		if code, body := do("POST", path, shown); code != 400 {
			t.Fatalf("%s: %d %s", path, code, body)
		}
	}
}
