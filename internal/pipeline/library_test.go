package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/arr"
	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/selector"
)

// What v0.25 recorded of a remux that Radarr took for a WEBDL.
const guessedWEB = "not imported: radarr matched none of the files: a.mkv (Not an upgrade for existing movie file. Existing quality: Remux-1080p. New Quality WEBDL-1080p.)"

// hasFile puts a file of some quality into a library, for a movie or series.
func (a *fakeApp) hasFile(t *testing.T, it map[string]any, name, quality string, size int) string {
	t.Helper()
	p := filepath.Join(it["path"].(string), name)
	write(t, p, size)
	a.set(func() {
		if a.quality == nil {
			a.quality = map[string]string{}
		}
		a.quality[p] = quality
	})
	return p
}

// bluray makes a record's titles 1080p ones of a Blu-ray, episodes of season
// 1 for a series.
func (e *env) bluray(t *testing.T, j Job, episodes ...int) {
	t.Helper()
	j.DiscType = "Blu-ray disc"
	j.Selection = &selector.Selection{}
	for i := range j.Outputs {
		p := selector.Pick{Title: &makemkv.Title{ID: i, Streams: []makemkv.Stream{{Type: "Video", VideoSize: "1920x1080"}}}}
		if i < len(episodes) {
			p.Season, p.Episode = 1, episodes[i]
		}
		if j.Outputs[i].Extra != "" {
			p.Extra = j.Outputs[i].Extra
		}
		j.Selection.Picks = append(j.Selection.Picks, p)
	}
	if err := e.st.AppendHistory(historyRecord(j)); err != nil {
		t.Fatal(err)
	}
}

// shown are the library files that a person sees in a disc's dialog.
func (e *env) shown(id string) []AppFile {
	var files []AppFile
	j, _ := e.m.Record(id)
	for _, o := range j.Outputs {
		if o.contested() {
			files = append(files, o.Library...)
		}
	}
	return files
}

func (e *env) keep(ctx context.Context, id string) (Job, error) {
	return e.m.KeepLibrary(ctx, id, e.shown(id))
}

