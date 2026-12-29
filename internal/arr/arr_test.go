package arr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/config"
)

func fakeRadarr(t *testing.T) (*httptest.Server, *[]string) {
	var calls []string
	added, imported := false, false
	polls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "k" {
			w.WriteHeader(401)
			return
		}
		calls = append(calls, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v3/movie/lookup":
			_, _ = w.Write([]byte(`[{"title":"The Matrix","year":1999,"tmdbId":603,"runtime":136,"titleSlug":"the-matrix-603","images":[]},{"title":"The Matrix Reloaded","year":2003,"tmdbId":604,"runtime":138}]`))
		case r.URL.Path == "/api/v3/movie" && r.Method == http.MethodGet:
			if added {
				_, _ = w.Write([]byte(`[{"id":7,"title":"The Matrix","tmdbId":603,"path":"/movies/The Matrix (1999)"}]`))
			} else {
				_, _ = w.Write([]byte(`[]`))
			}
		case r.URL.Path == "/api/v3/movie" && r.Method == http.MethodPost:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["qualityProfileId"] != float64(4) || body["rootFolderPath"] != "/movies" || body["monitored"] != false || body["titleSlug"] != "the-matrix-603" {
				t.Errorf("add body: %v", body)
			}
			added = true
			_, _ = w.Write([]byte(`{"id":7,"title":"The Matrix","tmdbId":603,"path":"/movies/The Matrix (1999)"}`))
		case r.URL.Path == "/api/v3/qualityprofile":
			_, _ = w.Write([]byte(`[{"id":1,"name":"Any"},{"id":4,"name":"HD-1080p"}]`))
		case r.URL.Path == "/api/v3/manualimport" && r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`[{"path":"/data/incoming/The Matrix (1999)/The Matrix (1999).mkv","rejections":[]}]`))
		case r.URL.Path == "/api/v3/manualimport":
			if r.URL.Query().Get("folder") != "/data/incoming/The Matrix (1999)" {
				t.Errorf("preview folder = %q", r.URL.Query().Get("folder"))
			}
			_, _ = w.Write([]byte(`[
				{"path":"/data/incoming/The Matrix (1999)/The Matrix (1999).mkv","movie":{"id":7},"quality":{"quality":{"id":3,"name":"WEBDL-1080p"}},"languages":[{"id":1,"name":"English"}],"rejections":[]},
				{"path":"/data/incoming/The Matrix (1999)/sample.mkv","rejections":[{"reason":"Sample","type":"permanent"}]}]`))
		case r.URL.Path == "/api/v3/qualitydefinition":
			_, _ = w.Write([]byte(`[{"quality":{"id":3,"name":"WEBDL-1080p"}},{"quality":{"id":30,"name":"Remux-1080p","source":"bluray","resolution":1080}}]`))
		case r.URL.Path == "/api/v3/command" && r.Method == http.MethodPost:
			var body struct {
				Name       string           `json:"name"`
				ImportMode string           `json:"importMode"`
				Files      []map[string]any `json:"files"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Name != "ManualImport" || body.ImportMode != "copy" || len(body.Files) != 1 {
				t.Errorf("command body: %+v", body)
			} else {
				f := body.Files[0]
				q, _ := f["quality"].(map[string]any)
				qq, _ := q["quality"].(map[string]any)
				if f["movieId"] != float64(7) || qq["name"] != "Remux-1080p" {
					t.Errorf("import file: %v", f)
				}
			}
			imported = true
			_, _ = w.Write([]byte(`{"id":55,"status":"queued"}`))
		case r.URL.Path == "/api/v3/moviefile" && !imported:
			_, _ = w.Write([]byte(`[]`))
		case r.URL.Path == "/api/v3/moviefile":
			if r.URL.Query().Get("movieId") != "7" {
				t.Errorf("moviefile query = %v", r.URL.Query())
			}
			_, _ = w.Write([]byte(`[{"id":1,"movieId":7,"size":1234}]`))
		case r.URL.Path == "/api/v3/command/55":
			polls++
			st := "started"
			if polls >= 2 {
				st = "completed"
			}
			_, _ = w.Write([]byte(`{"id":55,"status":"` + st + `"}`))
		default:
			w.WriteHeader(404)
		}
	}))
	return srv, &calls
}

func TestRadarrFlow(t *testing.T) {
	srv, calls := fakeRadarr(t)
	defer srv.Close()
	c := New(Radarr, config.ArrApp{Enabled: true, URL: srv.URL + "/", APIKey: "k", RootFolder: "/movies", QualityProfile: "HD-1080p", ImportMode: "move",
		PathMap: map[string]string{"/mnt/media/_incoming": "/data/incoming", "/mnt": "/wrong"}}, 5*time.Second, nil)
	c.Poll = 10 * time.Millisecond
	ctx := context.Background()
	items, err := c.Lookup(ctx, "The Matrix")
	if err != nil || len(items) != 2 || items[0].TMDBID != 603 || items[0].Runtime != 136*time.Minute {
		t.Fatalf("lookup: %v %+v", err, items)
	}
	if _, ok, err := c.InLibrary(ctx, items[0]); err != nil || ok {
		t.Fatalf("should not be in library: %v %v", ok, err)
	}
	added, err := c.Add(ctx, items[0])
	if err != nil || added.ID != 7 {
		t.Fatalf("add: %v %+v", err, added)
	}
	if lib, ok, _ := c.InLibrary(ctx, items[0]); !ok || lib.Path == "" {
		t.Fatal("should be in library after add")
	}
	if p := c.RemotePath("/mnt/media/_incoming/The Matrix (1999)"); p != "/data/incoming/The Matrix (1999)" {
		t.Fatalf("remote path: %s", p)
	}
	if p := c.RemotePath("/elsewhere/x"); p != "/elsewhere/x" {
		t.Fatalf("unmapped path: %s", p)
	}
	res, err := c.Import(ctx, "/mnt/media/_incoming/The Matrix (1999)", ImportOptions{Wait: time.Minute, Quality: "Remux-1080p"})
	if err != nil || res.Imported != 1 || res.ItemID != 7 || len(res.Rejected) != 1 || res.Rejected["sample.mkv"][0] != "Sample" {
		t.Fatalf("import: %v %+v", err, res)
	}
	if held, err := c.Holds(ctx, res.ItemID); err != nil || !held[1234] || len(held) != 1 {
		t.Fatalf("holds: %v %v", held, err)
	}
	joined := strings.Join(*calls, "\n")
	if !strings.Contains(joined, "GET /api/v3/command/55") {
		t.Fatalf("did not poll command: %s", joined)
	}
}

func TestBadKey(t *testing.T) {
	srv, _ := fakeRadarr(t)
	defer srv.Close()
	c := New(Radarr, config.ArrApp{Enabled: true, URL: srv.URL, APIKey: "wrong", ImportMode: "move"}, time.Second, nil)
	if _, err := c.Lookup(context.Background(), "x"); err == nil || !strings.Contains(err.Error(), "invalid api key") {
		t.Fatalf("got %v", err)
	}
	if New(Radarr, config.ArrApp{Enabled: false}, time.Second, nil) != nil {
		t.Fatal("disabled app should be nil")
	}
}

func TestSonarrEpisodes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/series/lookup":
			_, _ = w.Write([]byte(`[{"title":"Friends","year":1994,"tvdbId":79168,"runtime":22,"seasons":[{"seasonNumber":0},{"seasonNumber":1,"statistics":{"totalEpisodeCount":24}}]}]`))
		case "/api/v3/episode":
			if r.URL.Query().Get("seriesId") != "3" {
				w.WriteHeader(400)
				return
			}
			_, _ = w.Write([]byte(`[{"seasonNumber":1,"episodeNumber":2,"title":"Two","runtime":22},{"seasonNumber":1,"episodeNumber":1,"title":"Pilot","runtime":23}]`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c := New(Sonarr, config.ArrApp{Enabled: true, URL: srv.URL, APIKey: "k", ImportMode: "copy"}, time.Second, nil)
	items, err := c.Lookup(context.Background(), "Friends")
	if err != nil || len(items) != 1 || items[0].TVDBID != 79168 || len(items[0].Seasons) != 2 || items[0].Seasons[1].EpisodeCount != 24 {
		t.Fatalf("lookup: %v %+v", err, items)
	}
	eps, err := c.Episodes(context.Background(), 3)
	if err != nil || len(eps) != 2 || eps[0].Number != 1 || eps[0].Title != "Pilot" {
		t.Fatalf("episodes: %v %+v", err, eps)
	}
}

// The command finishing is not enough: Sonarr reports status "completed"
// with result "unsuccessful" when it imported nothing.
func TestImportUnsuccessfulResult(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v3/manualimport":
			_, _ = w.Write([]byte(`[{"path":"/in/Show - S01E01.mkv","series":{"id":2},"episodes":[{"id":11}],"rejections":[]}]`))
		case "/api/v3/command":
			_, _ = w.Write([]byte(`{"id":1,"status":"completed","result":"unsuccessful","message":"Failed to import"}`))
		case "/api/v3/qualitydefinition":
			_, _ = w.Write([]byte(`[]`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c := New(Sonarr, config.ArrApp{Enabled: true, URL: srv.URL, APIKey: "k"}, 5*time.Second, nil)
	if _, err := c.Import(context.Background(), "/in", ImportOptions{}); err == nil || !strings.Contains(err.Error(), "Failed to import") {
		t.Fatalf("err = %v", err)
	}
}

func TestLocalPathUndoesTheMap(t *testing.T) {
	c := &Client{Cfg: config.ArrApp{PathMap: map[string]string{"/mnt/Media": "/mnt/media", "/mnt/Media/Rips/_incoming": "/data/incoming", "/srv": "D:\\Media"}}}
	for remote, want := range map[string]string{
		"/mnt/media/Rips/movies/The Thing (1982)": "/mnt/Media/Rips/movies/The Thing (1982)",
		"/data/incoming/x":                        "/mnt/Media/Rips/_incoming/x",
		"D:\\Media\\TV\\Show":                     "/srv/TV/Show",
		"/elsewhere/y":                            "/elsewhere/y",
	} {
		if got := c.LocalPath(remote); got != want {
			t.Errorf("LocalPath(%q) = %q, want %q", remote, got, want)
		}
	}
}

// Adding a title can take a busy app minutes; reads stay quick to fail.
func TestWritesGetLongerTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := New(Radarr, config.ArrApp{Enabled: true, URL: srv.URL, APIKey: "k"}, 50*time.Millisecond, nil)
	if c.WriteTimeout < 5*time.Minute {
		t.Fatalf("write timeout = %s", c.WriteTimeout)
	}
	c.WriteTimeout = 2 * time.Second
	if err := c.do(context.Background(), http.MethodGet, "/system/status", nil, nil, nil); err == nil {
		t.Fatal("a slow read should time out")
	}
	if err := c.do(context.Background(), http.MethodPost, "/command", nil, map[string]any{}, nil); err != nil {
		t.Fatalf("a slow write should wait: %v", err)
	}
}

// A library larger than an ordinary answer is read whole, and one that is cut
// short is an error, not a smaller library.
func TestWholeLibrary(t *testing.T) {
	const films = 2000
	cut := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v3/movie" {
			t.Errorf("sent %s %s", r.Method, r.URL)
		}
		_, _ = w.Write([]byte("["))
		for i := range films {
			if i > 0 {
				_, _ = w.Write([]byte(","))
			}
			_, _ = w.Write([]byte(`{"tmdbId":1,"title":"A","hasFile":true,"movieFile":{"quality":{"quality":{"name":"Remux-2160p","resolution":2160}}},"overview":"` + strings.Repeat("x", 6000) + `"}`))
		}
		if !cut {
			_, _ = w.Write([]byte("]"))
		}
	}))
	defer srv.Close()
	c := New(Radarr, config.ArrApp{Enabled: true, URL: srv.URL, APIKey: "k"}, time.Minute, nil)
	list, err := c.Movies(context.Background())
	if err != nil || len(list) != films || list[0].File.Quality.Quality.Resolution != 2160 {
		t.Fatalf("%d films, %v", len(list), err)
	}
	cut = true
	if list, err := c.Movies(context.Background()); err == nil {
		t.Fatalf("a list cut short gave %d films and no error", len(list))
	}
	if _, err := c.AllSeries(context.Background()); err == nil {
		t.Error("Radarr has no series")
	}
}

// commandApp is a Radarr that answers GET /command/{id} with what status
// says on each poll: a status, or "http <code>" to fail.
func commandApp(t *testing.T, status func(poll int) string) (*Client, *atomic.Int32) {
	t.Helper()
	var polls, posts atomic.Int32
	var off atomic.Bool // taken off the queue: "queued by id only"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v3/manualimport":
			_, _ = w.Write([]byte(`[{"path":"/in/S/a.mkv","movie":{"id":7},"rejections":[]},{"path":"/in/S/b.mkv","movie":{"id":8},"rejections":[]},{"path":"/in/S/c.mkv","rejections":[{"reason":"Sample"}]}]`))
		case r.URL.Path == "/api/v3/qualitydefinition", r.URL.Path == "/api/v3/moviefile":
			_, _ = w.Write([]byte(`[]`))
		case r.URL.Path == "/api/v3/command" && r.Method == http.MethodPost:
			var body struct{ Files []struct{ Path string } }
			_ = json.NewDecoder(r.Body).Decode(&body)
			if len(body.Files) != 1 || body.Files[0].Path != "/in/S/a.mkv" {
				t.Errorf("files sent: %+v", body.Files)
			}
			posts.Add(1)
			_, _ = w.Write([]byte(`{"id":55,"status":"queued"}`))
		case r.URL.Path == "/api/v3/command":
			if off.Load() {
				_, _ = w.Write([]byte(`[]`))
				return
			}
			_, _ = w.Write([]byte(`[{"id":3,"name":"RenameFiles","status":"queued","body":{"files":[4,5]}},
				{"id":4,"name":"ManualImport","status":"completed","body":{"files":[{"path":"/in/S/done.mkv"}]}},
				{"id":55,"name":"ManualImport","status":"started","body":{"files":[{"path":"/in/S/a.mkv","movieId":7},{"path":"/in/S/b.mkv","movieId":8}]}}]`))
		case r.URL.Path == "/api/v3/command/55":
			st := status(int(polls.Add(1)))
			if code, ok := strings.CutPrefix(st, "http "); ok {
				n, _ := strconv.Atoi(code)
				w.WriteHeader(n)
				return
			}
			if st == "" {
				return // an empty answer
			}
			if st == "queued by id only" {
				off.Store(true)
				st = "queued"
			}
			_, _ = w.Write([]byte(`{"id":55,"status":"` + st + `","message":"why"}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	c := New(Radarr, config.ArrApp{Enabled: true, URL: srv.URL, APIKey: "k"}, time.Second, nil)
	c.Poll, c.Patience = time.Millisecond, 100*time.Millisecond
	return c, &posts
}

