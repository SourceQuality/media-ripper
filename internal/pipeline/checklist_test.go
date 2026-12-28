package pipeline

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/checklist"
	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/selector"
	"github.com/sourcequality/media-ripper/internal/store"
)

const testList = `TRUE,Kept Film,1999
TRUE,Lost Film,2001
TRUE,Unknown Film,2002
FALSE,Ripped Yesterday,2003
FALSE,Bought Online,2004
FALSE,Still to Do,2005
X,Bad Disc,2006
FALSE,Whole Show,2010-12
FALSE,Half Show: Seasons 1-2,2015-19
TRUE,Two of a Name,1990
FALSE,Straight to Folder,2007
FALSE,Half a Film,2008
`

type checklistEnv struct {
	*Manager
	list string // what Google sends; "" for no answer
	apps *httptest.Server
	down bool
	// filmsDown: only Radarr does not answer.
	filmsDown bool
	reads     atomic.Int32
}

func newChecklistEnv(t *testing.T) *checklistEnv {
	t.Helper()
	e := &checklistEnv{list: testList}
	e.apps = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("comparing sent %s %s", r.Method, r.URL)
		}
		if e.down || e.filmsDown && r.URL.Path == "/api/v3/movie" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		e.reads.Add(1)
		switch r.URL.Path {
		case "/api/v3/movie":
			film := func(id int, title string, year int, file string) string {
				return fmt.Sprintf(`{"tmdbId":%d,"title":"%s","year":%d,"hasFile":%t%s}`, id, title, year, file != "", file)
			}
			disc := `,"movieFile":{"size":70000000000,"quality":{"quality":{"name":"Remux-2160p","source":"bluray","resolution":2160}}}`
			web := `,"movieFile":{"size":5000000000,"sceneName":"Bought.Online.2004.1080p","quality":{"quality":{"name":"WEBDL-1080p","source":"webdl","resolution":1080}}}`
			list := []string{film(1, "Kept Film", 1999, disc), film(2, "Lost Film", 2001, ""), film(3, "Ripped Yesterday", 2003, disc), film(4, "Bought Online", 2004, web),
				film(5, "Two of a Name", 1990, disc), film(6, "Two of a Name", 1990, ""), film(8, "Half a Film", 2008, ""), film(9, "Closed Season 2", 2008, disc)}
			_, _ = io.WriteString(w, "["+strings.Join(list, ",")+"]")
		case "/api/v3/series":
			_, _ = io.WriteString(w, `[{"tvdbId":11,"title":"Whole Show","year":2010,"seasons":[{"seasonNumber":0,"statistics":{"episodeFileCount":0,"totalEpisodeCount":9}},
				{"seasonNumber":1,"statistics":{"episodeFileCount":8,"episodeCount":0,"totalEpisodeCount":8}},{"seasonNumber":2,"statistics":{"episodeFileCount":8,"totalEpisodeCount":8}}]},
				{"tvdbId":12,"title":"Half Show","year":2015,"seasons":[{"seasonNumber":1,"statistics":{"episodeFileCount":10,"totalEpisodeCount":10}},{"seasonNumber":2,"statistics":{"episodeFileCount":3,"totalEpisodeCount":10}},
				{"seasonNumber":3,"statistics":{"episodeFileCount":0,"totalEpisodeCount":10}}]}]`)
		}
	}))
	t.Cleanup(e.apps.Close)
	cfg := config.Default()
	cfg.Output.Path, cfg.Workspace = t.TempDir(), t.TempDir()
	cfg.Sheet.URL = "https://docs.google.com/spreadsheets/d/e/2PACX-test/pub?gid=1&single=true&output=csv"
	cfg.Arr.Radarr.Enabled, cfg.Arr.Radarr.URL, cfg.Arr.Radarr.APIKey = true, e.apps.URL, "k"
	cfg.Arr.Sonarr.Enabled, cfg.Arr.Sonarr.URL, cfg.Arr.Sonarr.APIKey = true, e.apps.URL, "k"
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.Manager = New(Deps{Config: &cfg, Store: st, HTTPClient: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.URL.Host != "docs.google.com" {
			t.Errorf("sent %s %s", r.Method, r.URL)
		}
		code := http.StatusOK
		if e.list == "" {
			code = http.StatusServiceUnavailable
		}
		return &http.Response{StatusCode: code, Status: fmt.Sprint(code), Header: http.Header{}, Body: io.NopCloser(bytes.NewReader([]byte(e.list))), Request: r}, nil
	})}})
	return e
}

