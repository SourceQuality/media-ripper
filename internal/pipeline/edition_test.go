package pipeline

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/selector"
	"github.com/sourcequality/media-ripper/internal/store"
)

func rightMovie() *metadata.Identity {
	return &metadata.Identity{Kind: metadata.KindMovie, Title: "Right Movie", Year: 2001, TMDBID: 2, Runtime: 136 * time.Minute, Confidence: 1, Source: "test"}
}

// cutEnv has a disc of Right Movie in the drive, under a label.
func cutEnv(t *testing.T, label string) (*env, *fakeApp) {
	e, radarr, _ := titleEnv(t, strings.ReplaceAll(movieInfo, "THE_MATRIX", label), fakeProvider{rightMovie()})
	e.run(t)
	e.drv.insert("fp-cut", label)
	return e, radarr
}

func (e *env) done(t *testing.T) Job {
	t.Helper()
	j := e.waitDone(t)
	return e.waitHistory(t, func(h Job) bool { return h.ID == j.ID })
}

func names(t *testing.T, a *fakeApp, tmdb int) (out []string) {
	t.Helper()
	it := a.item(tmdb)
	if it == nil {
		t.Fatalf("movie %d is not in the library", tmdb)
	}
	for _, p := range held(t, it["path"].(string)) {
		out = append(out, filepath.Base(p))
	}
	return out
}

func set(s string) *string { return &s }

// The label's edition goes to Radarr, which names the file by it. Afterwards
// it is changed and removed here, and the disc remembers.
func TestEditionFromLabelToRadarr(t *testing.T) {
	e, radarr := cutEnv(t, "RIGHT_MOVIE_THE_FINAL_CUT")
	j := e.done(t)
	if got := names(t, radarr, 2); jobEdition(j) != "Final Cut" || len(j.Warnings) != 0 || !slices.Equal(got, []string{"Right Movie (2001) {edition-Final Cut}.mkv"}) {
		t.Fatalf("edition %q, files %q, warnings %q", jobEdition(j), got, j.Warnings)
	}
	edit := ReviewEdit{Kind: metadata.KindMovie, Title: "Right Movie", Year: 2001, TMDBID: 2}
	for _, c := range [][3]string{
		{" Work{print} ", "Work print", "Right Movie (2001) {edition-Work print}.mkv"},
		{"", "", "Right Movie (2001).mkv"},
	} {
		edit.Edition = set(c[0])
		got, msg, err := e.m.CorrectTitle(context.Background(), j.ID, edit)
		if err != nil || jobEdition(got) != c[1] || !strings.HasPrefix(msg, "Edition ") || strings.Contains(msg, "Radarr") {
			t.Fatalf("%q: edition %q, %q, %v", c[0], jobEdition(got), msg, err)
		}
		if files := names(t, radarr, 2); !slices.Equal(files, []string{c[2]}) {
			t.Fatalf("%q: files %q", c[0], files)
		}
		dm, ok := e.st.DiscMatch("fp-cut")
		if !ok || dm.TMDBID != 2 || dm.Editions == nil || dm.Editions[0] != c[1] {
			t.Fatalf("remembered %+v", dm)
		}
		if now, _ := e.m.Record(j.ID); jobEdition(now) != c[1] {
			t.Fatalf("record %+v", now.Selection)
		}
	}
	// Without the token in Radarr's format the answer says what is missing.
	radarr.set(func() { radarr.format = "{Movie Title} ({Release Year})" })
	edit.Edition = set("Final Cut")
	if _, msg, err := e.m.CorrectTitle(context.Background(), j.ID, edit); err != nil || !strings.Contains(msg, "{edition-{Edition Tags}}") {
		t.Fatalf("%q, %v", msg, err)
	}
	// Saying nothing about it is no change.
	edit.Edition = nil
	if _, _, err := e.m.CorrectTitle(context.Background(), j.ID, edit); err == nil || err.Error() != "title is unchanged" {
		t.Fatalf("unchanged: %v", err)
	}
}

// An import stands when Radarr does not take the edition, and saving it again
// works later.
func TestEditionRefused(t *testing.T) {
	e, radarr, _ := titleEnv(t, strings.ReplaceAll(movieInfo, "THE_MATRIX", "RIGHT_MOVIE_UNCUT"), fakeProvider{rightMovie()})
	radarr.noEditions = true
	e.run(t)
	e.drv.insert("fp-cut", "RIGHT_MOVIE_UNCUT")
	j := e.done(t)
	if j.Outputs[0].Import != "imported" || importFailed(j) || len(j.Warnings) != 1 || !strings.HasPrefix(j.Warnings[0], "radarr: edition Uncut not set") {
		t.Fatalf("outputs %+v, warnings %q", j.Outputs, j.Warnings)
	}
	edit := ReviewEdit{Kind: metadata.KindMovie, Title: "Right Movie", Year: 2001, TMDBID: 2, Edition: set("Uncut")}
	if _, _, err := e.m.CorrectTitle(context.Background(), j.ID, edit); err == nil {
		t.Fatal("refused, but no error")
	}
	radarr.set(func() { radarr.noEditions = false })
	got, _, err := e.m.CorrectTitle(context.Background(), j.ID, edit)
	if err != nil || len(got.Warnings) != 0 {
		t.Fatalf("%v, warnings %q", err, got.Warnings)
	}
	if files := names(t, radarr, 2); !slices.Equal(files, []string{"Right Movie (2001) {edition-Uncut}.mkv"}) {
		t.Fatalf("files %q", files)
	}
}