func TestImportWaitsWhileTheAppWorks(t *testing.T) {
	ours := ImportOptions{Wait: 150 * time.Millisecond, Files: []string{"/local/S/a.mkv"}}
	for name, tc := range map[string]struct {
		status func(poll int) string
		err    string // "" for an import that succeeds
	}{
		"queued behind another import": {func(n int) string {
			if n == 1 {
				time.Sleep(200 * time.Millisecond) // longer than Wait
				return "queued"
			}
			return []string{"queued", "started", "completed"}[min(n-1, 2)]
		}, ""},
		"app restarts and finishes": {func(n int) string { return []string{"started", "http 502", "http 404", "completed"}[min(n-1, 3)] }, ""},
		"never finishes":            {func(int) string { return "started" }, "radarr: still importing after "},
		"an empty answer":           {func(n int) string { return []string{"started", "", "completed"}[min(n-1, 2)] }, ""},
		"cancelled in the queue": {func(n int) string {
			if n < 30 {
				return "queued"
			}
			return "queued by id only"
		}, "radarr: import was cancelled"},
		"app stays away":         {func(int) string { return "http 503" }, "http 503"},
		"app lost it":            {func(int) string { return "http 404" }, "radarr: restarted during the import"},
		"cut short by a restart": {func(int) string { return "orphaned" }, "radarr: restarted during the import"},
		"failed":                 {func(int) string { return "failed" }, "radarr: import failed: why"},
		"key changed":            {func(int) string { return "http 401" }, "radarr: invalid api key"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, _ := commandApp(t, tc.status)
			res, err := c.Import(context.Background(), "/in/S", ours)
			if tc.err == "" {
				if err != nil || res.Imported != 1 || res.ItemID != 7 || len(res.Rejected) != 0 {
					t.Fatalf("res = %+v, err = %v", res, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("err = %v, want %q", err, tc.err)
			}
			if errors.Is(err, ErrStillRunning) != (name == "never finishes") {
				t.Fatalf("ErrStillRunning: %v", err)
			}
		})
	}
}

func TestImportLeavesOtherFilesAlone(t *testing.T) {
	c, posts := commandApp(t, func(int) string { return "completed" })
	if _, err := c.Import(context.Background(), "/in/S", ImportOptions{Files: []string{"/local/S/gone.mkv"}}); err == nil || !strings.Contains(err.Error(), "found no video files") {
		t.Fatalf("err = %v", err)
	}
	if posts.Load() != 0 {
		t.Fatal("another disc's files were imported")
	}
}

func TestFollowImport(t *testing.T) {
	c, posts := commandApp(t, func(n int) string { return []string{"started", "completed"}[min(n-1, 1)] })
	ctx := context.Background()
	c.Cfg.PathMap = map[string]string{"/local": "/in"}
	if found, err := c.FollowImport(ctx, []string{"/local/S/a.mkv"}, 0, time.Second); !found || err != nil {
		t.Fatalf("running import: %v, %v", found, err)
	}
	if found, err := c.FollowImport(ctx, []string{"/local/S/new.mkv", "/local/S/a.mkv"}, 0, time.Second); !found || err != nil {
		t.Fatalf("one of the files is being imported: %v, %v", found, err)
	}
	if files, err := c.Importing(ctx); err != nil || len(files) != 2 || !files["/in/S/b.mkv"] {
		t.Fatalf("importing %v, %v", files, err)
	}
	for _, f := range [][]string{nil, {"/local/S/done.mkv"}, {"/local/S/new.mkv"}} {
		if found, err := c.FollowImport(ctx, f, 0, time.Second); found || err != nil {
			t.Fatalf("%v: %v, %v", f, found, err)
		}
	}
	for item, want := range map[int]bool{7: true, 8: true, 9: false} { // another file of the same movie
		if found, err := c.FollowImport(ctx, []string{"/local/S/new.mkv"}, item, time.Second); found != want || err != nil {
			t.Fatalf("movie %d: %v, %v", item, found, err)
		}
	}
	if posts.Load() != 0 {
		t.Fatal("following must not start an import")
	}
	c, _ = commandApp(t, func(int) string { return "started" })
	if found, err := c.FollowImport(ctx, []string{"/in/S/a.mkv"}, 0, time.Millisecond); !found || !errors.Is(err, ErrStillRunning) {
		t.Fatalf("slow import: %v, %v", found, err)
	}
	if found, err := c.FollowImport(ctx, []string{"/in/S/a.mkv"}, 0, time.Millisecond); !found || !errors.Is(err, ErrStillRunning) {
		t.Fatalf("slow import again: %v, %v", found, err)
	}
	c, _ = commandApp(t, func(int) string { return "failed" }) // a new import may do better
	if found, err := c.FollowImport(ctx, []string{"/in/S/a.mkv"}, 0, time.Second); !found || err != nil {
		t.Fatalf("failed import: %v, %v", found, err)
	}
}

func TestShort(t *testing.T) {
	for d, want := range map[time.Duration]string{10 * time.Minute: "10m", 24 * time.Hour: "24h", 5*time.Hour + 23*time.Minute + 20*time.Second: "5h23m"} {
		if got := short(d); got != want {
			t.Errorf("short(%s) = %q, want %q", d, got, want)
		}
	}
}

func TestFollowImportAppAway(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	defer srv.Close()
	c := New(Radarr, config.ArrApp{Enabled: true, URL: srv.URL, APIKey: "k"}, time.Second, nil)
	if found, err := c.FollowImport(context.Background(), []string{"/in/a.mkv"}, 0, time.Second); found || err == nil {
		t.Fatalf("whether it is importing is not known: %v, %v", found, err)
	}
}

// Radarr lists what a new movie's folder has already only after it has read
// the folder, in the background. An import before that would replace it.
func TestWaitReadyForNewMovie(t *testing.T) {
	refresh := func(id int, status string) string {
		return fmt.Sprintf(`{"id":%d,"name":"RefreshMovie","status":%q,"body":{"movieIds":[%d]}}`, id, status, id)
	}
	var asked int
	var answers []string // the last one stays
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/command" {
			t.Errorf("unexpected %s", r.URL)
		}
		a := answers[min(asked, len(answers)-1)]
		asked++
		if a == "" {
			w.WriteHeader(404)
			return
		}
		_, _ = io.WriteString(w, "["+a+"]")
	}))
	defer srv.Close()
	c := New(Radarr, config.ArrApp{Enabled: true, URL: srv.URL, APIKey: "k"}, 5*time.Second, nil)
	c.Poll = time.Millisecond
	for name, tc := range map[string]struct {
		answers []string
		asked   int
	}{
		"reads it":       {[]string{refresh(7, "queued"), refresh(7, "started") + "," + refresh(8, "queued"), refresh(7, "completed") + "," + refresh(8, "started")}, 3},
		"has read it":    {[]string{refresh(7, "completed")}, 1},
		"does not say":   {[]string{""}, 1},
		"never finishes": {[]string{refresh(7, "started")}, 0},
	} {
		asked, answers = 0, tc.answers
		if err := c.WaitReady(context.Background(), Item{ID: 7}, 50*time.Millisecond); err != nil || tc.asked > 0 && asked != tc.asked {
			t.Errorf("%s: %v, asked %d times", name, err, asked)
		}
	}
}