func (e *checklistEnv) rows(t *testing.T, fresh bool) (ChecklistView, map[string]ChecklistRow) {
	t.Helper()
	v, err := e.Checklist(context.Background(), fresh)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]ChecklistRow{}
	for _, r := range v.Rows {
		out[r.Title] = r
	}
	return v, out
}

func ripped(id, disc, title string, year, tmdb int, imported string, part *DiscPart) Job {
	return Job{ID: id, Fingerprint: disc, Stage: StageDone, FinishedAt: time.Now(), Part: part, Identity: &metadata.Identity{Kind: metadata.KindMovie, Title: title, Year: year, TMDBID: tmdb},
		Outputs: []Output{{Path: "/x.mkv", Import: imported}, {Path: "/extra.mkv", Extra: "featurettes"}}}
}

func TestChecklist(t *testing.T) {
	e := newChecklistEnv(t)
	for _, j := range []Job{
		ripped("a", "d1", "Still to Do", 2005, 5, "imported", nil), // corrected below: it was another film
		ripped("b", "d1", "Ripped Yesterday", 2003, 3, "imported", nil),
		ripped("c", "d2", "Lost Film", 2001, 2, "not imported: no space", nil),
		ripped("d", "d3", "Straight to Folder", 2007, 7, "", nil),
		ripped("e", "d4", "Half a Film", 2008, 8, "", &DiscPart{Number: 1, Total: 2, State: partWaiting}),
	} {
		if err := e.deps.Store.AppendHistory(j); err != nil {
			t.Fatal(err)
		}
	}
	v, rows := e.rows(t, false)
	if !v.Set || v.Error != "" || v.Radarr.State != "ok" || v.Sonarr.State != "ok" || len(v.Rows) != 12 {
		t.Fatalf("view = %+v", v)
	}
	for title, want := range map[string]struct{ check, have string }{
		"Kept Film":              {"", "all"},
		"Lost Film":              {checkMissing, "none"},
		"Unknown Film":           {checkMissing, "none"},
		"Ripped Yesterday":       {checkTick, "all"},
		"Bought Online":          {checkHave, "all"},
		"Still to Do":            {"", "none"},
		"Bad Disc":               {"", "none"},
		"Whole Show":             {checkHave, "all"},
		"Half Show: Seasons 1-2": {"", "some"},
		"Two of a Name":          {checkPick, "none"},
		"Straight to Folder":     {checkTick, "none"},
		"Half a Film":            {"", "none"},
	} {
		r := rows[title]
		if r.Check != want.check || r.File == nil || r.File.Have != want.have {
			t.Errorf("%s: check %q file %+v, want %+v", title, r.Check, r.File, want)
		}
	}
	if f := rows["Bought Online"].File; !f.Download || f.Resolution != 1080 {
		t.Errorf("download = %+v", f)
	}
	if f := rows["Kept Film"].File; f.Download || f.Quality != "Remux-2160p" {
		t.Errorf("own rip = %+v", f)
	}
	if f := rows["Half Show: Seasons 1-2"].File; f.Seasons != 2 || f.Complete != 1 {
		t.Errorf("seasons = %+v", f)
	}
	if h := rows["Ripped Yesterday"].Here; h == nil || h.JobID != "b" {
		t.Errorf("here = %+v", h)
	}
	if m := rows["Two of a Name"].Maybe; len(m) != 2 {
		t.Errorf("maybe = %+v", m)
	}

	// A second look within minutes reads nothing again.
	reads := e.reads.Load()
	if e.rows(t, false); e.reads.Load() != reads {
		t.Error("read again right away")
	}
	if e.rows(t, true); e.reads.Load() != reads+2 {
		t.Errorf("a fresh look made %d reads", e.reads.Load()-reads)
	}
}

