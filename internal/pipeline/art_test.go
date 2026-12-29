package pipeline

import (
	"bytes"
	"context"
	"io"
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
)

// artEnv has a Radarr with Heat in its library, whose lookup also knows
// Alien, and answers for the sites on the internet with web.
func artEnv(t *testing.T, web func(r *http.Request) (int, string)) (*env, func() string) {
	t.Helper()
	e := setup(t, tvInfo, fakeProvider{matrixID()})
	pics := func(name string) string {
		return `"images":[{"coverType":"poster","url":"/MediaCover/1/poster.jpg","remoteUrl":"https://image.tmdb.org/t/p/original/` + name + `.jpg"},{"coverType":"fanart","remoteUrl":"https://image.tmdb.org/t/p/original/` + name + `-wide.jpg"}]`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := `[]`
		switch q := r.URL.Query(); {
		case r.URL.Path == "/api/v3/movie" && q.Get("tmdbId") == "949":
			body = `[{"id":1,"tmdbId":949,"title":"Heat",` + pics("heat") + `}]`
		case r.URL.Path == "/api/v3/movie/lookup" && q.Get("term") == "tmdb:348":
			body = `[{"tmdbId":999,"title":"Another",` + pics("wrong") + `},{"tmdbId":348,"title":"Alien",` + pics("alien") + `}]`
		case r.URL.Path == "/api/v3/series":
			body = `[{"id":7,"tvdbId":79168,"tmdbId":1668,"title":"Friends","images":[{"coverType":"poster","remoteUrl":"https://artworks.thetvdb.com/banners/p.jpg"},{"coverType":"fanart","remoteUrl":"https://evil.example/w.jpg"}]}]`
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	var mu sync.Mutex
	var asked []string
	e.m.deps.HTTPClient = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		asked = append(asked, r.URL.Host+r.URL.Path)
		mu.Unlock()
		code, body := web(r)
		return &http.Response{StatusCode: code, Status: http.StatusText(code), Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	e.cfg.Metadata.TMDBAPIKey = ""
	e.cfg.Arr.Radarr = config.ArrApp{Enabled: true, URL: srv.URL, APIKey: "k", RootFolder: "/movies"}
	e.cfg.Arr.Sonarr = config.ArrApp{Enabled: true, URL: srv.URL, APIKey: "k", RootFolder: "/tv"}
	e.m.SetConfig(e.cfg)
	return e, func() string {
		mu.Lock()
		defer mu.Unlock()
		s := strings.Join(asked, " ")
		asked = nil
		return s
	}
}

func TestArtFromRadarrAndSonarr(t *testing.T) {
	e, asked := artEnv(t, func(r *http.Request) (int, string) { return 200, jpegBytes })
	ctx := context.Background()
	for _, tc := range []struct {
		ref  ArtRef
		wide bool
		from string // "" when there is none
	}{
		{ArtRef{metadata.KindMovie, 949, 0}, false, "image.tmdb.org/t/p/w500/heat.jpg"},
		{ArtRef{metadata.KindMovie, 949, 0}, true, "image.tmdb.org/t/p/w1280/heat-wide.jpg"},
		{ArtRef{metadata.KindMovie, 348, 0}, false, "image.tmdb.org/t/p/w500/alien.jpg"}, // not in the library
		{ArtRef{metadata.KindMovie, 5, 0}, false, ""},
		{ArtRef{metadata.KindMovie, 0, 7}, false, ""},
		{ArtRef{metadata.KindTV, 0, 79168}, false, "artworks.thetvdb.com/banners/p.jpg"},
		{ArtRef{metadata.KindTV, 1668, 0}, false, "artworks.thetvdb.com/banners/p.jpg"},
		{ArtRef{metadata.KindTV, 0, 79168}, true, ""}, // on another site
		{ArtRef{"../../x", 949, 0}, false, ""},
	} {
		img, kind, err := e.m.Art(ctx, tc.ref, tc.wide)
		if got := asked(); got != tc.from {
			t.Errorf("%+v: asked %q, want %q", tc, got, tc.from)
		}
		if tc.from == "" {
			if err == nil {
				t.Errorf("%+v: a picture", tc)
			}
			continue
		}
		if err != nil || kind != "image/jpeg" || !bytes.Equal(img, []byte(jpegBytes)) {
			t.Errorf("%+v: %q %s %v", tc, img, kind, err)
		}
		// From then on it is in the state folder.
		if _, _, err := e.m.Art(ctx, tc.ref, tc.wide); err != nil || asked() != "" {
			t.Errorf("%+v: downloaded twice, %v", tc, err)
		}
	}
}

func TestArtFromTMDB(t *testing.T) {
	down := false
	e, asked := artEnv(t, func(r *http.Request) (int, string) {
		switch {
		case down:
			return 404, ""
		case r.URL.Path == "/3/movie/949":
			return 200, `{"id":949,"poster_path":"/p.jpg","backdrop_path":"/b.jpg"}`
		case r.URL.Path == "/3/movie/5":
			return 200, `{"id":5,"poster_path":"/page.jpg","backdrop_path":null}`
		case r.URL.Path == "/3/find/300":
			return 200, `{"tv_results":[{"id":30}]}`
		case r.URL.Path == "/3/tv/30":
			return 200, `{"id":30,"poster_path":"/tv.jpg"}`
		case r.URL.Path == "/t/p/w500/page.jpg":
			return 200, "<html>not a picture"
		}
		return 200, jpegBytes
	})
	e.cfg.Metadata.Provider, e.cfg.Metadata.TMDBAPIKey = "auto", "key"
	e.m.SetConfig(e.cfg)
	ctx, heat := context.Background(), ArtRef{Kind: metadata.KindMovie, TMDBID: 949}

	// A page asks for everything at once.
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := e.m.Art(ctx, heat, i%2 == 0); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	got := strings.Fields(asked())
	if len(got) != 3 || got[0] != "api.themoviedb.org/3/movie/949" {
		t.Errorf("asked %v", got)
	}
	// A request that looked for the file just before it was saved.
	path := filepath.Join(e.cfg.StateDir(), "art", heat.name(false))
	f := e.m.artFile(heat, false, path)
	if <-f.done; f.err != nil || !bytes.Equal(f.img, []byte(jpegBytes)) || asked() != "" {
		t.Errorf("downloaded twice: %v", f.err)
	}
	if _, _, err := e.m.Art(ctx, ArtRef{Kind: metadata.KindTV, TVDBID: 300}, false); err != nil {
		t.Errorf("a show by its TVDB id: %v", err)
	}
	asked()
	five := ArtRef{Kind: metadata.KindMovie, TMDBID: 5}
	for range 3 {
		if _, _, err := e.m.Art(ctx, five, false); err == nil {
			t.Error("a web page was taken for a picture")
		}
	}
	if got := asked(); got != "api.themoviedb.org/3/movie/5 image.tmdb.org/t/p/w500/page.jpg" {
		t.Errorf("asked %s", got)
	}

	// An old copy is replaced, but not lost when the site is away.
	file := filepath.Join(e.cfg.StateDir(), "art", "movie-tmdb-949-poster")
	old := time.Now().Add(-artAge - time.Hour)
	if err := os.Chtimes(file, old, old); err != nil {
		t.Fatal(err)
	}
	down = true
	e.m.SetConfig(e.cfg)
	if _, _, err := e.m.Art(ctx, heat, false); err != nil {
		t.Errorf("the old copy: %v", err)
	}
	down = false
	e.m.SetConfig(e.cfg)
	if _, _, err := e.m.Art(ctx, heat, false); err != nil {
		t.Error(err)
	}
	if st, err := os.Stat(file); err != nil || time.Since(st.ModTime()) > time.Hour {
		t.Errorf("not replaced: %v %v", st, err)
	}
}

func TestPruneArt(t *testing.T) {
	dir := t.TempDir()
	for i, n := range []string{"c", "a", "b", "e", "d"} {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(time.Duration(i-9) * time.Hour)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	if err := pruneArt(dir, 5); err != nil {
		t.Fatal(err)
	}
	if list, _ := os.ReadDir(dir); len(list) != 5 {
		t.Errorf("%d files", len(list))
	}
	if err := pruneArt(dir, 4); err != nil {
		t.Fatal(err)
	}
	var left []string
	list, _ := os.ReadDir(dir)
	for _, e := range list {
		left = append(left, e.Name())
	}
	if strings.Join(left, "") != "bde" {
		t.Errorf("left %v", left)
	}
}