func (e *env) replace(ctx context.Context, id string) (Job, error) {
	return e.m.ReplaceLibrary(ctx, id, e.shown(id))
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// A rip as good as the library's file is not imported in its place: Radarr
// would take it and delete the other. A person then has it replaced.
func TestLibraryFileNotReplacedUnasked(t *testing.T) {
	e, app := twoFilms(t)
	old := app.hasFile(t, app.add(2, true), "Right.Movie.Remux.mkv", "Remux-1080p", 5000)
	ctx := context.Background()
	e.run(t)
	e.insert(t, "fp-right", "RIGHT_MOVIE")
	j := e.waitHistory(t, titleIs("Right Movie"))
	o := j.Outputs[0]
	if j.Stage != StageDone || !onlyHeld(j) || o.Import != "not imported: already in library as Remux-1080p, 0.0 GB" || o.Quality != "Remux-1080p" ||
		len(o.Library) != 1 || o.Library[0].Path != old || o.Library[0].Size != 5000 || o.Library[0].Quality != "Remux-1080p" {
		t.Fatalf("stage %s, outputs %+v", j.Stage, j.Outputs)
	}
	if !reflect.DeepEqual(j.Warnings, []string{"already in library as Remux-1080p, 0.0 GB"}) {
		t.Fatalf("warnings = %q", j.Warnings)
	}
	if app.started() != 0 || !exists(old) || !exists(o.Path) {
		t.Fatalf("imports %d, library file %v, staged file %v", app.started(), exists(old), exists(o.Path))
	}
	if ev := e.m.doneEvent(e.m.jobOf(j)); !ev.ImportFailed || !ev.InLibrary {
		t.Fatalf("event = %+v", ev)
	}
	// Trying again asks again, and the check has nothing to find.
	if r, err := e.m.RetryImport(ctx, j.ID); err != nil || !onlyHeld(r) || app.started() != 0 {
		t.Fatalf("retried: %v %+v", err, r.Outputs)
	}
	e.check(t, ImportCheck{InLibrary: 1})
	if worthRetrying(j) {
		t.Fatal("tried again by itself, over and over")
	}

	r, err := e.replace(ctx, j.ID)
	if err != nil || importFailed(r) || len(r.Warnings) != 0 {
		t.Fatalf("replaced: %v %+v %q", err, r.Outputs, r.Warnings)
	}
	o = r.Outputs[0]
	if o.Import != "imported" || o.Replace || len(o.Library) != 1 || o.Library[0].Size != 5000 {
		t.Fatalf("output = %+v", o)
	}
	if exists(old) || exists(o.Path) || app.started() != 1 {
		t.Fatalf("library file %v, staged file %v", exists(old), exists(o.Path))
	}
	if lines, _ := progressLines(r); len(lines) != 1 || !strings.Contains(lines[0], "imported, replaced Remux-1080p") {
		t.Fatalf("lines = %q", lines)
	}
	if _, err := e.replace(ctx, j.ID); !errors.Is(err, errNotFailed) {
		t.Fatalf("again: %v", err)
	}
}

// A better rip goes in as before, and the disc says what it replaced.
func TestBetterRipReplacesLibraryFile(t *testing.T) {
	e, app := twoFilms(t)
	old := app.hasFile(t, app.add(2, true), "Right.Movie.BluRay.mkv", "Bluray-1080p", 5000)
	e.run(t)
	e.insert(t, "fp-right", "RIGHT_MOVIE")
	j := e.waitHistory(t, titleIs("Right Movie"))
	if live := e.m.recentJob(j.ID); live != nil {
		j = live.Snapshot() // with its log
	}
	if o := j.Outputs[0]; importFailed(j) || len(j.Warnings) != 0 || len(o.Library) != 1 || o.Library[0].Quality != "Bluray-1080p" || exists(old) {
		t.Fatalf("outputs = %+v, warnings %q", j.Outputs, j.Warnings)
	}
	logged := false
	for _, l := range j.Log {
		logged = logged || strings.HasPrefix(l.Message, "radarr replaced Bluray-1080p")
	}
	if !logged {
		t.Fatalf("log = %+v", j.Log)
	}
}

// Keeping the library's file deletes the rip, once Radarr is seen to have its
// own, and brings the disc's extras to the movie.
func TestKeepLibraryFile(t *testing.T) {
	e, app := twoFilms(t)
	ctx := context.Background()
	it := app.add(1, true)
	lib := app.hasFile(t, it, "Wrong.Movie.Remux.mkv", "Remux-1080p", 5000)
	j := e.failed(t, "film", film("Wrong Movie", 2000, 1), guessedWEB, "Wrong Movie (2000)/a.mkv", 1000, "_extras/film/Making Of.mkv", 50)
	j.Outputs[1].Extra, j.Outputs[1].Import = "Featurettes", ""
	e.bluray(t, j)
	if _, err := e.keep(ctx, "film"); !errors.Is(err, errNothingHeld) {
		t.Fatalf("before it was held: %v", err)
	}
	r, err := e.m.RetryImport(ctx, "film")
	if err != nil || !onlyHeld(r) || r.Outputs[0].Quality != "Remux-1080p" || !exists(r.Outputs[1].Path) {
		t.Fatalf("held: %v %+v", err, r.Outputs)
	}
	staged := r.Outputs[0].Path

	// Nothing is deleted unless the library's file is there.
	refused := func(what, want string) {
		t.Helper()
		if r, err := e.keep(ctx, "film"); err == nil || !strings.Contains(err.Error(), want) || !exists(staged) {
			t.Fatalf("%s: %v %+v", what, err, r.Outputs)
		}
		if got, _ := e.m.Record("film"); !onlyHeld(got) {
			t.Fatalf("%s: %+v", what, got.Outputs)
		}
	}
	app.set(func() { app.down = true })
	refused("Radarr away", "http 503")
	app.set(func() { app.down = false })
	away := filepath.Join(t.TempDir(), "away.mkv")
	if err := os.Rename(lib, away); err != nil {
		t.Fatal(err)
	}
	app.set(func() {
		app.ghosts = map[int][]map[string]any{1: {{"id": r.Outputs[0].Library[0].ID, "path": lib, "size": 5000}}}
	})
	refused("listed, not on disk", "library no longer has Remux-1080p, 0.0 GB, nothing deleted")
	app.set(func() { app.ghosts = nil })
	if err := os.Rename(away, lib); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, make([]byte, 7), 0o644); err != nil {
		t.Fatal(err)
	}
	refused("another rip by now", "another file by now")
	write(t, staged, 1000)

	r, err = e.keep(ctx, "film")
	if err != nil || r.Outputs[0].Import != libraryKept || importFailed(r) || len(r.Warnings) != 0 || r.Elapsed != j.Elapsed {
		t.Fatalf("kept: %v %+v %q", err, r.Outputs, r.Warnings)
	}
	if exists(staged) || exists(filepath.Dir(staged)) || !exists(lib) || app.started() != 0 {
		t.Fatalf("staged %v, library %v, imports %d", exists(staged), exists(lib), app.started())
	}
	if !exists(filepath.Join(it["path"].(string), "Featurettes", "Making Of.mkv")) {
		t.Fatalf("extras: %+v", r.Outputs[1])
	}
	got, _ := e.m.Record("film")
	if !reflect.DeepEqual(got.Outputs, r.Outputs) {
		t.Fatalf("record = %+v", got.Outputs)
	}
	// It is over: nothing to try, look for, delete or correct.
	if _, err := e.m.RetryImport(ctx, "film"); !errors.Is(err, errNotFailed) {
		t.Fatalf("retry: %v", err)
	}
	if _, err := e.keep(ctx, "film"); !errors.Is(err, errNothingHeld) {
		t.Fatalf("again: %v", err)
	}
	e.check(t, ImportCheck{})
	if s := e.staged(); s != (StagedCopies{}) {
		t.Fatalf("staged = %+v", s)
	}
	if err := e.m.titleProblem(got); err == nil {
		t.Fatal("its title can be corrected without its file")
	}
	if _, _, _, err := e.m.rippedFile("film", 0); err == nil || !strings.Contains(err.Error(), "library file kept") {
		t.Fatalf("preview: %v", err)
	}
	if st := e.m.Stats(); st.Imported != 0 || st.Titles != 2 {
		t.Fatalf("stats = %+v", st)
	}
}