// The Blu-ray does not count for the 4K disc of the same film, nor one season
// for the next.
func TestChecklistWhichDisc(t *testing.T) {
	bluray, uhd, dvd := &RippedHere{JobID: "bluray", disc: "Blu-ray"}, &RippedHere{JobID: "uhd", disc: "4K"}, &RippedHere{JobID: "dvd", disc: "DVD"}
	old, hand := &RippedHere{JobID: "old"}, &RippedHere{JobID: "hand", kept: true}
	s1, sx := &RippedHere{JobID: "s1", seasons: []int{1}}, &RippedHere{JobID: "sx"}
	h := rippedDiscs{
		films:  []*rippedFilm{{1, []*RippedHere{bluray}}, {2, []*RippedHere{dvd, uhd}}, {3, []*RippedHere{old}}, {0, []*RippedHere{hand}}},
		filmIx: checklist.NewIndex([]checklist.Entry{{Titles: []string{"One"}, Year: 2001}, {Titles: []string{"Two"}, Year: 2002}, {Titles: []string{"Three"}, Year: 2003}, {Titles: []string{"By Hand"}, Year: 2004}}),
		shows:  map[string][]*RippedHere{"tvdb:9": {s1}, "tmdb:8": {sx}},
	}
	row := func(title, year, format string, id int) ChecklistRow {
		r := ChecklistRow{Row: checklist.Row{Title: title, Year: year, Format: format}}
		if r.TV = r.Row.TV(); id != 0 {
			r.Match = &LibraryTitle{ID: id}
		}
		return r
	}
	for _, c := range []struct {
		row  ChecklistRow
		want string
	}{
		{row("One", "2001", "4K", 1), ""},
		{row("One", "2001", "Blu-ray", 1), "bluray"},
		{row("One", "2001", "", 1), "bluray"}, // the sheet does not say
		{row("Two", "2002", "4K", 2), "uhd"},
		{row("Two", "2002", "DVD", 2), "dvd"},
		{row("Two", "2002", "Blu-ray", 2), ""},
		{row("Two", "2002", "4K", 22), ""}, // another film of that name
		{row("Two", "2002", "4K", 0), "uhd"},
		{row("Three", "2003", "4K", 3), "old"}, // the history does not say
		{row("By Hand", "2004", "4K", 77), "hand"},
		{row("By Hand", "2004", "", 0), "hand"},
		{row("Show: Season 1", "2010", "", 9), "s1"},
		{row("Show: Seasons 1-3", "2010-12", "", 9), "s1"},
		{row("Show: Season 2", "2011", "", 9), ""},
		{row("Show", "2010-12", "", 9), "s1"},
	} {
		got := ""
		if x := h.find(c.row); x != nil {
			got = x.JobID
		}
		if got != c.want {
			t.Errorf("%s, %s: %q, want %q", c.row.Title, c.row.Format, got, c.want)
		}
	}
	other := row("Other: Season 2", "2011", "", 7)
	other.tmdb = 8
	if x := h.find(other); x != sx {
		t.Errorf("by its TMDB number: %+v", x)
	}
}

// What the history says about a disc: its kind, its seasons, and that two
// discs are one film.
func TestRippedHere(t *testing.T) {
	e := newChecklistEnv(t)
	job := func(id, title string, tmdb int, video ...string) Job {
		j := ripped(id, "disc-"+id, title, 2010, tmdb, "imported", nil)
		for _, v := range video {
			j.Titles = append(j.Titles, TitleSummary{Video: v})
		}
		return j
	}
	kind := func(k string, j Job) Job { j.DiscType = k; return j }
	show := func(id string, season int, picks ...int) Job {
		j := job(id, "Whole Show", 0)
		j.Identity.Kind, j.Identity.TVDBID, j.Identity.Season = metadata.KindTV, 11, season
		if picks != nil {
			j.Selection = &selector.Selection{}
			for _, n := range picks {
				j.Selection.Picks = append(j.Selection.Picks, selector.Pick{Season: n})
			}
		}
		return j
	}
	for _, j := range []Job{
		kind("Blu-ray disc", job("1", "Home Made", 0, "1920x1080")), kind("DVD disc", job("2", "Home Made", 0)), job("3", "home made", 40, "3840x2160", "1920x1080"),
		kind("Blu-ray disc", job("4", "Same Name", 50, "")), job("5", "Same Name", 51),
		show("6", 1), show("7", 1, 1, 1, 2),
	} {
		if err := e.deps.Store.AppendHistory(j); err != nil {
			t.Fatal(err)
		}
	}
	h, err := e.rippedHere()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range h.films {
		s := fmt.Sprint(f.tmdb)
		for _, d := range f.discs {
			s += " " + d.JobID
			if d.disc != "" {
				s += "=" + d.disc
			}
		}
		got = append(got, s)
	}
	if want := []string{"51 5", "50 4", "40 3=4K 2=DVD 1=Blu-ray"}; !slices.Equal(got, want) {
		t.Errorf("films = %q, want %q", got, want)
	}
	if s := h.shows["tvdb:11"]; len(s) != 2 || !slices.Equal(s[0].seasons, []int{1, 2}) || !slices.Equal(s[1].seasons, []int{1}) {
		t.Errorf("shows = %+v", s)
	}
}

