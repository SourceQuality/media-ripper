package pipeline

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/config"
)

const jpegBytes = "\xFF\xD8\xFF\xE0\x00\x10JFIF and the rest"

// guideEnv has a Sonarr that knows one show, and answers for the sites on
// the internet with web.
func guideEnv(t *testing.T, episodes string, web func(r *http.Request) (int, string)) (*env, *[]string) {
	t.Helper()
	e := setup(t, tvInfo, fakeProvider{matrixID()})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/series":
			if id := r.URL.Query().Get("tvdbId"); id == "79168" || id == "" {
				_, _ = w.Write([]byte(`[{"id":3,"tvdbId":1,"title":"Another"},{"id":7,"tvdbId":79168,"tmdbId":1668,"title":"Friends"}]`))
				return
			}
			_, _ = w.Write([]byte(`[]`))
		case "/api/v3/episode":
			if q := r.URL.Query(); q.Get("seriesId") != "7" || q.Get("includeImages") != "true" {
				t.Errorf("episode query %v", q)
			}
			_, _ = w.Write([]byte(episodes))
		}
	}))
	t.Cleanup(srv.Close)
	asked := &[]string{}
	e.m.deps.HTTPClient = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		*asked = append(*asked, r.URL.Host+r.URL.Path)
		code, body := web(r)
		h := http.Header{}
		if code == http.StatusFound {
			h.Set("Location", body)
		}
		return &http.Response{StatusCode: code, Status: http.StatusText(code), Header: h, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	e.cfg.Arr.Sonarr = config.ArrApp{Enabled: true, URL: srv.URL, APIKey: "k", RootFolder: "/tv"}
	e.m.SetConfig(e.cfg)
	return e, asked
}

const sonarrSeason = `[{"seasonNumber":1,"episodeNumber":1,"title":"Pilot","runtime":22,"images":[{"coverType":"poster","remoteUrl":"https://artworks.thetvdb.com/no.jpg"},{"coverType":"screenshot","remoteUrl":"http://artworks.thetvdb.com/banners/1.jpg"}]},
{"seasonNumber":1,"episodeNumber":2,"title":"Two","images":[{"coverType":"screenshot","remoteUrl":"https://evil.example/2.jpg"}]},
{"seasonNumber":1,"episodeNumber":3,"title":"Three","images":[{"coverType":"screenshot","url":"https://artworks.thetvdb.com/banners/3.jpg"}]},
{"seasonNumber":2,"episodeNumber":1,"title":"Another season"}]`

func TestGuideFromSonarr(t *testing.T) {
	e, asked := guideEnv(t, sonarrSeason, func(r *http.Request) (int, string) { return 200, jpegBytes })
	ctx := context.Background()
	ref := SeasonRef{TVDBID: 79168, Season: 1}
	g, err := e.m.Guide(ctx, ref)
	if err != nil || g.Source != "Sonarr" || len(g.Episodes) != 3 {
		t.Fatalf("%+v %v", g, err)
	}
	if !g.Episodes[0].Picture || g.Episodes[1].Picture || !g.Episodes[2].Picture {
		t.Errorf("%+v", g.Episodes)
	}
	// Most discs are identified by TMDB, whose id Sonarr knows as well.
	if g, err := e.m.Guide(ctx, SeasonRef{TMDBID: 1668, Season: 1}); err != nil || g.Source != "Sonarr" || len(g.Episodes) != 3 {
		t.Errorf("by the TMDB id: %+v %v", g, err)
	}
	img, kind, err := e.m.EpisodePicture(ctx, ref, 1)
	if err != nil || kind != "image/jpeg" || !bytes.Equal(img, []byte(jpegBytes)) {
		t.Errorf("%q %s %v", img, kind, err)
	}
	for _, ep := range []int{2, 9} { // elsewhere, and unknown
		if _, _, err := e.m.EpisodePicture(ctx, ref, ep); err == nil {
			t.Errorf("a picture of episode %d", ep)
		}
	}
	if got := strings.Join(*asked, " "); got != "artworks.thetvdb.com/banners/1.jpg" {
		t.Errorf("asked %s", got)
	}
	if _, err := e.m.Guide(ctx, SeasonRef{TVDBID: 5, Season: 1}); !errors.Is(err, errNoGuide) {
		t.Errorf("a show nobody has: %v", err)
	}
	if _, err := e.m.Guide(ctx, SeasonRef{TVDBID: 79168, Season: 11}); !errors.Is(err, errNoSeason("Sonarr")) {
		t.Errorf("a season Sonarr does not have: %v", err)
	}
	e.cfg.Metadata.Provider, e.cfg.Metadata.TMDBAPIKey = "arr", "key"
	e.m.SetConfig(e.cfg)
	if _, err := e.m.Guide(ctx, SeasonRef{TVDBID: 5, Season: 1}); !errors.Is(err, errNotTMDB) {
		t.Errorf("a key that is not to be used: %v", err)
	}
}

