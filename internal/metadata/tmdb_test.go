package metadata

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTMDBSeason(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path+"?"+r.URL.Query().Get("external_source"))
		switch r.URL.Path {
		case "/find/79168":
			_, _ = w.Write([]byte(`{"movie_results":[],"tv_results":[{"id":1668,"name":"Friends"}]}`))
		case "/find/1":
			_, _ = w.Write([]byte(`{"tv_results":[]}`))
		case "/tv/1668/season/2":
			_, _ = w.Write([]byte(`{"episodes":[{"episode_number":1,"name":"The One","runtime":22,"still_path":"/abc.jpg"},{"episode_number":2,"name":"Two","still_path":null}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := NewTMDB("secret-key", "en-US", time.Second)
	c.BaseURL = srv.URL
	for _, ids := range [][2]int{{1668, 0}, {0, 79168}} {
		eps, err := c.Season(context.Background(), ids[0], ids[1], 2)
		if err != nil || len(eps) != 2 {
			t.Fatalf("%v: %+v %v", ids, eps, err)
		}
		if eps[0].Picture != "https://image.tmdb.org/t/p/w300/abc.jpg" || eps[0].Runtime != 22*time.Minute || eps[1].Picture != "" {
			t.Errorf("%v: %+v", ids, eps)
		}
	}
	if want := "/tv/1668/season/2? /find/79168?tvdb_id /tv/1668/season/2?"; strings.Join(asked, " ") != want {
		t.Errorf("asked %v", asked)
	}
	for _, ids := range [][2]int{{0, 0}, {0, 1}} {
		if eps, err := c.Season(context.Background(), ids[0], ids[1], 2); err != nil || eps != nil {
			t.Errorf("%v: %+v %v", ids, eps, err)
		}
	}
	// The key is part of the address, and errors are shown to people.
	srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := c.Season(ctx, 1668, 0, 2); err == nil || strings.Contains(err.Error(), "secret-key") {
		t.Errorf("unreachable: %v", err)
	}
}