// A few titles could be a show or a film.
func TestChecklistFilmOrShow(t *testing.T) {
	e := newChecklistEnv(t)
	e.list = "TRUE,Closed Season 2,2008\nTRUE,Whole Show: The Complete Series,2010\nTRUE,Whole Show: Season 1 (Slip Cover),2010\nTRUE,Whole Show,2010\nTRUE,Kept Film,1999\n"
	_, rows := e.rows(t, false)
	for title, tv := range map[string]bool{"Closed Season 2": false, "Whole Show: The Complete Series": true, "Whole Show: Season 1 (Slip Cover)": true, "Whole Show": true} {
		if r := rows[title]; r.TV != tv || r.Check != "" || r.File == nil || r.File.Have != "all" {
			t.Errorf("%s = %+v %+v", title, r, r.File)
		}
	}
	// Without Radarr nobody knows which it is, and nothing is called missing.
	e.filmsDown = true
	if v, rows := e.rows(t, true); v.Radarr.State != "bad" || rows["Closed Season 2"].Check != "" || rows["Whole Show"].Check != "" || rows["Whole Show: The Complete Series"].File.Have != "all" {
		t.Errorf("without Radarr: %+v", rows)
	}
	e.filmsDown = false
	e.rows(t, true)
	// A title that was picked and is not in the library any more.
	if err := e.PickTitle(rows["Kept Film"].Key, &store.SheetPick{Kind: "movie", ID: 99, Title: "Removed", Year: 1999}); err != nil {
		t.Fatal(err)
	}
	if _, rows = e.rows(t, false); !rows["Kept Film"].Gone || rows["Kept Film"].Check != checkMissing || rows["Closed Season 2"].Gone {
		t.Errorf("gone = %+v", rows["Kept Film"])
	}
}

func TestChecklistPick(t *testing.T) {
	e := newChecklistEnv(t)
	_, rows := e.rows(t, false)
	key := rows["Two of a Name"].Key
	if err := e.PickTitle(key, &store.SheetPick{Kind: "movie", ID: 5, Title: "Two of a Name", Year: 1990}); err != nil {
		t.Fatal(err)
	}
	if _, rows = e.rows(t, false); rows["Two of a Name"].Check != "" || !rows["Two of a Name"].Picked || rows["Two of a Name"].Match.ID != 5 {
		t.Fatalf("picked = %+v", rows["Two of a Name"])
	}
	// The row may move in the sheet; the pick stays with it.
	e.list = "FALSE,A New First Row,2020\n" + testList
	if _, rows = e.rows(t, true); !rows["Two of a Name"].Picked {
		t.Fatal("the pick was lost when the row moved")
	}
	if err := e.PickTitle(key, &store.SheetPick{Kind: "movie"}); err != nil { // none of them
		t.Fatal(err)
	}
	if _, rows = e.rows(t, false); rows["Two of a Name"].Check != checkMissing || rows["Two of a Name"].Match != nil {
		t.Fatalf("none = %+v", rows["Two of a Name"])
	}
	if err := e.PickTitle(key, nil); err != nil {
		t.Fatal(err)
	}
	if _, rows = e.rows(t, false); rows["Two of a Name"].Check != checkPick {
		t.Fatalf("forgotten = %+v", rows["Two of a Name"])
	}
	for _, p := range []*store.SheetPick{{Kind: "book", ID: 1, Title: "x"}, {Kind: "movie", ID: -1, Title: "x"}, {Kind: "movie", ID: 1}} {
		if e.PickTitle(key, p) == nil {
			t.Errorf("accepted %+v", p)
		}
	}
	list, err := e.LibraryTitles(context.Background(), "movie", "two nam")
	if err != nil || len(list) != 2 || list[0].ID != 5 {
		t.Errorf("titles = %+v, %v", list, err)
	}
	if _, err := e.LibraryTitles(context.Background(), "book", "x"); err == nil {
		t.Error("searched for a book")
	}
}