// A disc that went in as a movie with the edition in its title keeps that as
// its edition when it is moved to the movie itself.
func TestEditionFromWrongTitle(t *testing.T) {
	wrong := &metadata.Identity{Kind: metadata.KindMovie, Title: "Right Movie: The Final Cut", Year: 2007, TMDBID: 3, Runtime: 136 * time.Minute, Confidence: 1, Source: "test"}
	e, radarr, _ := titleEnv(t, movieInfo, fakeProvider{wrong})
	radarr.catalog = append(radarr.catalog, movie("Right Movie: The Final Cut", 2007, 3))
	e.run(t)
	e.drv.insert("fp-cut", "BD_ROM")
	j := e.done(t)
	got, msg, err := e.m.CorrectTitle(context.Background(), j.ID, ReviewEdit{Kind: metadata.KindMovie, Title: "Right Movie", Year: 2001, TMDBID: 2})
	if err != nil || jobEdition(got) != "Final Cut" || msg != "Moved to Right Movie (2001), Final Cut in Radarr" {
		t.Fatalf("edition %q, %q, %v", jobEdition(got), msg, err)
	}
	if files := names(t, radarr, 2); !slices.Equal(files, []string{"Right Movie (2001) {edition-Final Cut}.mkv"}) {
		t.Fatalf("files %q", files)
	}
}

// A better rip of another edition does not replace the library's unasked.
func TestOtherEditionWaits(t *testing.T) {
	e, radarr, _ := titleEnv(t, strings.ReplaceAll(movieInfo, "THE_MATRIX", "RIGHT_MOVIE_FINAL_CUT"), fakeProvider{rightMovie()})
	it := radarr.add(2, true)
	old := radarr.hasFile(t, it, "Right.Movie.BluRay.mkv", "Bluray-1080p", 5000)
	radarr.set(func() {
		radarr.list(int(num(it["id"])))
		radarr.editions = map[int]string{radarr.ids[old]: "Theatrical"}
	})
	e.run(t)
	e.drv.insert("fp-cut", "RIGHT_MOVIE_FINAL_CUT")
	j := e.done(t)
	if o := j.Outputs[0]; !o.held() || o.Library[0].Edition != "Theatrical" || !strings.Contains(o.Import, "Theatrical, Bluray-1080p") || !exists(old) {
		t.Fatalf("outputs %+v", j.Outputs)
	}
	if got, err := e.replace(context.Background(), j.ID); err != nil || got.Outputs[0].Import != "imported" || exists(old) {
		t.Fatalf("replace: %+v, %v", got.Outputs, err)
	}
	if files := names(t, radarr, 2); !slices.Equal(files, []string{"Right Movie (2001) {edition-Final Cut}.mkv"}) {
		t.Fatalf("files %q", files)
	}
}