func TestGuideFromTMDB(t *testing.T) {
	// Sonarr has the show, but no pictures of it.
	e, _ := guideEnv(t, `[{"seasonNumber":1,"episodeNumber":1,"title":"Pilot"}]`, func(r *http.Request) (int, string) {
		switch r.URL.Path {
		case "/3/tv/1668/season/1":
			return 200, `{"episodes":[{"episode_number":1,"name":"Pilot","still_path":"/a.jpg"}]}`
		case "/t/p/w300/a.jpg":
			return 200, "<html>not a picture"
		}
		return 404, ""
	})
	ctx, ref := context.Background(), SeasonRef{TVDBID: 79168, TMDBID: 1668, Season: 1}
	if g, err := e.m.Guide(ctx, ref); err != nil || g.Source != "Sonarr" {
		t.Fatalf("without a key: %+v %v", g, err)
	}
	e.cfg.Metadata.Provider, e.cfg.Metadata.TMDBAPIKey = "auto", "key"
	e.m.SetConfig(e.cfg)
	if g, err := e.m.Guide(ctx, ref); err != nil || g.Source != "TMDB" || !g.Episodes[0].Picture {
		t.Fatalf("%+v %v", g, err)
	}
	if _, _, err := e.m.EpisodePicture(ctx, ref, 1); err == nil {
		t.Error("a web page was taken for a picture")
	}
}

// A source that does not answer holds up nobody who saves the settings, is
// asked once for all who wait, and not again straight after.
func TestGuideFromASlowSource(t *testing.T) {
	started, answer := make(chan struct{}, 9), make(chan struct{})
	e, asked := guideEnv(t, `[]`, func(r *http.Request) (int, string) {
		started <- struct{}{}
		<-answer
		return http.StatusUnauthorized, ""
	})
	e.cfg.Metadata.Provider, e.cfg.Metadata.TMDBAPIKey = "auto", "key"
	e.m.SetConfig(e.cfg)
	ref, ctx, failed := SeasonRef{TMDBID: 1668, Season: 1}, context.Background(), make(chan error, 5)
	look := func(ctx context.Context) { _, err := e.m.Guide(ctx, ref); failed <- err }
	go look(ctx)
	<-started
	gone, leave := context.WithCancel(ctx)
	leave()
	if look(gone); !errors.Is(<-failed, context.Canceled) {
		t.Error("a page that left still waits")
	}
	saved := make(chan struct{})
	go func() { e.m.SetConfig(e.cfg); close(saved) }()
	select {
	case <-saved:
	case <-time.After(10 * time.Second):
		t.Fatal("saving the settings waits for the lookup")
	}
	close(answer)
	if <-failed == nil {
		t.Error("no error")
	}
	for range cap(failed) {
		go look(ctx)
	}
	for range cap(failed) {
		if <-failed == nil {
			t.Error("no error")
		}
	}
	if len(*asked) != 2 { // once before the settings were saved, once after
		t.Errorf("asked %d times", len(*asked))
	}
}

func TestEpisodePictureStaysOnItsSites(t *testing.T) {
	e, asked := guideEnv(t, sonarrSeason, func(r *http.Request) (int, string) { return http.StatusFound, "http://192.168.1.1/admin" })
	if _, _, err := e.m.EpisodePicture(context.Background(), SeasonRef{TVDBID: 79168, Season: 1}, 1); err == nil || len(*asked) != 1 {
		t.Errorf("followed: %v %v", *asked, err)
	}
	for in, want := range map[string]string{
		"https://image.tmdb.org/t/p/w300/a.jpg": "https://image.tmdb.org/t/p/w300/a.jpg",
		"http://artworks.thetvdb.com/a.jpg":     "https://artworks.thetvdb.com/a.jpg",
		"https://thetvdb.com.evil.example/a":    "",
		"https://evilthetvdb.com/a":             "",
		"https://image.tmdb.org:8443/a":         "",
		"https://user@image.tmdb.org/a":         "",
		"file:///etc/passwd":                    "",
		"/MediaCover/1/screenshot.jpg":          "",
		"":                                      "",
	} {
		if got := pictureURL(in); got != want {
			t.Errorf("%s → %s", in, got)
		}
	}
}
