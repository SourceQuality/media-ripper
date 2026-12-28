package arr

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/config"
)

// judgingApp judges files as Radarr and Sonarr do: its preview guesses the
// quality from the file name, and posted files are judged by the quality they
// come with. Only a file of a lesser quality than the library's is refused.
type judgingApp struct {
	t      *testing.T
	kind   Kind
	other  bool           // the preview takes the files for another title's
	double bool           // episodes 1 and 2 are in one file
	have   map[int]string // library files by id: 1 for a movie, or of episode 1, 2, …
	also   string         // another reason against every file
	noPost int            // status of an app that cannot judge again
	asked  int
	sent   []string // files imported, with their quality
}

var weights = map[string]int{"HDTV-1080p": 5, "WEBDL-1080p": 6, "Bluray-1080p": 8, "Remux-1080p": 9, "Bluray-1080p Remux": 9, "WEBDL-2160p": 12, "Bluray-2160p": 14, "Remux-2160p": 15}

func (a *judgingApp) judge(id int, quality string) []map[string]any {
	out := []map[string]any{}
	if a.also != "" {
		out = append(out, map[string]any{"reason": a.also})
	}
	if have := a.have[id]; have != "" && weights[quality] < weights[have] {
		out = append(out, map[string]any{"reason": "Not an upgrade for existing movie file. Existing quality: " + have + ". New Quality " + quality + "."})
	}
	return out
}

func (a *judgingApp) episode(n int) map[string]any {
	ep := map[string]any{"id": 100 + n, "seasonNumber": 1, "episodeNumber": n}
	if a.have[n] != "" {
		ep["episodeFileId"] = n
	}
	return ep
}