// Imports that failed because a remux was taken for a WEBDL are tried again
// by themselves, once: some go in, the others wait for a person.
func TestMisjudgedImportsTriedAgain(t *testing.T) {
	e, app := twoFilms(t)
	better := app.hasFile(t, app.add(1, true), "web.mkv", "Bluray-1080p", 5000)
	equal := app.hasFile(t, app.add(2, true), "remux.mkv", "Remux-1080p", 6000)
	e.bluray(t, e.failed(t, "better", film("Wrong Movie", 2000, 1), guessedWEB, "Wrong Movie (2000)/a.mkv", 1000))
	e.bluray(t, e.failed(t, "equal", film("Right Movie", 2001, 2), guessedWEB, "Right Movie (2001)/a.mkv", 2000))
	tried := map[string]int{}
	for range 3 {
		e.m.retryFailedImports(context.Background(), arr.Radarr, tried, time.Now().Add(24*time.Hour))
	}
	if got, _ := e.m.Record("better"); got.Outputs[0].Import != "imported" || exists(better) {
		t.Fatalf("better: %+v", got.Outputs)
	}
	if got, _ := e.m.Record("equal"); !onlyHeld(got) || !exists(equal) || !exists(got.Outputs[0].Path) || strings.Contains(strings.Join(got.Warnings, " "), "WEBDL") {
		t.Fatalf("equal: %+v %q", got.Outputs, got.Warnings)
	}
	if !reflect.DeepEqual(tried, map[string]int{"better": 1, "equal": 1}) || app.started() != 1 {
		t.Fatalf("tried %v, %d imports", tried, app.started())
	}
}

// A choice outlasts an app that is away and a restart.
func TestReplaceCarriesOn(t *testing.T) {
	for name, again := range map[string]func(*env) error{
		"in the background": func(e *env) error {
			e.m.retryFailedImports(context.Background(), arr.Radarr, map[string]int{}, time.Now().Add(24*time.Hour))
			return nil
		},
		"chosen again": func(e *env) error { _, err := e.replace(context.Background(), "film"); return err },
	} {
		t.Run(name, func(t *testing.T) { replaceCarriesOn(t, again) })
	}
}

func replaceCarriesOn(t *testing.T, again func(*env) error) {
	e, app := twoFilms(t)
	ctx := context.Background()
	lib := app.hasFile(t, app.add(1, true), "remux.mkv", "Remux-1080p", 5000)
	e.bluray(t, e.failed(t, "film", film("Wrong Movie", 2000, 1), guessedWEB, "Wrong Movie (2000)/a.mkv", 1000))
	if r, err := e.m.RetryImport(ctx, "film"); err != nil || !onlyHeld(r) {
		t.Fatalf("held: %v %+v", err, r.Outputs)
	}
	app.set(func() { app.down = true })
	r, err := e.replace(ctx, "film")
	if err != nil || !importFailed(r) || onlyHeld(r) || !worthRetrying(r) || !r.Outputs[0].Replace || !exists(lib) {
		t.Fatalf("Radarr away: %v %+v", err, r.Outputs)
	}
	app.set(func() { app.down = false })
	if err := again(e); err != nil {
		t.Fatal(err)
	}
	got, _ := e.m.Record("film")
	if o := got.Outputs[0]; o.Import != "imported" || o.Replace || len(o.Library) != 1 || exists(lib) {
		t.Fatalf("carried on: %+v", got.Outputs)
	}
}