// Not being able to ask is not the same as "not there": with Radarr down, or
// not set up, no ticked film may be called missing.
func TestChecklistWithoutApps(t *testing.T) {
	e := newChecklistEnv(t)
	if err := e.deps.Store.AppendHistory(ripped("b", "d1", "Ripped Yesterday", 2003, 3, "imported", nil)); err != nil {
		t.Fatal(err)
	}
	look := func(state string) {
		t.Helper()
		v, rows := e.rows(t, true)
		if v.Radarr.State != state || v.Sonarr.State != state {
			t.Fatalf("apps = %+v %+v", v.Radarr, v.Sonarr)
		}
		for title, r := range rows {
			want := ""
			if title == "Ripped Yesterday" {
				want = checkTick // its own history is enough
			}
			if r.Check != want || r.File != nil {
				t.Errorf("%s, apps %s: check %q file %+v", title, state, r.Check, r.File)
			}
		}
	}
	e.down = true
	look("bad")
	cfg := *e.Config()
	cfg.Arr.Radarr.Enabled, cfg.Arr.Sonarr.Enabled = false, false
	e.SetConfig(&cfg)
	look("off")
}

// When Google does not answer, the last list stays, with the reason.
func TestChecklistOffline(t *testing.T) {
	e := newChecklistEnv(t)
	e.rows(t, false)
	e.list = ""
	v, _ := e.rows(t, true)
	if v.Error == "" || len(v.Rows) != 12 || v.ReadAt.IsZero() {
		t.Fatalf("offline: error %q, %d rows", v.Error, len(v.Rows))
	}
	// The rows of one list are never shown for another.
	cfg := *e.Config()
	cfg.Sheet.URL = strings.Replace(cfg.Sheet.URL, "2PACX-test", "2PACX-other", 1)
	e.SetConfig(&cfg)
	if v, _ := e.rows(t, false); v.Error == "" || len(v.Rows) != 0 {
		t.Fatalf("another list: error %q, %d rows", v.Error, len(v.Rows))
	}
	cfg.Sheet.URL = ""
	e.SetConfig(&cfg)
	if v, _ := e.rows(t, false); v.Set || len(v.Rows) != 0 {
		t.Fatalf("no list: %+v", v)
	}
}

func TestChecklistCheck(t *testing.T) {
	row := func(mark checklist.Mark, format string, f *LibraryFile, h *RippedHere) ChecklistRow {
		return ChecklistRow{Row: checklist.Row{Mark: mark, Format: format}, File: f, Here: h}
	}
	all := func(res int) *LibraryFile { return &LibraryFile{Have: "all", Resolution: res} }
	for name, c := range map[string]struct {
		row  ChecklistRow
		want string
	}{
		"4K disc, 1080p file":                            {row(checklist.Ripped, "4K", all(1080), nil), checkSmaller},
		"4K disc, 4K file":                               {row(checklist.Ripped, "4K", all(2160), nil), ""},
		"4K disc, unknown file":                          {row(checklist.Ripped, "4K", all(0), nil), ""},
		"Blu-ray, 1080p file":                            {row(checklist.Ripped, "Blu-ray", all(1080), nil), ""},
		"4K disc to do, 1080p file":                      {row(checklist.Todo, "4K", all(1080), nil), ""},
		"4K disc to do, 1080p file, some disc ripped":    {row(checklist.Todo, "4K", all(1080), &RippedHere{}), ""},
		"4K disc ripped, 1080p file":                     {row(checklist.Todo, "4K", all(1080), &RippedHere{disc: "4K"}), checkTick},
		"4K disc to do, 4K file":                         {row(checklist.Todo, "4K", all(2160), nil), checkHave},
		"Blu-ray to do, DVD file":                        {row(checklist.Todo, "Blu-ray", all(480), nil), ""},
		"Blu-ray to do, 4K file":                         {row(checklist.Todo, "Blu-ray", all(2160), nil), checkHave},
		"X, then ripped after all":                       {row(checklist.Failed, "", all(1080), &RippedHere{}), checkTick},
		"ripped, then deleted":                           {row(checklist.Todo, "", &LibraryFile{Have: "none"}, &RippedHere{}), ""},
		"ticked, delivered to the folder without Radarr": {row(checklist.Ripped, "", &LibraryFile{Have: "none"}, &RippedHere{kept: true}), ""},
	} {
		if got := c.row.check(); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
