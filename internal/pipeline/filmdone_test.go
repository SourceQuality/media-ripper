package pipeline

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/store"
)

// notJoined rips both discs of a film that then can't be joined.
func notJoined(t *testing.T) (*env, *fakeApp, []Job) {
	t.Helper()
	d1, d2 := halfInfo("LONG_FILM_DISC_1", "1:40:00"), halfInfo("LONG_FILM_DISC_2", "1:47:00")
	e, radarr := filmEnv(t, d1, longFilm())
	t.Setenv("FAKE_JOIN_FAIL", "1")
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { _ = e.m.Run(ctx); close(stopped) }()
	t.Cleanup(func() { cancel(); <-stopped })
	a := e.rip(t, "fp-1", d1, "LONG_FILM_DISC_1")
	b := e.rip(t, "fp-2", d2, "LONG_FILM_DISC_2")
	if set := e.m.FilmSets()[0]; set.Error != "mkvmerge: The track cannot be appended" || set.InRadarr != nil {
		t.Fatalf("set = %+v", set)
	}
	return e, radarr, []Job{a, b}
}

// joinedElsewhere puts the whole film into Radarr, past Media Ripper.
func joinedElsewhere(t *testing.T, radarr *fakeApp, size int) string {
	t.Helper()
	p := filepath.Join(radarr.add(120, true)["path"].(string), "Long Film Remux-2160p.mkv")
	write(t, p, size)
	radarr.quality = map[string]string{p: "Remux-2160p"}
	return p
}

func (e *env) look(t *testing.T) *AppFile {
	t.Helper()
	if _, err := e.m.CheckImports(context.Background()); err != nil {
		t.Fatal(err)
	}
	return e.m.FilmSets()[0].InRadarr
}

// The film was joined by hand and imported in Radarr: that is offered, and the
// records then read as if it had been joined here.
func TestFilmJoinedElsewhere(t *testing.T) {
	e, radarr, discs := notJoined(t)
	if got := e.look(t); got != nil {
		t.Fatalf("Radarr has nothing, found %+v", got)
	}
	p := joinedElsewhere(t, radarr, 199000)
	if got := e.look(t); got == nil || got.Size != 199000 || got.Quality != "Remux-2160p" {
		t.Fatalf("in Radarr: %+v", got)
	}
	parts := e.m.FilmSets()[0].Folder
	done, err := e.m.MarkFilmDone(context.Background(), "tmdb-120")
	if err != nil || done.InRadarr == nil || done.Folder != parts {
		t.Fatalf("done = %+v, err %v", done, err)
	}
	if n := len(filesUnder(parts)); n != 2 {
		t.Fatalf("%d ripped discs left, want both", n)
	}
	if size(t, p) != 199000 || len(e.m.FilmSets()) != 0 {
		t.Fatalf("sets = %+v", e.m.FilmSets())
	}
	first, _ := e.m.Record(discs[0].ID)
	last, _ := e.m.Record(discs[1].ID)
	if first.Part.State != partJoined || first.Part.Marked || len(first.Outputs) != 0 {
		t.Fatalf("first disc: part=%+v outputs=%+v", first.Part, first.Outputs)
	}
	if last.Part.State != partJoined || len(last.Warnings) != 0 || len(last.Outputs) != 1 {
		t.Fatalf("last disc: part=%+v outputs=%+v warnings=%v", last.Part, last.Outputs, last.Warnings)
	}
	if o := last.Outputs[0]; o.Path != p || o.Size != 199000 || o.Import != "imported" || o.Duration != 207*time.Minute {
		t.Fatalf("film = %+v", o)
	}
	if s := e.m.Stats(); s.Titles != 1 || s.Imported != 1 {
		t.Fatalf("stats = %+v", s)
	}
	// The history says the same after a restart.
	recs, err := e.m.records()
	if err != nil || len(recs) != 2 || recs[0].Part.waiting() || recs[1].Part.waiting() {
		t.Fatalf("records = %+v, err %v", recs, err)
	}
	if _, err := e.m.MarkFilmDone(context.Background(), "tmdb-120"); err == nil {
		t.Fatal("done twice")
	}
}

// Another release, half of the film and a cut-off file are not the film.
func TestFilmNotInRadarr(t *testing.T) {
	for name, put := range map[string]func(t *testing.T, p string){
		"smaller": func(t *testing.T, p string) { write(t, p, 100000) },
		"larger":  func(t *testing.T, p string) { write(t, p, 300000) },
		"cut off": func(t *testing.T, p string) { cutMKV(t, p, 400000, 200000) },
	} {
		t.Run(name, func(t *testing.T) {
			e, radarr, _ := notJoined(t)
			put(t, filepath.Join(radarr.add(120, true)["path"].(string), "x.mkv"))
			if got := e.look(t); got != nil {
				t.Fatalf("taken for the film: %+v", got)
			}
		})
	}
}

