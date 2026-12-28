package pipeline

import (
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/notify"
	"github.com/sourcequality/media-ripper/internal/selector"
)

// season is a disc of Friends' first season that is not imported yet, with
// Sonarr as its app and the show in its library.
func season(t *testing.T, mode string, episodes ...string) (*env, *fakeApp, map[string]any, Job) {
	t.Helper()
	e, _, sonarr := titleEnv(t, movieInfo, fakeProvider{friendsTV()})
	e.cfg.Arr.Sonarr.ImportMode = mode
	e.set(t)
	id := friendsTV()
	id.Season = 1
	var files []any
	var numbers []int
	for i, code := range episodes {
		files = append(files, "Friends (1994)/Season 01/Friends - S01"+code+".mkv", 1000*(i+1))
		numbers = append(numbers, episodesIn("S01" + code)[0])
	}
	it := sonarr.add(79168, true)
	j := e.failed(t, "disc", id, "not imported: http 503", files...)
	e.bluray(t, j, numbers...)
	j, ok := e.m.Record("disc")
	if !ok {
		t.Fatal("no record")
	}
	return e, sonarr, it, j
}

// The library's file can become another one while a disc waits for a choice.
func TestKeepLibraryFileChangedSince(t *testing.T) {
	e, app := twoFilms(t)
	ctx := context.Background()
	it := app.add(1, true)
	lib := app.hasFile(t, it, "remux.mkv", "Remux-1080p", 5000)
	e.bluray(t, e.failed(t, "film", film("Wrong Movie", 2000, 1), guessedWEB, "Wrong Movie (2000)/a.mkv", 1000))
	r, err := e.m.RetryImport(ctx, "film")
	if err != nil || !onlyHeld(r) {
		t.Fatalf("held: %v %+v", err, r.Outputs)
	}
	staged := r.Outputs[0].Path
	refused := func(want string) Job {
		t.Helper()
		if _, err := e.m.KeepLibrary(ctx, "film"); err == nil || err.Error() != want || !exists(staged) {
			t.Fatalf("%v, want %q", err, want)
		}
		got, _ := e.m.Record("film")
		return got
	}

	// Overwritten in place: the app keeps its id.
	write(t, lib, 8000)
	app.set(func() { app.quality[lib] = "Remux-2160p" })
	if r, err := e.m.ReplaceLibrary(ctx, "film"); err != nil || !onlyHeld(r) || !exists(lib) || r.Outputs[0].Library[0].Size != 8000 {
		t.Fatalf("replaced a file that was not shown: %v %+v", err, r.Outputs)
	}
	write(t, lib, 9000)
	got := refused("Radarr has another file now, nothing deleted")
	if o := got.Outputs[0]; !o.held() || o.Library[0].Size != 9000 || o.Import != "not imported: Radarr already has Remux-2160p, 0.0 GB" {
		t.Fatalf("not shown the new one: %+v", o)
	}

	// Gone: the rip can go in.
	if err := os.Remove(lib); err != nil {
		t.Fatal(err)
	}
	got = refused("Radarr no longer has Remux-2160p, 0.0 GB, nothing deleted")
	if !importFailed(got) || onlyHeld(got) {
		t.Fatalf("no way on: %+v", got.Outputs)
	}
	r, err = e.m.RetryImport(ctx, "film")
	if err != nil || r.Outputs[0].Import != "imported" || r.Outputs[0].Library != nil {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
}

// cutMKV writes the first part of an MKV file of some size.
func cutMKV(t *testing.T, path string, size, has int) {
	t.Helper()
	head := append([]byte{0x1A, 0x45, 0xDF, 0xA3, 0x84, 1, 2, 3, 4, 0x18, 0x53, 0x80, 0x67, 0x01}, binary.BigEndian.AppendUint64(nil, uint64(size-21))[1:]...)
	if err := os.WriteFile(path, append(head, make([]byte, has-len(head))...), 0o644); err != nil {
		t.Fatal(err)
	}
}

// An import that was interrupted left the first part of the film.
func TestLibraryFileCutOff(t *testing.T) {
	e, app := twoFilms(t)
	ctx := context.Background()
	lib := app.hasFile(t, app.add(1, true), "Wrong Movie Remux-1080p.mkv", "Remux-1080p", 1)
	cutMKV(t, lib, 1000, 400)
	e.bluray(t, e.failed(t, "film", film("Wrong Movie", 2000, 1), guessedWEB, "Wrong Movie (2000)/a.mkv", 1000))
	r, err := e.m.RetryImport(ctx, "film")
	if err != nil || !onlyHeld(r) || !r.Outputs[0].Library[0].CutOff || r.Outputs[0].Import != "not imported: Radarr already has Remux-1080p, 0.0 GB, incomplete" {
		t.Fatalf("held: %v %+v", err, r.Outputs)
	}
	if _, err := e.m.KeepLibrary(ctx, "film"); err == nil || err.Error() != "Radarr's file is incomplete, nothing deleted" || !exists(r.Outputs[0].Path) {
		t.Fatalf("kept: %v", err)
	}
	r, err = e.m.ReplaceLibrary(ctx, "film")
	if err != nil || r.Outputs[0].Import != "imported" || exists(lib) || !r.Outputs[0].Library[0].CutOff {
		t.Fatalf("replaced: %v %+v", err, r.Outputs)
	}
}

// Radarr was stopped in the middle of an import. The next one fails on the
// file that this left, which is listed only from then on.
func TestCutOffFileInTheWay(t *testing.T) {
	e, app := twoFilms(t)
	ctx := context.Background()
	lib := filepath.Join(app.add(1, true)["path"].(string), "Wrong Movie Remux-1080p.mkv")
	if err := os.MkdirAll(filepath.Dir(lib), 0o755); err != nil {
		t.Fatal(err)
	}
	e.bluray(t, e.failed(t, "film", film("Wrong Movie", 2000, 1), "not imported: http 503", "Wrong Movie (2000)/a.mkv", 1000))
	try := func(imports int, listed func()) Job {
		t.Helper()
		app.set(func() { app.refuses = "a.mkv" })
		done := make(chan Job, 1)
		go func() {
			r, err := e.m.RetryImport(ctx, "film")
			if err != nil {
				t.Error(err)
			}
			done <- r
		}()
		app.waitStarted(t, imports)
		listed()
		return <-done
	}
	if r := try(1, func() {}); onlyHeld(r) || r.Outputs[0].Import != "not imported: imported 0 of 1 files, rejected: a.mkv" {
		t.Fatalf("nothing in the way: %+v", r.Outputs)
	}
	r := try(2, func() {
		cutMKV(t, lib, 1000, 400)
		app.set(func() { app.quality = map[string]string{lib: "Remux-1080p"} })
	})
	if o := r.Outputs[0]; !onlyHeld(r) || !o.Library[0].CutOff || o.Quality != "Remux-1080p" || !exists(o.Path) ||
		!reflect.DeepEqual(r.Warnings, []string{"radarr already has Remux-1080p, 0.0 GB, incomplete"}) {
		t.Fatalf("%+v %q", r.Outputs, r.Warnings)
	}
	app.set(func() { app.refuses = "" })
	if r, err := e.m.ReplaceLibrary(ctx, "film"); err != nil || r.Outputs[0].Import != "imported" || exists(lib) {
		t.Fatalf("replaced: %v %+v", err, r.Outputs)
	}

	// Listed later still: the next check finds it.
	e.failed(t, "film", film("Wrong Movie", 2000, 1), "not imported: imported 0 of 1 files, rejected: a.mkv", "Wrong Movie (2000)/a.mkv", 1000)
	if err := os.Remove(filepath.Join(filepath.Dir(lib), "a.mkv")); err != nil {
		t.Fatal(err)
	}
	cutMKV(t, lib, 1000, 400)
	if res, err := e.m.checkImports(ctx, false); err != nil || res != (ImportCheck{Missing: 1}) {
		t.Fatalf("%+v %v", res, err)
	}
	if got, _ := e.m.Record("film"); !onlyHeld(got) || !got.Outputs[0].Library[0].CutOff {
		t.Fatalf("%+v", got.Outputs)
	}
}

// The check of failed imports finds such files too, whatever the import
// failed for.
func TestCheckImportsFindsCutOffFile(t *testing.T) {
	e, app := twoFilms(t)
	ctx := context.Background()
	lib := app.hasFile(t, app.add(1, true), "Wrong Movie Remux-1080p.mkv", "Remux-1080p", 1)
	cutMKV(t, lib, 1000, 400)
	app.add(2, true)
	own := app.hasFile(t, app.item(2), "Right Movie.mkv", "Remux-1080p", 700)
	why := "not imported: rejected by radarr, see its log"
	j := e.failed(t, "film", film("Wrong Movie", 2000, 1), why, "Wrong Movie (2000)/a.mkv", 1000)
	e.bluray(t, j)
	e.bluray(t, e.failed(t, "other", film("Right Movie", 2001, 2), why, "Right Movie (2001)/b.mkv", 1000))
	app.set(func() {
		app.commands = []*fakeCommand{{id: 1, status: "started", files: []fakeImport{{Path: j.Outputs[0].Path}}}}
	})
	e.check(t, ImportCheck{Missing: 2})
	if got, _ := e.m.Record("film"); got.Outputs[0].Import != why {
		t.Fatalf("Radarr is still copying it: %q", got.Outputs[0].Import)
	}
	app.set(func() { app.commands = nil })
	e.check(t, ImportCheck{Missing: 2})
	if got, _ := e.m.Record("other"); got.Outputs[0].Import != why || !exists(own) {
		t.Fatalf("not cut off: %+v", got.Outputs)
	}
	got, _ := e.m.Record("film")
	o := got.Outputs[0]
	if !onlyHeld(got) || !o.Library[0].CutOff || o.Quality != "Remux-1080p" || o.Import != "not imported: Radarr already has Remux-1080p, 0.0 GB, incomplete" ||
		!reflect.DeepEqual(got.Warnings, []string{"radarr already has Remux-1080p, 0.0 GB, incomplete"}) || app.started() != 0 {
		t.Fatalf("%+v %q", got.Outputs, got.Warnings)
	}
	if _, err := e.m.KeepLibrary(ctx, "film"); err == nil || !exists(o.Path) {
		t.Fatalf("kept: %v", err)
	}
	r, err := e.m.ReplaceLibrary(ctx, "film")
	if err != nil || r.Outputs[0].Import != "imported" || exists(lib) {
		t.Fatalf("replaced: %v %+v", err, r.Outputs)
	}
}

// Earlier versions took some of them for imported. They show as soon as the
// staged copies are looked at.
func TestCheckImportsFindsCutOffFileOfImportedOne(t *testing.T) {
	e, app := twoFilms(t)
	ctx := context.Background()
	lib := app.hasFile(t, app.add(1, true), "Wrong Movie Remux-1080p.mkv", "Remux-1080p", 1)
	cutMKV(t, lib, 1000, 400)
	app.add(2, true)
	own := app.hasFile(t, app.item(2), "Right Movie x265.mkv", "Bluray-1080p", 700)
	e.bluray(t, e.failed(t, "cut", film("Wrong Movie", 2000, 1), "imported", "Wrong Movie (2000)/a.mkv", 1000))
	e.bluray(t, e.failed(t, "own", film("Right Movie", 2001, 2), "imported", "Right Movie (2001)/b.mkv", 1000))
	e.m.findStaged()
	if e.staged().Files != 2 {
		t.Fatalf("staged: %+v", e.staged())
	}
	e.check(t, ImportCheck{Missing: 1})
	if got, _ := e.m.Record("own"); got.Outputs[0].Import != "imported" || !exists(own) {
		t.Fatalf("a person's own file: %+v", got.Outputs)
	}
	got, _ := e.m.Record("cut")
	if !onlyHeld(got) || !got.Outputs[0].Library[0].CutOff || e.staged().Files != 1 {
		t.Fatalf("%+v, staged %+v", got.Outputs, e.staged())
	}
	e.check(t, ImportCheck{Missing: 1}) // the same again
	r, err := e.m.ReplaceLibrary(ctx, "cut")
	if err != nil || r.Outputs[0].Import != "imported" || exists(lib) || exists(r.Outputs[0].Path) {
		t.Fatalf("replaced: %v %+v", err, r.Outputs)
	}
	e.check(t, ImportCheck{})
}

// Radarr has a whole file on record, but only the first part of it on its
// disk. No staged file goes for that.
func TestStagedFileKeptForCutOffOne(t *testing.T) {
	e, app := twoFilms(t)
	ctx := context.Background()
	lib := app.hasFile(t, app.add(1, true), "Wrong Movie Remux-1080p.mkv", "Remux-1080p", 1)
	cutMKV(t, lib, 1000, 400)
	app.set(func() { app.listed = map[string]int64{lib: 1000} })
	id := film("Wrong Movie", 2000, 1)
	in := e.failed(t, "film", id, "imported", "Wrong Movie (2000)/a.mkv", 1000)
	staged := in.Outputs[0].Path
	e.m.findStaged()
	res, err := e.m.DeleteStaged(ctx)
	if err != nil || res.Files != 0 || res.Kept != 1 || res.Error != "a.mkv is not in Radarr" || !exists(staged) {
		t.Fatalf("deleted: %+v %v", res, err)
	}
	e.bluray(t, e.failed(t, "film", id, "not imported: http 503", "Wrong Movie (2000)/a.mkv", 1000))
	e.check(t, ImportCheck{Missing: 1})
	r, err := e.m.RetryImport(ctx, "film")
	if err != nil || !onlyHeld(r) || !r.Outputs[0].Library[0].CutOff || r.Outputs[0].Library[0].OnDisk != 400 || !exists(staged) {
		t.Fatalf("retried: %v %+v", err, r.Outputs)
	}
	if _, err := e.m.KeepLibrary(ctx, "film"); err == nil || !exists(staged) {
		t.Fatalf("kept: %v", err)
	}
	app.set(func() { app.listed = nil })
	if r, err = e.m.ReplaceLibrary(ctx, "film"); err != nil || !onlyHeld(r) { // Radarr read its folder again: another size
		t.Fatalf("replaced a file that was not shown: %v %+v", err, r.Outputs)
	}
	if r, err = e.m.ReplaceLibrary(ctx, "film"); err != nil || r.Outputs[0].Import != "imported" || exists(lib) {
		t.Fatalf("replaced: %v %+v", err, r.Outputs)
	}
}

// hang puts the library on a share that does not answer: opening a file there
// does not end. The app itself still sees its files.
func (e *env) hang(t *testing.T, app *fakeApp, lib string) (back func()) {
	t.Helper()
	was := libraryCheckWait
	libraryCheckWait = 50 * time.Millisecond
	away := t.TempDir()
	at := filepath.Join(away, strings.TrimPrefix(lib, app.root))
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(at, 0o644); err != nil {
		t.Fatal(err)
	}
	e.cfg.Arr.Radarr.PathMap = map[string]string{away: app.root}
	e.set(t)
	answer := func() {
		// Everyone who waits for the file gets an empty one.
		if f, err := os.OpenFile(at, os.O_RDWR, 0); err == nil {
			time.Sleep(20 * time.Millisecond)
			f.Close()
		}
	}
	t.Cleanup(func() { answer(); libraryCheckWait = was })
	return func() {
		answer()
		e.cfg.Arr.Radarr.PathMap = nil
		e.set(t)
	}
}

// Nothing is said of library files that can't be read as the share hangs, and
// nothing is deleted for them. The web UI stays up meanwhile.
func TestLibraryFileOnAHangingShare(t *testing.T) {
	e, app := twoFilms(t)
	ctx := context.Background()
	lib := app.hasFile(t, app.add(1, true), "Wrong Movie Remux-1080p.mkv", "Remux-1080p", 1)
	cutMKV(t, lib, 1000, 400)
	why := "not imported: rejected by radarr, see its log"
	e.bluray(t, e.failed(t, "film", film("Wrong Movie", 2000, 1), why, "Wrong Movie (2000)/a.mkv", 1000))
	e.bluray(t, e.failed(t, "in", film("Wrong Movie", 2000, 1), "imported", "Wrong Movie (2000)/b.mkv", 1000))
	record := func(id string) Job {
		t.Helper()
		j, ok := e.m.Record(id)
		if !ok {
			t.Fatal("no record")
		}
		return j
	}
	film, in := record("film"), record("in")
	unchanged := func(what string) {
		t.Helper()
		for _, was := range []Job{film, in} {
			if now := record(was.ID); !reflect.DeepEqual(now.Outputs, was.Outputs) || !reflect.DeepEqual(now.Warnings, was.Warnings) || !exists(was.Outputs[0].Path) {
				t.Fatalf("%s: %+v %q", what, now.Outputs, now.Warnings)
			}
		}
	}

	back := e.hang(t, app, lib)
	libraryCheckWait = 500 * time.Millisecond
	checked := make(chan ImportCheck, 1)
	go func() {
		res, err := e.m.CheckImports(ctx)
		if err != nil {
			t.Error(err)
		}
		checked <- res
	}()
	webAnswers(t, e.m)
	if res := <-checked; res.Imported != 0 || res.Missing != 0 || res.Unknown == 0 || res.Error != "library folder is not responding" {
		t.Fatalf("checked: %+v", res)
	}
	libraryCheckWait = 50 * time.Millisecond
	unchanged("checked")

	// An import that Radarr refuses for the file waits for a person, who sees
	// that it could not be read.
	r, err := e.m.RetryImport(ctx, "film")
	if err != nil || !onlyHeld(r) || r.Outputs[0].Library[0].CutOff || !r.Outputs[0].Library[0].Unread || !exists(lib) {
		t.Fatalf("held: %v %+v", err, r.Outputs)
	}
	film = record("film")
	if _, err := e.m.KeepLibrary(ctx, "film"); err == nil || err.Error() != "library folder is not responding, nothing deleted" {
		t.Fatalf("kept: %v", err)
	}
	unchanged("kept")
	e.m.setStorage(StorageStatus{State: "unreachable"})
	if _, err := e.m.KeepLibrary(ctx, "film"); err == nil {
		t.Fatal("kept while the library is known to be away")
	}
	unchanged("kept while the library is known to be away")

	back()
	e.m.setStorage(StorageStatus{State: "ok"})
	if _, err := e.m.CheckImports(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"film", "in"} {
		if o := record(id).Outputs[0]; !o.held() || !o.Library[0].CutOff || o.Library[0].Unread || !exists(o.Path) {
			t.Fatalf("%s, share is back: %+v", id, o)
		}
	}
}

// A double episode is not given up for a file of one of its episodes.
func TestDoubleEpisodeHalfInLibrary(t *testing.T) {
	e, app, it, j := season(t, "move", "E01-E02", "E03")
	ctx := context.Background()
	j.Selection.Picks[0].EpisodeEnd = 2
	if err := e.st.AppendHistory(historyRecord(j)); err != nil {
		t.Fatal(err)
	}
	app.hasFile(t, it, "Friends S01E01 Remux.mkv", "Bluray-1080p Remux", 5000)
	app.hasFile(t, it, "Friends S01E03 Remux.mkv", "Bluray-1080p Remux", 6000)
	r, err := e.m.RetryImport(ctx, "disc")
	if err != nil || !onlyHeld(r) || !reflect.DeepEqual(r.Outputs[0].Lacks, []string{"S01E02"}) || r.Outputs[1].Lacks != nil ||
		r.Outputs[0].Import != "not imported: Sonarr already has Bluray-1080p Remux, 0.0 GB, but not S01E02" {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
	r, err = e.m.KeepLibrary(ctx, "disc")
	if err != nil || !r.Outputs[0].held() || !exists(r.Outputs[0].Path) || r.Outputs[1].Import != libraryKept || exists(r.Outputs[1].Path) {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
	if _, err = e.m.KeepLibrary(ctx, "disc"); err == nil || err.Error() != "Sonarr has no S01E02, nothing deleted" || !exists(r.Outputs[0].Path) {
		t.Fatalf("again: %v", err)
	}
	r, err = e.m.ReplaceLibrary(ctx, "disc")
	if err != nil || importFailed(r) || r.Outputs[0].Import != "imported" || r.Outputs[0].Lacks != nil {
		t.Fatalf("replaced: %v %+v", err, r.Outputs)
	}
}

// Two discs of one film, the better one first. The other is only judged once
// the library has it.
func TestTwoDiscsOfOneFilmAtOnce(t *testing.T) {
	e, app := twoFilms(t)
	ctx := context.Background()
	app.add(1, true)
	sized := func(j Job, size string) {
		j.DiscType = "Blu-ray disc"
		j.Selection = &selector.Selection{Picks: []selector.Pick{{Title: &makemkv.Title{Streams: []makemkv.Stream{{Type: "Video", VideoSize: size}}}}}}
		if err := e.st.AppendHistory(historyRecord(j)); err != nil {
			t.Fatal(err)
		}
	}
	id := film("Wrong Movie", 2000, 1)
	sized(e.failed(t, "uhd", id, "not imported: http 503", "Wrong Movie (2000)/uhd.mkv", 6000), "3840x2160")
	sized(e.failed(t, "bd", id, "not imported: http 503", "Wrong Movie (2000)/bd.mkv", 3000), "1920x1080")
	gate := make(chan struct{})
	app.set(func() { app.gate = gate })
	looks := func() (n int) { app.set(func() { n = app.looks }); return n }
	uhd, bd := make(chan Job, 1), make(chan Job, 1)
	retry := func(id string, to chan Job) {
		j, err := e.m.RetryImport(ctx, id)
		if err != nil {
			t.Error(err)
		}
		to <- j
	}
	go retry("uhd", uhd)
	eventually(t, "the first disc at Radarr", func() bool { return looks() == 1 })
	go retry("bd", bd)
	eventually(t, "the second disc at its import", func() bool { return len(e.m.Snapshot().Finishing) == 2 })
	time.Sleep(50 * time.Millisecond)
	n := looks()
	close(gate)
	if n != 1 {
		t.Error("both were judged by what the library had before")
	}
	if j := <-uhd; j.Outputs[0].Import != "imported" {
		t.Fatalf("uhd: %+v", j.Outputs)
	}
	if j := <-bd; !onlyHeld(j) || j.Outputs[0].Library[0].Quality != "Remux-2160p" || app.started() != 1 {
		t.Fatalf("bd: %+v", j.Outputs)
	}
}

// Sonarr takes the files for those of another show of the same name.
func TestImportForTheRightShow(t *testing.T) {
	e, _, _ := titleEnv(t, movieInfo, fakeProvider{friendsTV()})
	sonarr, url := newFakeApp(t, true, filepath.Join(e.out, "sonarr2"), series("House of Cards", 1990, 1), series("House of Cards", 2013, 2))
	e.cfg.Arr.Sonarr = config.ArrApp{Enabled: true, URL: url, APIKey: "k", RootFolder: sonarr.root, AddMissing: true, ImportMode: "move"}
	e.set(t)
	other := sonarr.hasFile(t, sonarr.add(1, true), "S01E01 uk.mkv", "Bluray-1080p", 5000)
	right := sonarr.add(2, true)
	id := &metadata.Identity{Kind: metadata.KindTV, Title: "House of Cards", Year: 2013, TVDBID: 2, Season: 1, Confidence: 1, Source: "tmdb"}
	e.bluray(t, e.failed(t, "disc", id, "not imported: http 503", "House of Cards (2013)/Season 01/House of Cards - S01E01.mkv", 1000), 1)
	r, err := e.m.RetryImport(context.Background(), "disc")
	if err != nil || r.Outputs[0].Import != "imported" || !exists(other) || !exists(filepath.Join(right["path"].(string), "House of Cards - S01E01.mkv")) {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
}

// What became of an episode since it was imported is a person's doing.
func TestImportedEpisodesLeftAlone(t *testing.T) {
	for _, mode := range []string{"copy", "move"} {
		t.Run(mode, func(t *testing.T) {
			e, app, it, _ := season(t, mode, "E01", "E02")
			ctx := context.Background()
			held := app.hasFile(t, it, "Friends S01E01 Remux.mkv", "Bluray-1080p Remux", 5000)
			r, err := e.m.RetryImport(ctx, "disc")
			if err != nil || !r.Outputs[0].held() || r.Outputs[1].Import != "imported" {
				t.Fatalf("%v %+v", err, r.Outputs)
			}
			if err := os.Remove(filepath.Join(it["path"].(string), "Friends - S01E02.mkv")); err != nil {
				t.Fatal(err)
			}
			own := app.hasFile(t, it, "Friends S01E02 x265.mkv", "Bluray-1080p", 700)
			r, err = e.m.ReplaceLibrary(ctx, "disc")
			if err != nil || importFailed(r) || r.Outputs[0].Import != "imported" || r.Outputs[1].Import != "imported" || exists(held) || !exists(own) {
				t.Fatalf("%v %+v, own file there: %v", err, r.Outputs, exists(own))
			}
		})
	}
}

// A file that fails does not take the choice from another one.
func TestHeldBesideFailedImport(t *testing.T) {
	e, app, it, _ := season(t, "move", "E01", "E02")
	ctx := context.Background()
	app.hasFile(t, it, "Friends S01E01 Remux.mkv", "Bluray-1080p Remux", 5000)
	app.set(func() { app.refuses = "S01E02" })
	r, err := e.m.RetryImport(ctx, "disc")
	if err != nil || r.Outputs[0].Import != "not imported: Sonarr already has Bluray-1080p Remux, 0.0 GB" || !r.Outputs[0].held() || r.Outputs[1].held() || !strings.Contains(r.Outputs[1].Import, "rejected: Friends - S01E02.mkv") || onlyHeld(r) {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
	r, err = e.m.KeepLibrary(ctx, "disc")
	if err != nil || r.Outputs[0].Import != libraryKept || !importFailed(r) || !exists(r.Outputs[1].Path) {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
	app.set(func() { app.refuses = "" })
	if r, err = e.m.RetryImport(ctx, "disc"); err != nil || importFailed(r) || r.Outputs[0].Import != libraryKept {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
}

// Extras that could not be placed when the library's file was kept follow on
// the next try.
func TestExtrasAfterLibraryFileKept(t *testing.T) {
	e, app := twoFilms(t)
	ctx := context.Background()
	it := app.add(1, true)
	app.hasFile(t, it, "remux.mkv", "Remux-1080p", 5000)
	j := e.failed(t, "film", film("Wrong Movie", 2000, 1), guessedWEB, "Wrong Movie (2000)/a.mkv", 1000, "_extras/film/Making Of.mkv", 50)
	j.Outputs[1].Extra, j.Outputs[1].Import = "Featurettes", ""
	e.bluray(t, j)
	if r, err := e.m.RetryImport(ctx, "film"); err != nil || !r.Outputs[0].held() {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
	blocked := filepath.Join(it["path"].(string), "Featurettes")
	if err := os.WriteFile(blocked, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	app.set(func() { app.quality[blocked] = "Remux-1080p" })
	r, err := e.m.ReplaceLibrary(ctx, "film") // two files by now: asked again
	if err != nil || !r.Outputs[0].held() || len(r.Outputs[0].Library) != 2 {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
	r, err = e.m.KeepLibrary(ctx, "film")
	if err != nil || r.Outputs[0].Import != libraryKept || !strings.HasPrefix(r.Outputs[1].Import, "not placed") {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	if r, err = e.m.RetryImport(ctx, "film"); err != nil || importFailed(r) || !exists(filepath.Join(blocked, "Making Of.mkv")) {
		t.Fatalf("%v %+v %q", err, r.Outputs, r.Warnings)
	}
}

// Radarr replaces its file and is then away when it is asked how it went, or
// it restarted and knows nothing of the import.
func TestReplacedNamedAfterAppWentAway(t *testing.T) {
	for _, restarted := range []bool{false, true} {
		e, app := twoFilms(t)
		ctx := context.Background()
		old := app.hasFile(t, app.add(1, true), "encode.mkv", "Bluray-1080p", 5000)
		e.bluray(t, e.failed(t, "film", film("Wrong Movie", 2000, 1), guessedWEB, "Wrong Movie (2000)/a.mkv", 1000))
		app.set(func() { app.away, app.hold = !restarted, restarted })
		if restarted {
			go func() {
				app.waitStarted(t, 1)
				app.set(func() {
					app.run(app.commands[0])
					app.commands[0].status, app.hold = "orphaned", false
				})
			}()
		} else {
			if r, err := e.m.RetryImport(ctx, "film"); err != nil || !importFailed(r) || exists(old) {
				t.Fatalf("%v %+v", err, r.Outputs)
			}
			app.set(func() { app.away, app.down = false, false })
		}
		r, err := e.m.RetryImport(ctx, "film")
		if o := r.Outputs[0]; err != nil || o.Import != "imported" || o.Replace || len(o.Library) != 1 || o.Library[0].Quality != "Bluray-1080p" || app.started() != 1 {
			t.Fatalf("restarted %v: %v %+v", restarted, err, r.Outputs)
		}
	}
}

// The titles of a disc differ: one in standard definition is not better than
// a file in high definition.
func TestQualityOfEachTitle(t *testing.T) {
	e, app, it, j := season(t, "move", "E01", "E02")
	j.Selection.Picks[1].Title.Streams[0].VideoSize = "720x480"
	if err := e.st.AppendHistory(historyRecord(j)); err != nil {
		t.Fatal(err)
	}
	app.hasFile(t, it, "Friends S01E01 WEB.mkv", "WEBDL-1080p", 5000)
	web := app.hasFile(t, it, "Friends S01E02 WEB.mkv", "WEBDL-1080p", 6000)
	r, err := e.m.RetryImport(context.Background(), "disc")
	if err != nil || r.Outputs[0].Import != "imported" || !r.Outputs[1].held() || r.Outputs[1].Quality != "Bluray-480p" || !exists(web) {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
}

// An imported movie does not take the place of another movie's file, also
// when that movie is typed in by name.
func TestMoveSparesTheOtherMoviesFile(t *testing.T) {
	e, app := twoFilms(t)
	wrong := app.add(1, false)
	right := app.hasFile(t, app.add(2, true), "Right.Movie.Remux.mkv", "Remux-1080p", 5000)
	mine := app.hasFile(t, wrong, "a.mkv", "Remux-1080p", 1000)
	e.bluray(t, e.failed(t, "film", film("Wrong Movie", 2000, 1), "imported", "Wrong Movie (2000)/a.mkv", 1000))
	for _, id := range []int{2, 0} {
		_, _, err := e.m.CorrectTitle(context.Background(), "film", ReviewEdit{Kind: "movie", Title: "Right Movie", Year: 2001, TMDBID: id})
		if err == nil || !strings.Contains(err.Error(), "Right Movie already has a file in Radarr") || !exists(right) || !exists(mine) || app.started() != 0 {
			t.Fatalf("id %d: %v", id, err)
		}
	}
}

// A person decides while the disc's notification is still being sent.
func TestKeepBeforeTheRecordIsWritten(t *testing.T) {
	e, app := twoFilms(t)
	app.hasFile(t, app.add(2, true), "Right.Movie.Remux.mkv", "Remux-1080p", 5000)
	told, answer := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if b, _ := io.ReadAll(r.Body); strings.Contains(string(b), `"import_failed":true`) {
			close(told)
			<-answer
		}
	}))
	defer srv.Close()
	e.m.deps.Notifier = &notify.Notifier{WebhookURL: srv.URL}
	e.set(t)
	e.run(t)
	e.insert(t, "fp-right", "RIGHT_MOVIE")
	select {
	case <-told:
	case <-time.After(20 * time.Second):
		t.Fatal("no notification")
	}
	r, err := e.m.KeepLibrary(context.Background(), e.m.Snapshot().Recent[0].ID)
	close(answer)
	if err != nil || r.Outputs[0].Import != libraryKept {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
	eventually(t, "both records", func() bool { h, _ := e.st.History(0); return len(h) >= 1 && !e.m.beingWorkedOn(r.ID) })
	time.Sleep(100 * time.Millisecond)
	recs, err := e.m.records()
	if err != nil || recs[0].Outputs[0].Import != libraryKept || importFailed(recs[0]) {
		t.Fatalf("%v %+v", err, recs[0].Outputs)
	}
}