func (a *judgingApp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	matched := map[string]any{"id": 7}
	if a.other {
		matched["id"] = 6
	}
	named := func(q string) map[string]any { return map[string]any{"quality": map[string]any{"name": q}} }
	var answer any
	switch p := strings.TrimPrefix(r.URL.Path, "/api/v3"); {
	case p == "/qualitydefinition":
		var defs []map[string]any
		for name, weight := range weights {
			if strings.Contains(name, " ") == (a.kind == Sonarr) || !strings.Contains(name, "emux") {
				defs = append(defs, map[string]any{"quality": map[string]any{"name": name}, "weight": weight})
			}
		}
		answer = defs
	case p == "/manualimport" && r.Method == http.MethodGet && a.kind == Radarr:
		answer = []map[string]any{{"id": 1, "path": "/in/Film (1999).mkv", "size": 10, "movie": matched, "quality": named("WEBDL-1080p"), "rejections": a.judge(1, "WEBDL-1080p")}}
	case p == "/manualimport" && r.Method == http.MethodGet:
		var list []map[string]any
		for n := 1; n <= 3; n++ {
			eps := []any{a.episode(n)}
			if a.double && n == 1 {
				eps = append(eps, a.episode(2))
			}
			if a.other { // which has every episode, in a poor quality
				eps = []any{map[string]any{"id": 900 + n, "seasonNumber": 1, "episodeNumber": n, "episodeFileId": 900 + n}}
			}
			list = append(list, map[string]any{"id": n, "path": fmt.Sprintf("/in/Show S01E%02d.mkv", n), "series": matched, "seasonNumber": 1, "episodes": eps, "quality": named("HDTV-1080p"), "rejections": a.judge(n, "HDTV-1080p")})
		}
		answer = list
	case p == "/manualimport":
		a.asked++
		if a.noPost != 0 {
			w.WriteHeader(a.noPost)
			return
		}
		var files []struct {
			ID         int
			Path       string
			MovieID    int
			SeriesID   int
			Season     *int `json:"seasonNumber"`
			EpisodeIDs []int
			Quality    map[string]any
		}
		_ = json.NewDecoder(r.Body).Decode(&files)
		var list []map[string]any
		for _, f := range files {
			n := 1
			if a.kind == Sonarr {
				if f.Season == nil || f.SeriesID != 7 || len(f.EpisodeIDs) == 0 || f.EpisodeIDs[0] > 103 {
					a.t.Errorf("posted without its episode: %+v", f)
				}
				n = f.EpisodeIDs[0] - 100
			} else if f.MovieID != 7 {
				a.t.Errorf("posted without its movie: %+v", f) // Radarr answers 404 to that
			}
			list = append(list, map[string]any{"path": f.Path, "rejections": a.judge(n, qualityName(f.Quality))})
		}
		answer = list
	case p == "/episode":
		if id := r.URL.Query().Get("seriesId"); id != "7" {
			a.t.Errorf("episodes of series %s", id)
		}
		answer = []any{a.episode(1), a.episode(2), a.episode(3)}
	case p == "/moviefile" || p == "/episodefile":
		list := []map[string]any{}
		for id, q := range a.have {
			list = append(list, map[string]any{"id": id, "path": fmt.Sprintf("/lib/%d.mkv", id), "size": 5, "quality": named(q)})
		}
		answer = list
	case p == "/command":
		var body struct {
			Files []struct {
				Path              string
				MovieID, SeriesID int
				Quality           map[string]any
			}
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, f := range body.Files {
			if f.MovieID+f.SeriesID != 7 {
				a.t.Errorf("%s imported as %d", f.Path, f.MovieID+f.SeriesID)
			}
			a.sent = append(a.sent, strings.TrimPrefix(f.Path, "/in/")+" "+qualityName(f.Quality))
		}
		answer = map[string]any{"id": 1, "status": "completed"}
	default:
		w.WriteHeader(404)
		return
	}
	_ = json.NewEncoder(w).Encode(answer)
}

func (a *judgingApp) client(t *testing.T) *Client {
	a.t = t
	srv := httptest.NewServer(a)
	t.Cleanup(srv.Close)
	return New(a.kind, config.ArrApp{Enabled: true, URL: srv.URL, APIKey: "k"}, 5*time.Second, nil)
}

func TestImportJudgedByItsRealQuality(t *testing.T) {
	const film = "Film (1999).mkv"
	for name, tc := range map[string]struct {
		have, quality string
		replace       map[int]int64
		also          string
		noPost        int
		want          string // "sent", "replaced", "held" or the error
		asked         int
	}{
		"nothing in the library":           {quality: "Remux-1080p", want: "sent", asked: 1},
		"better than the library's":        {have: "Bluray-1080p", quality: "Remux-1080p", want: "replaced", asked: 1},
		"as good as the library's":         {have: "Remux-1080p", quality: "Remux-1080p", want: "held", asked: 1},
		"worse than the library's":         {have: "Remux-2160p", quality: "Remux-1080p", want: "held", asked: 1},
		"a person chose it":                {have: "Remux-1080p", quality: "Remux-1080p", replace: map[int]int64{1: 5}, want: "replaced", asked: 1},
		"a person chose it, though worse":  {have: "Remux-2160p", quality: "Remux-1080p", replace: map[int]int64{1: 5}, want: "replaced", asked: 1},
		"chosen over another file":         {have: "Remux-1080p", quality: "Remux-1080p", replace: map[int]int64{4: 5}, want: "held", asked: 1},
		"chosen over the file as it was":   {have: "Remux-1080p", quality: "Remux-1080p", replace: map[int]int64{1: 4}, want: "held", asked: 1},
		"another reason":                   {quality: "Remux-1080p", also: "Not enough free space", want: "Not enough free space", asked: 1},
		"another reason, a person chose":   {have: "Remux-2160p", quality: "Remux-1080p", replace: map[int]int64{1: 5}, also: "Not enough free space", want: "Not enough free space", asked: 1},
		"quality unknown here":             {have: "WEBDL-1080p", want: "held"},
		"quality unknown to the app":       {have: "Bluray-1080p", quality: "Remux-8K", want: "held"},
		"library's quality unknown":        {have: "Laserdisc", quality: "Remux-1080p", want: "held", asked: 1},
		"cannot judge again, better":       {have: "Bluray-1080p", quality: "Remux-1080p", noPost: 405, want: "replaced", asked: 1},
		"cannot judge again, as good":      {have: "Remux-1080p", quality: "Remux-1080p", noPost: 404, want: "held", asked: 1},
		"cannot judge again, other reason": {quality: "Remux-1080p", also: "Sample", noPost: 500, want: "Sample", asked: 1},
		"away when it should judge again":  {quality: "Remux-1080p", noPost: 503, want: "http 503", asked: 1},
	} {
		t.Run(name, func(t *testing.T) {
			a := &judgingApp{kind: Radarr, have: map[int]string{}, also: tc.also, noPost: tc.noPost}
			if tc.have != "" {
				a.have[1] = tc.have
			}
			res, err := a.client(t).Import(context.Background(), "/in", ImportOptions{Quality: tc.quality, Replace: tc.replace})
			got := "sent"
			switch {
			case err != nil:
				got = err.Error()
			case len(res.Held) > 0:
				got = "held"
				if h := res.Held[film]; len(h.Files) != 1 || h.Files[0] != (File{ID: 1, Path: "/lib/1.mkv", Size: 5, Quality: tc.have}) {
					t.Errorf("held for %+v", h)
				}
			case len(res.Replaced[film]) == 1:
				got = "replaced"
			}
			if got != tc.want && (err == nil || !strings.Contains(got, tc.want)) {
				t.Fatalf("%s, want %s", got, tc.want)
			}
			if sent := got == "sent" || got == "replaced"; sent != (len(a.sent) == 1) || sent && a.sent[0] != film+" "+tc.quality {
				t.Fatalf("sent %q", a.sent)
			}
			if a.asked != tc.asked {
				t.Fatalf("judged again %d times, want %d", a.asked, tc.asked)
			}
		})
	}
}

// A disc's episodes are decided on one by one.
func TestImportEpisodesJudgedByTheirRealQuality(t *testing.T) {
	a := &judgingApp{kind: Sonarr, have: map[int]string{1: "Bluray-1080p Remux", 2: "Bluray-1080p"}}
	c := a.client(t)
	res, err := c.Import(context.Background(), "/in", ImportOptions{Quality: "Bluray-1080p Remux"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Show S01E02.mkv Bluray-1080p Remux", "Show S01E03.mkv Bluray-1080p Remux"}; !reflect.DeepEqual(a.sent, want) {
		t.Fatalf("sent %q, want %q", a.sent, want)
	}
	if h := res.Held["Show S01E01.mkv"]; len(res.Held) != 1 || h.Quality != "Bluray-1080p Remux" || len(h.Files) != 1 || h.Files[0].ID != 1 {
		t.Fatalf("held %+v", res.Held)
	}
	if r := res.Replaced["Show S01E02.mkv"]; len(res.Replaced) != 1 || len(r) != 1 || r[0].ID != 2 {
		t.Fatalf("replaced %+v", res.Replaced)
	}
	if res.Imported != 2 || res.ItemID != 7 || len(res.Rejected) != 0 {
		t.Fatalf("res = %+v", res)
	}
}

// The titles of one disc can differ in quality.
func TestImportQualityOfEachFile(t *testing.T) {
	a := &judgingApp{kind: Sonarr, have: map[int]string{1: "WEBDL-1080p", 2: "WEBDL-1080p"}}
	res, err := a.client(t).Import(context.Background(), "/in", ImportOptions{Qualities: map[string]string{"Show S01E01.mkv": "Bluray-1080p Remux", "Show S01E02.mkv": "HDTV-1080p"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Show S01E01.mkv Bluray-1080p Remux", "Show S01E03.mkv HDTV-1080p"}; !reflect.DeepEqual(a.sent, want) || len(res.Held) != 1 {
		t.Fatalf("sent %q, want %q, held %v", a.sent, want, res.Held)
	}
}

// The library's file of one episode is as good as a double episode, but the
// library lacks the other.
func TestImportDoubleEpisodeHalfInLibrary(t *testing.T) {
	a := &judgingApp{kind: Sonarr, double: true, have: map[int]string{1: "Bluray-1080p Remux"}}
	res, err := a.client(t).Import(context.Background(), "/in", ImportOptions{Quality: "Bluray-1080p Remux", Files: []string{"/in/Show S01E01.mkv"}})
	if h := res.Held["Show S01E01.mkv"]; err != nil || len(h.Files) != 1 || !reflect.DeepEqual(h.Lacks, []string{"S01E02"}) || len(a.sent) != 0 {
		t.Fatalf("%v, %+v, sent %q", err, res, a.sent)
	}
	a.have[2] = "Bluray-1080p Remux"
	res, err = a.client(t).Import(context.Background(), "/in", ImportOptions{Quality: "Bluray-1080p Remux", Files: []string{"/in/Show S01E01.mkv"}})
	if h := res.Held["Show S01E01.mkv"]; err != nil || len(h.Files) != 2 || len(h.Lacks) != 0 || len(a.sent) != 0 {
		t.Fatalf("%v, %+v, sent %q", err, res, a.sent)
	}
}

// Another title of the same name is not the one that the files are of.
func TestImportForTheRightTitle(t *testing.T) {
	a := &judgingApp{kind: Sonarr, other: true, have: map[int]string{1: "Bluray-1080p Remux"}}
	res, err := a.client(t).Import(context.Background(), "/in", ImportOptions{Quality: "Bluray-1080p Remux", Item: 7})
	if want := []string{"Show S01E02.mkv Bluray-1080p Remux", "Show S01E03.mkv Bluray-1080p Remux"}; err != nil || !reflect.DeepEqual(a.sent, want) || res.ItemID != 7 || res.Held["Show S01E01.mkv"].Files[0].ID != 1 {
		t.Fatalf("%v, sent %q, %+v", err, a.sent, res)
	}
	a = &judgingApp{kind: Radarr, other: true, have: map[int]string{1: "Remux-1080p"}}
	res, err = a.client(t).Import(context.Background(), "/in", ImportOptions{Quality: "Remux-1080p", Item: 7})
	if err != nil || len(a.sent) != 0 || res.ItemID != 7 || len(res.Held) != 1 {
		t.Fatalf("%v, sent %q, %+v", err, a.sent, res)
	}
}

func TestImportIntoJudgedByItsRealQuality(t *testing.T) {
	a := &judgingApp{kind: Radarr, have: map[int]string{1: "Bluray-1080p"}} // still listed when the preview is made
	if _, err := a.client(t).ImportInto(context.Background(), "/in", 7, 10, ImportOptions{Quality: "Remux-1080p"}); err != nil || len(a.sent) != 1 {
		t.Fatalf("err = %v, sent %q", err, a.sent)
	}
}