// Radarr that does not answer changes nothing about what it had before, and
// does not keep a person from closing the film.
func TestFilmDoneWithoutRadarr(t *testing.T) {
	e, radarr, discs := notJoined(t)
	joinedElsewhere(t, radarr, 200000)
	if e.look(t) == nil {
		t.Fatal("not found in Radarr")
	}
	radarr.mu.Lock()
	radarr.down = true
	radarr.mu.Unlock()
	if e.look(t) == nil {
		t.Fatal("forgotten because Radarr was away")
	}
	// The discs' files are gone too, as after a cleanup by hand.
	if err := os.RemoveAll(filepath.Join(e.out, "_incoming", "_parts")); err != nil {
		t.Fatal(err)
	}
	done, err := e.m.MarkFilmDone(context.Background(), "tmdb-120")
	if err != nil || done != (FilmDone{}) {
		t.Fatalf("done = %+v, err %v", done, err)
	}
	for _, d := range discs {
		s, _ := e.m.Record(d.ID)
		if s.Part.State != partJoined || !s.Part.Marked || len(s.Outputs) != 0 || len(s.Warnings) != 0 {
			t.Fatalf("disc: part=%+v outputs=%+v warnings=%v", s.Part, s.Outputs, s.Warnings)
		}
	}
	here, err := e.m.rippedHere()
	if err != nil || len(here.films) != 1 || !here.films[0].discs[0].kept {
		t.Fatalf("not counted as ripped: %+v, err %v", here.films, err)
	}
}

// Removing the set leaves records of discs that wait for each other. They can
// still be closed.
func TestFilmDoneAfterRemove(t *testing.T) {
	e, radarr, discs := notJoined(t)
	joinedElsewhere(t, radarr, 200000)
	if _, err := e.m.ForgetFilmSet("tmdb-120"); err != nil {
		t.Fatal(err)
	}
	done, err := e.m.MarkFilmDone(context.Background(), "tmdb-120")
	if err != nil || done.InRadarr == nil {
		t.Fatalf("done = %+v, err %v", done, err)
	}
	last, _ := e.m.Record(discs[1].ID)
	if len(last.Outputs) != 1 || last.Outputs[0].Import != "imported" {
		t.Fatalf("outputs = %+v", last.Outputs)
	}
}

// Extras that waited in staging go next to the film, those of every disc.
func TestFilmDonePlacesExtras(t *testing.T) {
	e, app := twoFilms(t)
	id := film("Wrong Movie", 2000, 1)
	for i, n := range []string{"d1", "d2"} {
		j := e.failed(t, n, id, "", "_parts/tmdb-1/"+n+".mkv", 1000, "_extras/"+n+"/Making Of "+n+".mkv", 50)
		j.Outputs[1].Extra = "Featurettes"
		j.FinishedAt = j.FinishedAt.Add(time.Duration(i) * time.Minute)
		j.Part = &DiscPart{Number: i + 1, Total: 2, State: partWaiting, Set: "tmdb-1"}
		if err := e.st.AppendHistory(historyRecord(j)); err != nil {
			t.Fatal(err)
		}
	}
	dir := app.add(1, true)["path"].(string)
	write(t, filepath.Join(dir, "x.mkv"), 2000)
	if done, err := e.m.MarkFilmDone(context.Background(), "tmdb-1"); err != nil || done.InRadarr == nil {
		t.Fatalf("done = %+v, err %v", done, err)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "Featurettes", "Making Of d?.mkv")); len(m) != 2 {
		t.Fatalf("extras next to the movie: %v", m)
	}
	last, _ := e.m.Record("d2")
	if len(last.Outputs) != 3 || importFailed(last) || !strings.HasPrefix(last.Outputs[1].Path, dir) {
		t.Fatalf("outputs = %+v", last.Outputs)
	}
}

// Nothing is closed while a disc is worked on or joined.
func TestFilmDoneWhileBusy(t *testing.T) {
	e, _, discs := notJoined(t)
	release, err := e.m.claim(discs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.MarkFilmDone(context.Background(), "tmdb-120"); err == nil {
		t.Fatal("closed while a disc was in use")
	}
	release()
	e.m.claimJoin("tmdb-120")
	if _, err := e.m.MarkFilmDone(context.Background(), "tmdb-120"); err == nil {
		t.Fatal("closed while it was joined")
	}
	e.m.releaseJoin("tmdb-120")
	if s, _ := e.m.Record(discs[1].ID); !s.Part.waiting() || len(e.m.FilmSets()) != 1 {
		t.Fatalf("part=%+v", s.Part)
	}
}

// Errors that a version before stored with all of mkvmerge's output.
func TestStoredJoinErrorsAreShortened(t *testing.T) {
	e, _ := twoFilms(t)
	old := "mkvmerge: signal: terminated: Using the output module | Progress: 0%\rProgress: 1%"
	if _, err := e.st.UpdateFilmSet("tmdb-1", func(f *store.FilmSet) error { f.Error = old; return nil }); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"id":"a","stage":"done","later":[1],"warnings":["other","joining Film failed: ` + strings.ReplaceAll(old, "\r", `\r`) + `"]}`,
		`{"id":"b","stage":"done","warnings":["other"]}`,
	} {
		if err := e.st.AppendHistory(json.RawMessage(raw)); err != nil {
			t.Fatal(err)
		}
	}
	e.m.shortenOldErrors()
	if got := e.m.FilmSets()[0].Error; got != "mkvmerge stopped (signal: terminated)" {
		t.Fatalf("error = %q", got)
	}
	hist, err := e.st.History(0)
	if err != nil || len(hist) != 2 {
		t.Fatalf("history = %s, err %v", hist, err)
	}
	if got := string(hist[1]); got != `{"id":"a","later":[1],"stage":"done","warnings":["other","joining Film failed: mkvmerge stopped (signal: terminated)"]}` {
		t.Fatalf("record = %s", got)
	}
}