// A folder of the app that path_map does not cover may be next to one that it
// does.
func TestNearby(t *testing.T) {
	for _, c := range []struct {
		from, to, remote string
		want             []string
	}{
		{"/mnt/Media/Rips/_incoming", "/mnt/media/Rips/_incoming", "/mnt/media/Rips/movies", []string{"/mnt/Media/Rips/movies"}},
		{"/mnt/nas/_incoming/", "/data/_incoming", "/data/movies", []string{"/mnt/nas/movies"}},
		{"/mnt/nas/_incoming", `D:\Media\_incoming`, `D:\Media\Movies`, []string{"/mnt/nas/Movies"}},
		{"/mnt/nas/_incoming", "/_incoming", "/movies", []string{"/mnt/nas/movies"}},
		{"/mnt/nas/staging", "/downloads", "/movies", nil},
		{"/staging", "/data/staging", "/data/movies", nil},
		{"/mnt/nas/_incoming", "/data/_incoming", "/other/movies", nil},
		{"/", "/", "/movies", nil},
	} {
		client := &Client{Cfg: config.ArrApp{PathMap: map[string]string{c.from: c.to}}}
		if got := client.Nearby(c.remote); !slices.Equal(got, c.want) {
			t.Errorf("%s = %s, %s: %q", c.from, c.to, c.remote, got)
		}
	}
}

func TestLibraryRoot(t *testing.T) {
	for want, raw := range map[string]map[string]any{
		"/movies":   {"path": "/movies/Film (2000)"},
		"/data":     {"path": "/data/F/Film (2000)", "rootFolderPath": "/data/"},
		`D:\Movies`: {"path": `D:\Movies\Film (2000)\`},
		"":          {"path": "film"},
	} {
		if got := parseItem(raw).Root(); got != want {
			t.Errorf("%v: %q, want %q", raw, got, want)
		}
	}
	if got := (Item{}).Root(); got != "" {
		t.Errorf("%q", got)
	}
}
