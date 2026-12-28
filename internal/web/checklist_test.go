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
)

type googleSays func(*http.Request) string

func (g googleSays) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{}, Body: io.NopCloser(strings.NewReader(g(r))), Request: r}, nil
}

func TestChecklistEndpoints(t *testing.T) {
	cfg := config.Default()
	cfg.Output.Path, cfg.Workspace, cfg.Auth.Enabled = t.TempDir(), t.TempDir(), false
	cfg.Path = t.TempDir() + "/config.yaml"
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	google := googleSays(func(r *http.Request) string {
		if r.Method != http.MethodGet {
			t.Errorf("sent %s to Google", r.Method)
		}
		return "TRUE,One Film,1999\nFALSE,Another Film,2001\n"
	})
	m := pipeline.New(pipeline.Deps{Config: &cfg, Store: st, HTTPClient: &http.Client{Transport: google}})
	srv := httptest.NewServer((&Server{Manager: m, Store: st, Version: "test"}).Handler())
	defer srv.Close()
	do := func(method, path, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	const link = "https://docs.google.com/spreadsheets/d/e/2PACX-private/pub?gid=0&single=true&output=csv"

	if code, body := do("GET", "/api/checklist", ""); code != 200 || !strings.Contains(body, `"set": false`) || !strings.Contains(body, `"rows": []`) {
		t.Fatalf("before a link is set: %d %s", code, body)
	}
	if code, body := do("POST", "/api/checklist/test", `{}`); code != http.StatusBadGateway || !strings.Contains(body, "enter a link") {
		t.Fatalf("test without a link: %d %s", code, body)
	}
	if code, body := do("POST", "/api/checklist/test", `{"url":"https://example.com/sheet"}`); code != http.StatusBadGateway || !strings.Contains(body, "not a Google Sheets link") {
		t.Fatalf("test of another site: %d %s", code, body)
	}
	if code, body := do("POST", "/api/checklist/test", `{"url":"`+link+`","tab":"Ripping Checklist"}`); code != 200 || !strings.Contains(body, `"rows": 2`) || !strings.Contains(body, `"ripped": 1`) {
		t.Fatalf("test: %d %s", code, body)
	}

	// The link reads the list for whoever has it, so it never comes back out.
	next := cfg
	next.Sheet.URL = link
	m.SetConfig(&next)
	if code, body := do("GET", "/api/config", ""); code != 200 || strings.Contains(body, "2PACX-private") || !strings.Contains(body, `"sheet.url": true`) {
		t.Fatalf("config: %d %s", code, body)
	}
	if code, body := do("GET", "/api/checklist", ""); code != 200 || !strings.Contains(body, "Another Film") || strings.Contains(body, "2PACX-private") {
		t.Fatalf("list: %d %s", code, body)
	}
	if code, body := do("POST", "/api/checklist/pick", `{"key":"one film|1999","pick":{"kind":"movie","id":5,"title":"One Film","year":2000}}`); code != 200 {
		t.Fatalf("pick: %d %s", code, body)
	}
	if code, body := do("GET", "/api/checklist", ""); code != 200 || !strings.Contains(body, `"picked": true`) {
		t.Fatalf("picked: %d %s", code, body)
	}
	if code, body := do("POST", "/api/checklist/pick", `{"key":"","pick":null}`); code != 400 {
		t.Fatalf("pick for no row: %d %s", code, body)
	}
	if code, body := do("GET", "/api/checklist/titles?kind=movie&q=one", ""); code != 400 || !strings.Contains(body, "Radarr is not configured") {
		t.Fatalf("titles: %d %s", code, body)
	}
}
