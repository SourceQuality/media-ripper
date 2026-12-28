package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/pipeline"
	"github.com/sourcequality/media-ripper/internal/store"
	"github.com/sourcequality/media-ripper/internal/updates"
)

func TestUpdateEndpoints(t *testing.T) {
	tag := "v1.0.0"
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"tag_name":"`+tag+`","html_url":"https://github.com/o/r/releases/tag/`+tag+`"}`)
	}))
	defer github.Close()
	cfg := config.Default()
	cfg.Output.Path, cfg.Workspace, cfg.Auth.Enabled = t.TempDir(), t.TempDir(), false
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := pipeline.New(pipeline.Deps{Config: &cfg, Store: st})
	busy := ""
	w := &updates.Watcher{Current: "v1.0.0", APIBase: github.URL, Dir: updates.Dir{Path: t.TempDir()}, Restart: func() {},
		Busy: m.Busy, Settings: func() updates.Settings { return updates.Settings{Check: true, Repo: "o/r"} }}
	app := (&Server{Manager: m, Store: st, Version: "v1.0.0", Updates: w}).Handler()
	do := func(method, path string) (int, string) {
		t.Helper()
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		return rec.Code, rec.Body.String()
	}

	if code, body := do("POST", "/api/update/check"); code != 200 || strings.TrimSpace(body) != "null" {
		t.Fatalf("up to date: %d %s", code, body)
	}
	if code, body := do("POST", "/api/update/install"); code != 400 || !strings.Contains(body, "no newer version") {
		t.Fatalf("nothing to install: %d %s", code, body)
	}
	tag = "v1.1.0"
	if code, body := do("POST", "/api/update/check"); code != 200 || !strings.Contains(body, `"tag": "v1.1.0"`) || !strings.Contains(body, `"state": "available"`) {
		t.Fatalf("newer: %d %s", code, body)
	}
	if code, body := do("GET", "/api/status?lean=1"); code != 200 || !strings.Contains(body, `"tag": "v1.1.0"`) || !strings.Contains(body, `"can_install": false`) {
		t.Fatalf("status: %d %s", code, body)
	}
	// This release has no program for any machine.
	if code, body := do("POST", "/api/update/install"); code != 400 || !strings.Contains(body, "release has no") {
		t.Fatalf("install: %d %s", code, body)
	}

	// A request that changes something holds an update back, one about the
	// update does not.
	s := &Server{Manager: m}
	counted := s.count(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { busy = m.Busy() }))
	for req, want := range map[string]string{
		"POST /api/jobs/x/cancel":  "task running",
		"PUT /api/config":          "task running",
		"GET /api/jobs/x/logs.zip": "task running",
		"GET /api/status":          "",
		"POST /api/update/install": "",
		"POST /api/auth/login":     "",
	} {
		method, path, _ := strings.Cut(req, " ")
		counted.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(method, path, nil))
		if busy != want {
			t.Errorf("%s: busy with %q, want %q", req, busy, want)
		}
	}
}
