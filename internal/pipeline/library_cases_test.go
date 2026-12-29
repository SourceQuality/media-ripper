package pipeline

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/arr"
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
		if _, err := e.keep(ctx, "film"); err == nil || err.Error() != want || !exists(staged) {
			t.Fatalf("%v, want %q", err, want)
		}
		got, _ := e.m.Record("film")
		return got
	}

	// Overwritten in place: the app keeps its id.
	write(t, lib, 8000)
	app.set(func() { app.quality[lib] = "Remux-2160p" })
	if r, err := e.replace(ctx, "film"); err != nil || !onlyHeld(r) || !exists(lib) || r.Outputs[0].Library[0].Size != 8000 {
		t.Fatalf("replaced a file that was not shown: %v %+v", err, r.Outputs)
	}
	write(t, lib, 9000)
	got := refused("library has another file now, nothing deleted")
	if o := got.Outputs[0]; !o.held() || o.Library[0].Size != 9000 || o.Import != "not imported: already in library as Remux-2160p, 0.0 GB" {
		t.Fatalf("not shown the new one: %+v", o)
	}

	// Gone: the rip can go in.
	if err := os.Remove(lib); err != nil {
		t.Fatal(err)
	}
	got = refused("library no longer has Remux-2160p, 0.0 GB, nothing deleted")
	if !importFailed(got) || onlyHeld(got) || len(got.Warnings) > 0 {
		t.Fatalf("no way on: %+v %q", got.Outputs, got.Warnings)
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
	if err != nil || !onlyHeld(r) || !r.Outputs[0].Library[0].CutOff || r.Outputs[0].Import != "not imported: already in library as Remux-1080p, 0.0 GB, incomplete" {
		t.Fatalf("held: %v %+v", err, r.Outputs)
	}
	refused := func(what string) {
		t.Helper()
		if _, err := e.keep(ctx, "film"); err == nil || err.Error() != "library file is incomplete, nothing deleted" || !exists(r.Outputs[0].Path) {
			t.Fatalf("%s, kept: %v", what, err)
		}
	}
	refused("cut off")

	// That is not forgotten while the file can't be read.
	e.cfg.Arr.Radarr.PathMap = map[string]string{filepath.Join(e.out, "nowhere"): app.root}
	e.set(t)
	if r, err := e.m.RetryImport(ctx, "film"); err != nil || !r.Outputs[0].Library[0].CutOff {
		t.Fatalf("held: %v %+v", err, r.Outputs)
	}
	refused("not to be read")
	e.cfg.Arr.Radarr.PathMap = nil
	e.set(t)

	for _, size := range []int64{0, 14} { // not even its header
		if err := os.Truncate(lib, size); err != nil {
			t.Fatal(err)
		}
		if r, err := e.m.RetryImport(ctx, "film"); err != nil || !onlyHeld(r) || !r.Outputs[0].Library[0].CutOff {
			t.Fatalf("%d bytes, held: %v %+v", size, err, r.Outputs)
		}
		refused("nothing in it")
	}
	r, err = e.replace(ctx, "film")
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
		!reflect.DeepEqual(r.Warnings, []string{"already in library as Remux-1080p, 0.0 GB, incomplete"}) {
		t.Fatalf("%+v %q", r.Outputs, r.Warnings)
	}
	app.set(func() { app.refuses = "" })
	if r, err := e.replace(ctx, "film"); err != nil || r.Outputs[0].Import != "imported" || exists(lib) {
		t.Fatalf("replaced: %v %+v", err, r.Outputs)
	}

	// Listed later still: the next check finds it.
	e.failed(t, "film", film("Wrong Movie", 2000, 1), "not imported: imported 0 of 1 files, rejected: a.mkv", "Wrong Movie (2000)/a.mkv", 1000)
	if err := os.Remove(filepath.Join(filepath.Dir(lib), "a.mkv")); err != nil {
		t.Fatal(err)
	}
	cutMKV(t, lib, 1000, 400)
	if res, err := e.m.checkImports(ctx, false); err != nil || res != (ImportCheck{Incomplete: 1}) {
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
	e.check(t, ImportCheck{Incomplete: 1, Missing: 1})
	if got, _ := e.m.Record("other"); got.Outputs[0].Import != why || !exists(own) {
		t.Fatalf("not cut off: %+v", got.Outputs)
	}
	got, _ := e.m.Record("film")
	o := got.Outputs[0]
	if !onlyHeld(got) || !o.Library[0].CutOff || o.Quality != "Remux-1080p" || o.Import != "not imported: already in library as Remux-1080p, 0.0 GB, incomplete" ||
		!reflect.DeepEqual(got.Warnings, []string{"already in library as Remux-1080p, 0.0 GB, incomplete"}) || app.started() != 0 {
		t.Fatalf("%+v %q", got.Outputs, got.Warnings)
	}
	if _, err := e.keep(ctx, "film"); err == nil || !exists(o.Path) {
		t.Fatalf("kept: %v", err)
	}
	r, err := e.replace(ctx, "film")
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
	app.set(func() { app.down = true })
	e.check(t, ImportCheck{Unknown: 2, Error: "radarr"})
	app.set(func() { app.down = false })
	e.check(t, ImportCheck{Incomplete: 1})
	if got, _ := e.m.Record("own"); got.Outputs[0].Import != "imported" || !exists(own) {
		t.Fatalf("a person's own file: %+v", got.Outputs)
	}
	got, _ := e.m.Record("cut")
	if !onlyHeld(got) || !got.Outputs[0].Library[0].CutOff || e.staged().Files != 1 {
		t.Fatalf("%+v, staged %+v", got.Outputs, e.staged())
	}
	e.check(t, ImportCheck{Incomplete: 1}) // the same again
	r, err := e.replace(ctx, "cut")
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
	e.check(t, ImportCheck{Incomplete: 1})
	r, err := e.m.RetryImport(ctx, "film")
	if err != nil || !onlyHeld(r) || !r.Outputs[0].Library[0].CutOff || r.Outputs[0].Library[0].OnDisk != 400 || !exists(staged) {
		t.Fatalf("retried: %v %+v", err, r.Outputs)
	}
	if _, err := e.keep(ctx, "film"); err == nil || !exists(staged) {
		t.Fatalf("kept: %v", err)
	}
	app.set(func() { app.listed = nil })
	if r, err = e.replace(ctx, "film"); err != nil || !onlyHeld(r) { // Radarr read its folder again: another size
		t.Fatalf("replaced a file that was not shown: %v %+v", err, r.Outputs)
	}
	if r, err = e.replace(ctx, "film"); err != nil || r.Outputs[0].Import != "imported" || exists(lib) {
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
	if _, err := e.keep(ctx, "film"); err == nil || err.Error() != "library folder is not responding, nothing deleted" {
		t.Fatalf("kept: %v", err)
	}
	unchanged("kept")

	back()
	// The check that runs by itself reads the file again.
	if res, err := e.m.checkImports(ctx, false); err != nil || res != (ImportCheck{Incomplete: 1}) {
		t.Fatalf("share is back: %+v %v", res, err)
	}
	e.check(t, ImportCheck{Incomplete: 2})
	for _, id := range []string{"film", "in"} {
		if o := record(id).Outputs[0]; !o.held() || !o.Library[0].CutOff || o.Library[0].Unread || !exists(o.Path) {
			t.Fatalf("%s, share is back: %+v", id, o)
		}
	}
}

// Where this machine does not see the library, a rip is not given up for a
// smaller file: it may be the first part of one.
func TestLibraryFileNotChecked(t *testing.T) {
	e, app := twoFilms(t)
	ctx := context.Background()
	lib := app.hasFile(t, app.add(1, true), "Wrong Movie Remux-1080p.mkv", "Remux-1080p", 1)
	cutMKV(t, lib, 1000, 400)
	see := func(yes bool) {
		e.cfg.Arr.Radarr.PathMap = map[string]string{filepath.Join(e.out, "nowhere"): app.root}
		if yes {
			e.cfg.Arr.Radarr.PathMap = nil
		}
		e.set(t)
	}
	see(false)
	e.bluray(t, e.failed(t, "film", film("Wrong Movie", 2000, 1), guessedWEB, "Wrong Movie (2000)/a.mkv", 1000))
	r, err := e.m.RetryImport(ctx, "film")
	if err != nil || !onlyHeld(r) || !r.Outputs[0].Library[0].Unread || r.Outputs[0].keepable() {
		t.Fatalf("held: %v %+v", err, r.Outputs)
	}
	staged := r.Outputs[0].Path
	missing := "library folder " + filepath.Join(e.out, "nowhere") + " not found, check Path mapping"
	e.check(t, ImportCheck{Unread: 1, Error: missing})
	if why := r.Outputs[0].Library[0].Why; why != missing {
		t.Fatalf("why: %q", why)
	}
	if _, err := e.keep(ctx, "film"); err == nil || err.Error() != "library file not checked: "+missing+", nothing deleted" || !exists(staged) {
		t.Fatalf("kept: %v", err)
	}

	// A whole one can stay as soon as it could be read.
	write(t, lib, 400)
	see(true)
	if res, err := e.m.checkImports(ctx, false); err != nil || res != (ImportCheck{InLibrary: 1}) {
		t.Fatalf("checked: %+v %v", res, err)
	}
	if got, _ := e.m.Record("film"); !onlyHeld(got) || got.Outputs[0].Library[0].Unread || !got.Outputs[0].keepable() {
		t.Fatalf("read by now: %+v", got.Outputs)
	}
	// It was readable when it was shown, and is not now.
	see(false)
	if _, err := e.keep(ctx, "film"); err == nil || !exists(staged) {
		t.Fatalf("kept: %v", err)
	}
	if got, _ := e.m.Record("film"); !got.Outputs[0].Library[0].Unread {
		t.Fatalf("not shown: %+v", got.Outputs)
	}
	see(true)
	e.check(t, ImportCheck{InLibrary: 1})
	if r, err := e.keep(ctx, "film"); err != nil || r.Outputs[0].Import != libraryKept || exists(staged) || !exists(lib) {
		t.Fatalf("kept: %v %+v", err, r.Outputs)
	}

	// A larger one can be cut off as well: it was larger still.
	see(false)
	other := app.hasFile(t, app.add(2, true), "Right Movie.mkv", "Remux-1080p", 1)
	cutMKV(t, other, 5000, 1000)
	e.bluray(t, e.failed(t, "other", film("Right Movie", 2001, 2), guessedWEB, "Right Movie (2001)/b.mkv", 900))
	r, err = e.m.RetryImport(ctx, "other")
	if err != nil || !r.Outputs[0].Library[0].Unread || r.Outputs[0].keepable() {
		t.Fatalf("held: %v %+v", err, r.Outputs)
	}
	if _, err := e.keep(ctx, "other"); err == nil || !exists(r.Outputs[0].Path) {
		t.Fatalf("kept: %v", err)
	}
	see(true)
	e.check(t, ImportCheck{Incomplete: 1})
}

// A file that is there and can't be read says why.
func TestLibraryFileNotReadable(t *testing.T) {
	e, app := twoFilms(t)
	lib := app.hasFile(t, app.add(1, true), "Wrong Movie Remux-1080p.mkv", "Remux-1080p", 1)
	if err := os.WriteFile(lib, make([]byte, 5000), 0o644); err != nil {
		t.Fatal(err)
	}
	e.bluray(t, e.failed(t, "film", film("Wrong Movie", 2000, 1), guessedWEB, "Wrong Movie (2000)/a.mkv", 1000))
	if r, err := e.m.RetryImport(context.Background(), "film"); err != nil || r.Outputs[0].Library[0].Why != "cannot read "+lib+": no MKV header" {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
}

// Without a path_map entry for the library, extras must not go to a folder of
// that name that is made here. They follow once the entry is there.
func TestExtrasWithoutPathMapping(t *testing.T) {
	e, app := twoFilms(t)
	ctx := context.Background()
	nowhere := filepath.Join(e.out, "nowhere")
	e.cfg.Arr.Radarr.PathMap = map[string]string{nowhere: app.root}
	e.set(t)
	dir := app.add(1, true)["path"].(string)
	j := e.failed(t, "film", film("Wrong Movie", 2000, 1), "not imported: http 503", "Wrong Movie (2000)/a.mkv", 1000, "_extras/film/Making Of.mkv", 50)
	j.Outputs[1].Extra, j.Outputs[1].Import = "Featurettes", ""
	e.bluray(t, j)
	r, err := e.m.RetryImport(ctx, "film")
	if err != nil || r.Outputs[0].Import != "imported" || r.Outputs[1].Import != "not placed: library folder "+nowhere+" not found, check Path mapping" || !exists(r.Outputs[1].Path) {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
	if exists(nowhere) {
		t.Fatal("made a library folder of its own")
	}
	e.cfg.Arr.Radarr.PathMap = nil
	e.set(t)
	if r, err = e.m.RetryImport(ctx, "film"); err != nil || importFailed(r) || len(r.Warnings) > 0 || !exists(filepath.Join(dir, "Featurettes", "Making Of.mkv")) {
		t.Fatalf("%v %+v %q", err, r.Outputs, r.Warnings)
	}
}

// Another try places what is left, and leaves the extras that are in the
// library alone.
func TestExtrasPlacedOnce(t *testing.T) {
	e, app := twoFilms(t)
	ctx := context.Background()
	dir := app.add(1, true)["path"].(string)
	j := e.failed(t, "film", film("Wrong Movie", 2000, 1), "not imported: http 503", "Wrong Movie (2000)/a.mkv", 1000, "_extras/film/Making Of.mkv", 50, "_extras/film/Trailer.mkv", 60)
	j.Outputs[1].Extra, j.Outputs[1].Import = "Featurettes", ""
	j.Outputs[2].Extra, j.Outputs[2].Import = "Trailers", ""
	e.bluray(t, j)
	e.cfg.Output.Overwrite = true
	e.set(t)
	inTheWay := filepath.Join(dir, "Trailers", "Trailer.mkv", "x")
	if err := os.MkdirAll(inTheWay, 0o755); err != nil {
		t.Fatal(err)
	}
	placed := filepath.Join(dir, "Featurettes", "Making Of.mkv")
	r, err := e.m.RetryImport(ctx, "film")
	if err != nil || r.Outputs[1].Path != placed || r.Outputs[1].Import != "" || !strings.HasPrefix(r.Outputs[2].Import, "not placed: ") {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
	root := e.cfg.Arr.Radarr.PathMap
	e.cfg.Arr.Radarr.PathMap = map[string]string{filepath.Join(e.out, "nowhere"): app.root}
	e.set(t)
	if r, err = e.m.RetryImport(ctx, "film"); err != nil || r.Outputs[1].Import != "" || !strings.HasPrefix(r.Outputs[2].Import, "not placed: library folder ") {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
	e.cfg.Arr.Radarr.PathMap, e.cfg.Output.Overwrite = root, false
	e.set(t)
	if err := os.RemoveAll(filepath.Dir(inTheWay)); err != nil {
		t.Fatal(err)
	}
	r, err = e.m.RetryImport(ctx, "film")
	if err != nil || importFailed(r) || len(r.Warnings) > 0 || r.Outputs[1].Path != placed || !exists(placed) || !exists(filepath.Dir(inTheWay)) {
		t.Fatalf("%v %+v %q", err, r.Outputs, r.Warnings)
	}
}

// The message names the path_map line that is missing, and Setup check warns
// before a rip needs it.
func TestMissingPathMapping(t *testing.T) {
	here := t.TempDir()
	for _, dir := range []string{"Rips/_incoming", "Rips/movies"} {
		if err := os.MkdirAll(filepath.Join(here, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	roots := `[{"path":"/none/media/Rips/movies/"},{"path":"/none/media/Rips/kids"}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/rootfolder"):
			_, _ = io.WriteString(w, roots)
		case strings.HasSuffix(r.URL.Path, "/system/status"):
			_, _ = io.WriteString(w, `{"appName":"Radarr","version":"7"}`)
		default:
			_, _ = io.WriteString(w, `[]`)
		}
	}))
	defer srv.Close()
	e, _ := twoFilms(t)
	e.cfg.Arr.Radarr.URL = srv.URL
	look := func(more ...string) SetupItem {
		e.cfg.Arr.Radarr.PathMap = map[string]string{filepath.Join(here, "Rips/_incoming"): "/none/media/Rips/_incoming"}
		for _, dir := range more {
			e.cfg.Arr.Radarr.PathMap[filepath.Join(here, "Rips", dir)] = "/none/media/Rips/" + dir
		}
		e.cfg.Arr.Radarr.AddMissing = false
		e.set(t)
		return e.m.checkApp(context.Background(), "Radarr", e.m.rt.Load().radarr)
	}
	movies := "library folder /none/media/Rips/movies not found, add Path mapping " + filepath.Join(here, "Rips/movies") + " = /none/media/Rips/movies"
	if got := look(); got.State != "warn" || got.Detail != movies+"; library folder /none/media/Rips/kids not found, check Path mapping" {
		t.Fatalf("%+v", got)
	}
	roots = `[{"path":"/none/media/Rips/movies/"}]`
	if got := look("movies"); got.State != "ok" {
		t.Fatalf("%+v", got)
	}
	roots = `[]`
	if got := look(); got.State != "ok" {
		t.Fatalf("%+v", got)
	}
}

// A choice counts only for the files that the dialog showed, also when the
// record names others since.
func TestChoiceFromAnOldDialog(t *testing.T) {
	e, app := twoFilms(t)
	ctx := context.Background()
	lib := app.hasFile(t, app.add(1, true), "remux.mkv", "Remux-1080p", 5000)
	e.bluray(t, e.failed(t, "film", film("Wrong Movie", 2000, 1), guessedWEB, "Wrong Movie (2000)/a.mkv", 1000))
	r, err := e.m.RetryImport(ctx, "film")
	if err != nil || !onlyHeld(r) {
		t.Fatalf("held: %v %+v", err, r.Outputs)
	}
	old, staged := e.shown("film"), r.Outputs[0].Path
	write(t, lib, 8000)
	if r, err := e.m.RetryImport(ctx, "film"); err != nil || r.Outputs[0].Library[0].Size != 8000 {
		t.Fatalf("held again: %v %+v", err, r.Outputs)
	}
	for what, shown := range map[string][]AppFile{"old": old, "none": nil} {
		if _, err := e.m.KeepLibrary(ctx, "film", shown); !errors.Is(err, errChoiceChanged) || !exists(staged) {
			t.Fatalf("%s, kept: %v", what, err)
		}
		if _, err := e.m.ReplaceLibrary(ctx, "film", shown); !errors.Is(err, errChoiceChanged) || !exists(lib) || app.started() != 0 {
			t.Fatalf("%s, replaced: %v", what, err)
		}
	}
	if got, _ := e.m.Record("film"); !onlyHeld(got) {
		t.Fatalf("%+v", got.Outputs)
	}
	if r, err := e.replace(ctx, "film"); err != nil || r.Outputs[0].Import != "imported" || exists(lib) {
		t.Fatalf("replaced: %v %+v", err, r.Outputs)
	}
}

// A rip that the dialog did not offer to delete stays, also when the library's
// file turns out to be whole by the time of the choice.
func TestKeepOnlyWhatWasOffered(t *testing.T) {
	for what, step := range map[string]func(t *testing.T, e *env){
		"not checked":   func(*testing.T, *env) {},
		"checked since": func(t *testing.T, e *env) { e.check(t, ImportCheck{InLibrary: 1}) },
		"incomplete":    nil,
	} {
		t.Run(what, func(t *testing.T) {
			e, app, it, _ := season(t, "copy", "E01", "E02")
			ctx := context.Background()
			lib := app.hasFile(t, it, "Friends S01E01 Remux.mkv", "Bluray-1080p Remux", 9000)
			app.hasFile(t, it, "Friends S01E02 Remux.mkv", "Bluray-1080p Remux", 5000)
			if step == nil {
				cutMKV(t, lib, 20000, 9000)
			} else if err := os.WriteFile(lib, make([]byte, 9000), 0o644); err != nil { // no header to go by
				t.Fatal(err)
			}
			r, err := e.m.RetryImport(ctx, "disc")
			if err != nil || !onlyHeld(r) || r.Outputs[0].keepable() || !r.Outputs[1].keepable() {
				t.Fatalf("held: %v %+v", err, r.Outputs)
			}
			dialog := e.shown("disc")
			if write(t, lib, 9000); step != nil {
				step(t, e)
			}
			if _, err := e.m.KeepLibrary(ctx, "disc", dialog); !errors.Is(err, errChoiceChanged) || !exists(r.Outputs[0].Path) || !exists(r.Outputs[1].Path) {
				t.Fatalf("kept: %v", err)
			}
			if got, _ := e.m.Record("disc"); !onlyHeld(got) || !got.Outputs[0].keepable() {
				t.Fatalf("not shown: %+v", got.Outputs)
			}
			if r, err := e.keep(ctx, "disc"); err != nil || r.Outputs[0].Import != libraryKept || r.Outputs[1].Import != libraryKept {
				t.Fatalf("chosen again: %v %+v", err, r.Outputs)
			}
		})
	}
}

// The check goes by what the library has now, not by what a disc waits for.
func TestCheckImportsAfterLibraryChanged(t *testing.T) {
	e, app := twoFilms(t)
	it := app.add(1, true)
	lib := app.hasFile(t, it, "remux.mkv", "Remux-1080p", 1)
	cutMKV(t, lib, 1000, 400)
	e.bluray(t, e.failed(t, "film", film("Wrong Movie", 2000, 1), guessedWEB, "Wrong Movie (2000)/a.mkv", 1000))
	e.check(t, ImportCheck{Incomplete: 1})
	if err := os.Remove(lib); err != nil {
		t.Fatal(err)
	}
	e.check(t, ImportCheck{Missing: 1})
	app.hasFile(t, it, "whole.mkv", "Remux-1080p", 9000)
	e.check(t, ImportCheck{InLibrary: 1})
	if got, _ := e.m.Record("film"); !onlyHeld(got) || got.Outputs[0].Library[0].Size != 9000 || !got.Outputs[0].keepable() || !reflect.DeepEqual(got.Warnings, []string{"already in library as Remux-1080p, 0.0 GB"}) {
		t.Fatalf("%+v %q", got.Outputs, got.Warnings)
	}
}

// A file that can't be read does not hide a cut-off one beside it.
func TestCutOffFileBesideUnreadable(t *testing.T) {
	e, app, it, j := season(t, "move", "E01", "E02")
	j.Outputs[0].Import, j.Outputs[1].Import = "not imported: disk full", "not imported: disk full"
	if err := e.st.AppendHistory(historyRecord(j)); err != nil {
		t.Fatal(err)
	}
	no := app.hasFile(t, it, "Friends S01E01 Remux.mkv", "Bluray-1080p Remux", 1)
	if err := os.WriteFile(no, make([]byte, 5000), 0o644); err != nil {
		t.Fatal(err)
	}
	app.set(func() { app.listed = map[string]int64{no: 900} })
	cutMKV(t, app.hasFile(t, it, "Friends S01E02 Remux.mkv", "Bluray-1080p Remux", 1), 2000, 400)
	e.check(t, ImportCheck{Incomplete: 1})
	if got, _ := e.m.Record("disc"); got.Outputs[0].held() || !got.Outputs[1].held() || !got.Outputs[1].Library[0].CutOff {
		t.Fatalf("%+v", got.Outputs)
	}
}

// One disc is one, however many staged copies are left of it.
func TestStagedCopiesCountedByDisc(t *testing.T) {
	e, app, _, j := season(t, "move", "E01", "E02", "E03")
	for i := range j.Outputs {
		j.Outputs[i].Import = "imported"
	}
	if err := e.st.AppendHistory(historyRecord(j)); err != nil {
		t.Fatal(err)
	}
	app.set(func() { app.down = true })
	e.check(t, ImportCheck{Unknown: 1, Error: "sonarr"})
}

// Many files do not each wait for a share that hangs.
func TestLibraryAskedOnceWhileItHangs(t *testing.T) {
	e, app := twoFilms(t)
	lib := app.hasFile(t, app.add(1, true), "a.mkv", "Remux-1080p", 1000)
	e.hang(t, app, lib)
	client := e.m.rt.Load().radarr
	looks := &libraryLooks{m: e.m}
	files := []arr.File{{ID: 1, Path: lib, Size: 1000}, {ID: 2, Path: lib, Size: 1000}}
	if got, err := looks.at(client, arr.Item{}, files); !errors.Is(err, errLibraryAway) || !got[0].Unread || !got[1].Unread {
		t.Fatalf("%+v %v", got, err)
	}
	libraryCheckWait = time.Hour
	answers(t, "a library that is away", func() {
		if got, err := looks.at(client, arr.Item{}, files); !errors.Is(err, errLibraryAway) || !got[0].Unread {
			t.Errorf("%+v %v", got, err)
		}
	})
}

// An app on Windows may spell the staging folder in another case. Its file is
// the staged one all the same.
func TestStagingFolderSpelledOtherwise(t *testing.T) {
	e, _ := twoFilms(t)
	client := &arr.Client{Kind: arr.Radarr, Cfg: config.ArrApp{PathMap: map[string]string{e.out: `D:\Media`}}}
	staged := Output{Path: filepath.Join(e.out, "_incoming", "Film", "a.mkv")}
	for path, want := range map[string]bool{
		`D:\Media\_incoming\Film\a.mkv`:  true,
		`d:\media\_INCOMING\film\b.mkv`:  true,
		`D:\Media\_incoming2\Film\a.mkv`: false,
		`D:\Media\Movies\Film\a.mkv`:     false,
	} {
		if got := e.m.inStaging(client, arr.File{Path: path}, staged); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
	if !samePath(client, `d:\media\_INCOMING\film\A.mkv`, staged.Path) {
		t.Error("not the same file")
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
		r.Outputs[0].Import != "not imported: already in library as Bluray-1080p Remux, 0.0 GB, but not S01E02" {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
	r, err = e.keep(ctx, "disc")
	if err != nil || !r.Outputs[0].held() || !exists(r.Outputs[0].Path) || r.Outputs[1].Import != libraryKept || exists(r.Outputs[1].Path) {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
	if !slices.Contains(r.Warnings, "already in library: S01E01") {
		t.Fatalf("warnings = %q", r.Warnings)
	}
	if _, err = e.keep(ctx, "disc"); err == nil || err.Error() != "library has no S01E02, nothing deleted" || !exists(r.Outputs[0].Path) {
		t.Fatalf("again: %v", err)
	}
	r, err = e.replace(ctx, "disc")
	if err != nil || importFailed(r) || r.Outputs[0].Import != "imported" || r.Outputs[0].Lacks != nil {
		t.Fatalf("replaced: %v %+v", err, r.Outputs)
	}
}

// One that the library has whole can stay there.
func TestDoubleEpisodeInLibrary(t *testing.T) {
	e, app, it, j := season(t, "move", "E01-E02")
	ctx := context.Background()
	j.Selection.Picks[0].EpisodeEnd = 2
	if err := e.st.AppendHistory(historyRecord(j)); err != nil {
		t.Fatal(err)
	}
	lib := app.hasFile(t, it, "Friends S01E01-E02 Remux.mkv", "Bluray-1080p Remux", 5000)
	if r, err := e.m.RetryImport(ctx, "disc"); err != nil || !onlyHeld(r) || r.Outputs[0].Lacks != nil {
		t.Fatalf("held: %v %+v", err, r.Outputs)
	}
	if r, err := e.keep(ctx, "disc"); err != nil || r.Outputs[0].Import != libraryKept || exists(r.Outputs[0].Path) || !exists(lib) {
		t.Fatalf("kept: %v %+v", err, r.Outputs)
	}
}

// Radarr was stopped in the middle of an import that nobody waited for any
// more. One check finds what is left of it, and says what became of the rest.
func TestCheckImportsAfterAppStopped(t *testing.T) {
	e, app, it, j := season(t, "move", "E01", "E02", "E03", "E04")
	still := "not imported: sonarr: still importing after 10m0s"
	j.Outputs[0].Import, j.Outputs[1].Import, j.Outputs[2].Import, j.Outputs[3].Import = still, still, "not imported: disk full", "not imported: http 503"
	j.Warnings = []string{"sonarr import failed: disk full", "4K disc"}
	if err := e.st.AppendHistory(historyRecord(j)); err != nil {
		t.Fatal(err)
	}
	cutMKV(t, app.hasFile(t, it, "Friends S01E01 Remux.mkv", "Bluray-1080p Remux", 1), 1000, 400)
	e.check(t, ImportCheck{Incomplete: 1})
	got, _ := e.m.Record("disc")
	if o := got.Outputs[0]; !o.held() || !o.Library[0].CutOff || o.Import != "not imported: already in library as Bluray-1080p Remux, 0.0 GB, incomplete" {
		t.Fatalf("%+v", got.Outputs)
	}
	if o := got.Outputs[1]; o.held() || o.Import != "not imported: sonarr: restarted during the import" {
		t.Fatalf("%+v", got.Outputs)
	}
	if !reflect.DeepEqual(got.Warnings, []string{"4K disc", "sonarr import failed: sonarr: restarted during the import", "already in library: S01E01"}) {
		t.Fatalf("warnings = %q", got.Warnings)
	}
}

// Finding a cut-off file does not hide why another one failed.
func TestCutOffFileBesideFailedImport(t *testing.T) {
	e, app, it, j := season(t, "move", "E01", "E02")
	j.Outputs[0].Import, j.Outputs[1].Import = "not imported: disk full", "not imported: disk full"
	j.Warnings = []string{"sonarr import failed: disk full"}
	if err := e.st.AppendHistory(historyRecord(j)); err != nil {
		t.Fatal(err)
	}
	cutMKV(t, app.hasFile(t, it, "Friends S01E01 Remux.mkv", "Bluray-1080p Remux", 1), 1000, 400)
	e.check(t, ImportCheck{Incomplete: 1})
	got, _ := e.m.Record("disc")
	if !got.Outputs[0].held() || got.Outputs[1].Import != "not imported: disk full" || !reflect.DeepEqual(got.Warnings, []string{"sonarr import failed: disk full", "already in library: S01E01"}) {
		t.Fatalf("%+v %q", got.Outputs, got.Warnings)
	}
}

// The file browser of an app on Windows spells folders as the disk does, its
// list as they were typed.
func TestImportWithOtherSpelling(t *testing.T) {
	e, app := twoFilms(t)
	app.add(1, true)
	app.spells = strings.NewReplacer("Wrong Movie", "WRONG movie")
	e.failed(t, "film", film("Wrong Movie", 2000, 1), "not imported: http 503", "Wrong Movie (2000)/a.mkv", 1000)
	if r, err := e.m.RetryImport(context.Background(), "film"); err != nil || r.Outputs[0].Import != "imported" || exists(r.Outputs[0].Path) {
		t.Fatalf("%v %+v", err, r.Outputs)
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
			r, err = e.replace(ctx, "disc")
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
	if err != nil || r.Outputs[0].Import != "not imported: already in library as Bluray-1080p Remux, 0.0 GB" || !r.Outputs[0].held() || r.Outputs[1].held() || !strings.Contains(r.Outputs[1].Import, "rejected: Friends - S01E02.mkv") || onlyHeld(r) {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
	r, err = e.keep(ctx, "disc")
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
	r, err := e.replace(ctx, "film") // two files by now: asked again
	if err != nil || !r.Outputs[0].held() || len(r.Outputs[0].Library) != 2 {
		t.Fatalf("%v %+v", err, r.Outputs)
	}
	r, err = e.keep(ctx, "film")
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
	r, err := e.keep(context.Background(), e.m.Snapshot().Recent[0].ID)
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