func TestFindEdition(t *testing.T) {
	feature := &makemkv.Title{ID: 1, Duration: 117 * time.Minute}
	labels, _ := json.Marshal([]TitleLabel{{TitleID: 1, Kind: LabelMain, Name: "Workprint"}})
	for name, c := range map[string]struct {
		others  []time.Duration
		title   string
		pick    string
		label   string
		catalog *CatalogDisc
		said    *store.DiscMatch
		want    string
	}{
		"label":                {label: "MOVIE_FINAL_CUT", want: "Final Cut"},
		"catalogue title":      {label: "MOVIE_FINAL_CUT", pick: "Workprint", want: "Workprint"},
		"catalogue disc":       {label: "MOVIE", catalog: &CatalogDisc{Name: "The Final Cut Blu-ray"}, want: "Final Cut"},
		"same cut twice":       {label: "MOVIE_FINAL_CUT", others: []time.Duration{117 * time.Minute}, want: "Final Cut"},
		"a longer cut":         {label: "MOVIE_EXTENDED", others: []time.Duration{140 * time.Minute}},
		"said to have none":    {label: "MOVIE_FINAL_CUT", said: &store.DiscMatch{Editions: map[int]string{1: ""}}},
		"confirmed before":     {label: "MOVIE_FINAL_CUT", said: &store.DiscMatch{}, want: "Final Cut"},
		"labelled before":      {label: "MOVIE", said: &store.DiscMatch{Labels: labels}, want: "Workprint"},
		"movie called like it": {label: "MOVIE_FINAL_CUT", title: "Final Cut"},
	} {
		disc := &makemkv.Disc{Titles: []*makemkv.Title{feature}}
		for i, d := range c.others {
			disc.Titles = append(disc.Titles, &makemkv.Title{ID: 2 + i, Duration: d})
		}
		sel := &selector.Selection{Picks: []selector.Pick{{Title: feature, Edition: c.pick}, {Title: &makemkv.Title{ID: 9}, Extra: "Trailers"}}}
		title := c.title
		if title == "" {
			title = "Movie"
		}
		findEdition(disc, &metadata.Identity{Kind: metadata.KindMovie, Title: title}, sel, metadata.ParseLabel(c.label), c.catalog, c.said)
		if got := sel.Picks[0].Edition; got != c.want {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// The name says the edition where Radarr is not asked too.
func TestEditionInFileName(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{rightMovie()})
	s := Job{Identity: rightMovie()}
	pick := selector.Pick{Title: &makemkv.Title{}, Edition: "Final Cut: 25/50 {x}"}
	name := func(tmpl string) string {
		cfg := *e.cfg
		cfg.Output.MovieTemplate = tmpl
		p, err := destPath(&cfg, e.m.rt.Load(), s, pick, ".mkv", true)
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Base(p)
	}
	if got := name("{title} ({year})/{title} ({year}).mkv"); got != "Right Movie (2001) {edition-Final Cut - 25-50 x}.mkv" {
		t.Error(got)
	}
	if got := name("{title} - {edition}.mkv"); got != "Right Movie - Final Cut - 25-50 x.mkv" {
		t.Error(got)
	}
	s.Identity.Title = strings.Repeat("é", 150)
	if got := name("{title}.mkv"); !strings.HasSuffix(got, "é {edition-Final Cut - 25-50 x}.mkv") || len(got) > 210 {
		t.Error(got)
	}
	pick.Edition = ""
	s.Identity.Title = "Right Movie"
	if got := name("{title} - {edition}.mkv"); got != "Right Movie.mkv" {
		t.Error(got)
	}
}

// What a person labels a movie with is its edition.
func TestLabelledEdition(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{rightMovie()})
	disc := &makemkv.Disc{Titles: []*makemkv.Title{{ID: 0, Duration: 2 * time.Hour}, {ID: 1, Duration: 3 * time.Hour}}}
	job := e.m.jobOf(Job{ID: "x", Fingerprint: "fp", Identity: rightMovie()})
	sel, err := e.m.applyLabels(job, disc, LabelDecision{Action: "rip", Labels: []TitleLabel{
		{TitleID: 0, Kind: LabelMain, Name: "Theatrical Cut", Rip: true}, {TitleID: 1, Kind: LabelMain, Name: "Final Cut", Rip: true}}})
	if err != nil || sel.Picks[0].Edition != "Theatrical Cut" || sel.Picks[1].Edition != "Final Cut" {
		t.Fatalf("%+v, %v", sel, err)
	}
	if dm, _ := e.st.DiscMatch("fp"); !reflect.DeepEqual(dm.Editions, map[int]string{0: "Theatrical Cut", 1: "Final Cut"}) {
		t.Fatalf("remembered %+v", dm)
	}
	guess := e.m.guessLabels(e.m.jobOf(Job{ID: "y"}), disc, &selector.Selection{Picks: []selector.Pick{{Title: disc.Titles[1], Edition: "Final Cut"}}})
	if guess[1].Name != "Final Cut" {
		t.Fatalf("offered %+v", guess)
	}
}

// The movie is found by a name with its edition in it, and comes first.
func TestLookupWithEdition(t *testing.T) {
	e, radarr, _ := titleEnv(t, movieInfo, metadata.NoneProvider{})
	radarr.catalog = append([]map[string]any{movie("Right Movie: The Final Cut", 2007, 3)}, radarr.catalog...)
	for _, q := range []string{"Right Movie: The Final Cut", "RIGHT_MOVIE_THE_FINAL_CUT"} {
		got, _, err := e.m.LookupAll(context.Background(), q)
		if err != nil || len(got) != 2 {
			t.Fatalf("%s: %+v, %v", q, got, err)
		}
		if !slices.ContainsFunc(got, func(r LookupResult) bool { return r.TMDBID == 2 }) {
			t.Fatalf("%s: %+v", q, got)
		}
	}
}

func TestSetupCheckNamesTheEditionToken(t *testing.T) {
	e, radarr, _ := titleEnv(t, movieInfo, metadata.NoneProvider{})
	for format, want := range map[string]string{
		"{Movie Title} ({Release Year})": "warn",
		"{Movie.Title}-{Release.Year}.{Quality.Title}-{Custom.Formats}-{edition-{Edition Tags}}": "ok",
		"{Movie Title} {Edition.Tags}": "ok",
	} {
		radarr.set(func() { radarr.format = format })
		if got := e.m.checkApp(context.Background(), "Radarr", e.m.rt.Load().radarr); got.State != want {
			t.Errorf("%s: %+v", format, got)
		}
	}
}
