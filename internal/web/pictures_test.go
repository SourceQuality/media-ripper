package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/pipeline"
	"github.com/sourcequality/media-ripper/internal/store"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The stills, previews and official pictures of a disc held for a person.
func TestPictureEndpoints(t *testing.T) {
	dir := t.TempDir()
	ff := filepath.Join(dir, "ffmpeg")
	script := `#!/bin/sh
case "$*" in *mjpeg*) for last; do :; done; printf JPEGDATA > "$last" ;; *) printf MP4DATA ;; esac`
	if err := os.WriteFile(ff, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	film := filepath.Join(dir, "S01E01.mkv")
	if err := os.WriteFile(film, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Output.Path, cfg.Workspace = filepath.Join(dir, "out"), filepath.Join(dir, "work")
	cfg.Auth.Enabled = false
	cfg.Metadata.TMDBAPIKey = "sk-hidden-123"
	st, err := store.Open(cfg.StateDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveReview("held", pipeline.Job{ID: "held", Outputs: []pipeline.Output{{Path: film, TitleID: 4, Duration: 22 * time.Minute}}}); err != nil {
		t.Fatal(err)
	}
	web := roundTrip(func(r *http.Request) (*http.Response, error) {
		code, body := 404, ""
		switch r.URL.Path {
		case "/3/tv/1668/season/1":
			code, body = 200, `{"episodes":[{"episode_number":1,"name":"Pilot","runtime":22,"still_path":"/a.jpg"},{"episode_number":2,"name":"Two"}]}`
		case "/t/p/w300/a.jpg":
			code, body = 200, "\xFF\xD8\xFF\xE0 a picture"
		case "/3/movie/949":
			code, body = 200, `{"id":949,"poster_path":"/p.jpg"}`
		case "/t/p/w500/p.jpg":
			code, body = 200, "\xFF\xD8\xFF\xE0 a poster"
		}
		return &http.Response{StatusCode: code, Status: http.StatusText(code), Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	m := pipeline.New(pipeline.Deps{Config: &cfg, Store: st, FFmpeg: ff, HTTPClient: &http.Client{Transport: web}})
	srv := httptest.NewServer((&Server{Manager: m, Store: st, Version: "test"}).Handler())
	defer srv.Close()

	for _, tc := range []struct {
		path, kind, want string
		code             int
	}{
		{"/api/status", "application/json", `"pictures": true`, 200},
		{"/api/jobs/held/titles/4/thumb", "image/jpeg", "JPEGDATA", 200},
		{"/api/jobs/held/titles/4/preview?start=60", "video/mp4", "MP4DATA", 200},
		{"/api/jobs/held/titles/5/thumb", "application/json", "not ripped yet", 404},
		{"/api/jobs/held/titles/5/preview", "application/json", "not ripped yet", 400},
		{"/api/jobs/held/titles/x/thumb", "application/json", "invalid title", 400},
		{"/api/jobs/held/live", "application/json", "disc not found", 404},
		{"/api/episodes?tmdb_id=1668&season=1", "application/json", `"picture": true`, 200},
		{"/api/episodes?tmdb_id=1668&season=9", "application/json", "season not found", 404},
		{"/api/episodes?season=1", "application/json", "season not found", 404},
		{"/api/episodes?tvdb_id=7&season=1", "application/json", "season not found", 404},
		{"/api/episodes/picture?tmdb_id=1668&season=1&episode=1", "image/jpeg", "a picture", 200},
		{"/api/episodes/picture?tmdb_id=1668&season=1&episode=2", "application/json", "no TMDB picture", 404},
		{"/api/art?kind=movie&tmdb_id=949&picture=poster", "image/jpeg", "a poster", 200},
		{"/api/art?kind=movie&tmdb_id=949&picture=backdrop", "application/json", "no picture found", 404},
		{"/api/art?kind=movie", "application/json", "no picture found", 404},
	} {
		resp, err := http.Get(srv.URL + tc.path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != tc.code || resp.Header.Get("Content-Type") != tc.kind || !strings.Contains(string(body), tc.want) {
			t.Errorf("%s: %d %s %s", tc.path, resp.StatusCode, resp.Header.Get("Content-Type"), body)
		}
		if strings.Contains(string(body), "sk-hidden") {
			t.Errorf("%s shows the key", tc.path)
		}
	}
}

// A browser that is paused stops reading; its preview can still be ended.
func TestPausedPreviewCanBeEnded(t *testing.T) {
	ended := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pw := &previewWriter{w: w}
		timer := time.AfterFunc(300*time.Millisecond, func() { _ = pw.SetWriteDeadline(time.Now()) })
		defer timer.Stop()
		for b := make([]byte, 1<<20); ; {
			if _, err := pw.Write(b); err != nil {
				ended <- err
				return
			}
		}
	}))
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		srv.CloseClientConnections()
		t.Fatal("still waits for the browser")
	}
}