// An import of a better rip that was cut short still says what it replaced.
func TestReplacedNamedAfterInterruption(t *testing.T) {
	e, app := twoFilms(t)
	app.hasFile(t, app.add(2, true), "Right.Movie.BluRay.mkv", "Bluray-1080p", 5000)
	app.set(func() { app.hold = true })
	stop := e.run(t)
	e.insert(t, "fp-right", "RIGHT_MOVIE")
	app.waitStarted(t, 1)
	stop()
	j := e.waitHistory(t, func(j Job) bool { return importFailed(j) })
	if o := j.Outputs[0]; !o.Replace || len(o.Library) != 1 || o.held() {
		t.Fatalf("interrupted: %+v", j.Outputs)
	}
	if _, err := e.keep(context.Background(), j.ID); err == nil || !strings.Contains(err.Error(), "is importing the rip") || !exists(j.Outputs[0].Path) {
		t.Fatalf("kept the library's file during the import: %v", err)
	}
	app.letGo()
	r, err := e.m.RetryImport(context.Background(), j.ID)
	if err != nil || app.started() != 1 {
		t.Fatalf("%v, %d imports", err, app.started())
	}
	if o := r.Outputs[0]; o.Import != "imported" || o.Replace || len(o.Library) != 1 || o.Library[0].Quality != "Bluray-1080p" {
		t.Fatalf("carried on: %+v", r.Outputs)
	}
}

// A person chose between the rip and one file. For another the choice is
// asked for again.
func TestReplaceOnlyTheFileShown(t *testing.T) {
	e, app := twoFilms(t)
	ctx := context.Background()
	it := app.add(1, true)
	first := app.hasFile(t, it, "first.mkv", "Remux-1080p", 5000)
	e.bluray(t, e.failed(t, "film", film("Wrong Movie", 2000, 1), guessedWEB, "Wrong Movie (2000)/a.mkv", 1000))
	if r, err := e.m.RetryImport(ctx, "film"); err != nil || !onlyHeld(r) {
		t.Fatalf("held: %v %+v", err, r.Outputs)
	}
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	second := app.hasFile(t, it, "second.mkv", "Remux-1080p", 6000)
	r, err := e.replace(ctx, "film")
	if err != nil || !onlyHeld(r) || r.Outputs[0].Library[0].Path != second || !exists(second) || app.started() != 0 {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
}

// Of a season's disc, only the episodes the library has wait for a person.
func TestHeldEpisodes(t *testing.T) {
	e, _, sonarr := titleEnv(t, movieInfo, fakeProvider{friendsTV()})
	e.set(t)
	ctx := context.Background()
	id := friendsTV()
	id.Season = 1
	it := sonarr.add(79168, true)
	lib := sonarr.hasFile(t, it, "Friends S01E01 Remux.mkv", "Bluray-1080p Remux", 5000)
	why := "not imported: sonarr matched none of the files: x (Not an upgrade for existing episode file(s). Existing quality: Bluray-1080p Remux. New Quality HDTV-1080p.)"
	e.bluray(t, e.failed(t, "disc", id, why, "Friends (1994)/Season 01/Friends - S01E01.mkv", 1000, "Friends (1994)/Season 01/Friends - S01E02.mkv", 2000), 1, 2)
	r, err := e.m.RetryImport(ctx, "disc")
	if err != nil || !r.Outputs[0].held() || r.Outputs[1].Import != "imported" || r.Outputs[1].Library != nil || !onlyHeld(r) {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
	if !reflect.DeepEqual(r.Warnings, []string{"radarr import: ManualImport did not finish within 10m0s", "already in library: S01E01"}) {
		t.Fatalf("warnings = %q", r.Warnings)
	}
	if clearable(r) {
		t.Fatal("a disc that is partly in can be cleared")
	}
	r, err = e.keep(ctx, "disc")
	if err != nil || r.Outputs[0].Import != libraryKept || r.Outputs[1].Import != "imported" || importFailed(r) || !exists(lib) || exists(r.Outputs[0].Path) {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
}

// What the library has of one title says nothing about another.
func TestHeldRipCorrectedToAnotherTitle(t *testing.T) {
	e, app := twoFilms(t)
	ctx := context.Background()
	lib := app.hasFile(t, app.add(1, true), "remux.mkv", "Remux-1080p", 5000)
	e.bluray(t, e.failed(t, "film", film("Wrong Movie", 2000, 1), guessedWEB, "Wrong Movie (2000)/a.mkv", 1000))
	if r, err := e.m.RetryImport(ctx, "film"); err != nil || !onlyHeld(r) {
		t.Fatalf("held: %v %+v", err, r.Outputs)
	}
	r, _, err := e.m.CorrectTitle(ctx, "film", ReviewEdit{Kind: "movie", Title: "Right Movie", Year: 2001, TMDBID: 2})
	if err != nil || r.Outputs[0].Import != "imported" || r.Outputs[0].Library != nil || !exists(lib) {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
	if raw, _ := json.Marshal(r.Outputs[0]); strings.Contains(string(raw), `"library":`) || strings.Contains(string(raw), `"quality":`) {
		t.Fatalf("record: %s", raw)
	}
}
