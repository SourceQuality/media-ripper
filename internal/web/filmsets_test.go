package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/pipeline"
	"github.com/sourcequality/media-ripper/internal/store"
)

func testServer(t *testing.T, change func(cfg *config.Config)) (*store.Store, func(method, path, body string) (int, string)) {
	t.Helper()
	cfg := config.Default()
	cfg.Output.Path, cfg.Workspace = t.TempDir(), t.TempDir()
	cfg.Auth.Enabled = false // sign-in has its own tests
	if change != nil {
		change(&cfg)
	}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := pipeline.New(pipeline.Deps{Config: &cfg, Store: st})
	srv := httptest.NewServer((&Server{Manager: m, Store: st, Version: "test"}).Handler())
	t.Cleanup(srv.Close)
	return st, func(method, path, body string) (int, string) {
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
}

func TestFilmSetEndpoints(t *testing.T) {
	st, do := testServer(t, nil)
	_, err := st.UpdateFilmSet("tmdb-120", func(f *store.FilmSet) error {
		f.Title, f.Year, f.Total = "Long Film", 2001, 2
		f.Parts[2] = store.FilmPart{JobID: "a", Path: "/x", Duration: time.Hour}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if code, body := do("GET", "/api/status?lean=1", ""); code != 200 || !strings.Contains(body, "Long Film") || !strings.Contains(body, `"reviews": []`) {
		t.Fatalf("status: %d %s", code, body)
	}
	if code, body := do("POST", "/api/film-sets/tmdb-120/discs", `{"total":3}`); code != 200 {
		t.Fatalf("discs: %d %s", code, body)
	}
	if f, _ := st.FilmSet("tmdb-120"); f.Total != 3 || len(f.Missing()) != 2 {
		t.Fatalf("film = %+v", f)
	}
	for path, body := range map[string]string{"/api/film-sets/nope/discs": `{"total":3}`, "/api/film-sets/tmdb-120/discs": `{"total":99}`, "/api/film-sets/nope/finish": ""} {
		if code, out := do("POST", path, body); code != 400 {
			t.Errorf("%s %s: %d %s", path, body, code, out)
		}
	}
	if code, body := do("POST", "/api/film-sets/nope/done", ""); code != 400 || !strings.Contains(body, "set not found") {
		t.Fatalf("done, unknown: %d %s", code, body)
	}
	_, err = st.UpdateFilmSet("tmdb-7", func(f *store.FilmSet) error { f.Title, f.Total = "Done Film", 2; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if code, body := do("POST", "/api/film-sets/tmdb-7/done", ""); code != 200 || strings.TrimSpace(body) != "{}" {
		t.Fatalf("done: %d %s", code, body)
	}
	if code, body := do("DELETE", "/api/film-sets/tmdb-120", ""); code != 200 || !strings.Contains(body, "_parts/tmdb-120") {
		t.Fatalf("forget: %d %s", code, body)
	}
	if code, body := do("GET", "/api/film-sets", ""); code != 200 || strings.TrimSpace(body) != "[]" {
		t.Fatalf("list: %d %s", code, body)
	}
}

func TestSetNextEpisode(t *testing.T) {
	st, do := testServer(t, nil)
	_ = st.SetNextEpisode("tmdb:1668", 1, 5, 2)
	if code, body := do("POST", "/api/series/next", `{"series":"tmdb:1668","season":1,"next":9}`); code != 200 {
		t.Fatalf("next: %d %s", code, body)
	}
	if p := st.Series()[0]; p.NextEpisode != 9 || p.LastDisc != 2 {
		t.Fatalf("progress = %+v", p)
	}
	if code, _ := do("POST", "/api/series/next", `{"series":"tmdb:1668","season":1,"next":0}`); code != 400 {
		t.Fatalf("episode 0 accepted: %d", code)
	}
}

// The test connects with what is typed in the form; the saved key never goes
// to an address other than the saved one.
func TestAppConnectionTest(t *testing.T) {
	var keys []string
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get("X-Api-Key"))
		switch r.URL.Path {
		case "/api/v3/system/status":
			_, _ = w.Write([]byte(`{"appName":"Radarr","version":"5.1"}`))
		case "/api/v3/rootfolder":
			_, _ = w.Write([]byte(`[{"path":"/movies"}]`))
		case "/api/v3/qualityprofile":
			_, _ = w.Write([]byte(`[{"id":1,"name":"Any"}]`))
		}
	}))
	defer app.Close()
	_, do := testServer(t, func(cfg *config.Config) {
		cfg.Arr.Radarr.URL, cfg.Arr.Radarr.APIKey = "http://saved.invalid", "saved-key"
	})
	if code, body := do("POST", "/api/arr/radarr/test", `{"url":"`+app.URL+`"}`); code != http.StatusBadGateway || !strings.Contains(body, "enter the API key") || len(keys) != 0 {
		t.Fatalf("other address without a key: %d %s, keys sent %v", code, body, keys)
	}
	code, body := do("POST", "/api/arr/radarr/test", `{"url":"`+app.URL+`","api_key":"typed"}`)
	if code != 200 || !strings.Contains(body, "/movies") || !strings.Contains(body, "Any") || keys[0] != "typed" {
		t.Fatalf("test: %d %s keys %v", code, body, keys)
	}
	if code, body := do("POST", "/api/arr/sonarr/test", `{"url":"`+app.URL+`","api_key":"typed"}`); code != http.StatusBadGateway || !strings.Contains(body, "is Radarr, not sonarr") {
		t.Fatalf("wrong app: %d %s", code, body)
	}
}

func TestSetupCheck(t *testing.T) {
	_, do := testServer(t, func(cfg *config.Config) { cfg.MakeMKV.Binary = "no-such-makemkvcon" })
	code, body := do("GET", "/api/setup-check", "")
	if code != 200 || !strings.Contains(body, `"MakeMKV"`) || !strings.Contains(body, `"bad"`) || !strings.Contains(body, "no optical drive found") {
		t.Fatalf("setup check: %d %s", code, body)
	}
}

// Every page file the browser asks for is served, with a type it accepts for
// a module, and the addresses from before the redesign still lead somewhere.
func TestPagesServed(t *testing.T) {
	cfg := config.Default()
	cfg.Output.Path, cfg.Auth.Enabled = t.TempDir(), false
	st, _ := store.Open(t.TempDir())
	srv := httptest.NewServer((&Server{Manager: pipeline.New(pipeline.Deps{Config: &cfg, Store: st}), Store: st}).Handler())
	defer srv.Close()
	files := map[string]string{"/": "text/html", "/style.css": "text/css", "/theme.js": "javascript", "/history.html": "text/html", "/settings.html": "text/html",
		"/app/main.js": "javascript", "/app/lib.js": "javascript", "/app/now.js": "javascript", "/app/disc.js": "javascript", "/app/discs.js": "javascript",
		"/app/sets.js": "javascript", "/app/checklist.js": "javascript", "/app/settings.js": "javascript", "/app/identity.js": "javascript",
		"/app/display.js": "javascript", "/app/lcd.js": "javascript", "/app/pictures.js": "javascript", "/app/art.js": "javascript", "/fonts/science-gothic-latin.woff2": "font/woff2"}
	// Each theme is a stylesheet, and but for LCD a module.
	for _, name := range []string{"hifi", "vcr", "lcd", "video-store", "dvd", "xmb", "media-center", "streaming"} {
		files["/themes/"+name+".css"] = "text/css"
		if name != "lcd" {
			files["/app/themes/"+name+".js"] = "javascript"
		}
	}
	files["/app/themes/parts.js"], files["/app/folds.js"] = "javascript", "javascript"
	for path, typ := range files {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), typ) {
			t.Errorf("%s: %d %s", path, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}
}
