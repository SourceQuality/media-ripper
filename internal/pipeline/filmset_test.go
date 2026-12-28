package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/store"
)

// fakeMkvmerge answers -J with one video and one audio track, and joins by
// concatenating its inputs in the order given.
const fakeMkvmerge = `#!/bin/sh
if [ "$1" = -J ]; then
  echo '{"tracks":[{"id":0,"type":"video","properties":{"codec_id":"V","pixel_dimensions":"1920x1080"}},{"id":1,"type":"audio","properties":{"codec_id":"A","language":"eng","audio_channels":6,"audio_sampling_frequency":48000}}]}'
  exit 0
fi
[ -n "$FAKE_JOIN_FAIL" ] && { echo "Error: The track cannot be appended"; exit 2; }
out=$2
: > "$out"
for a in "$@"; do
  case "$a" in
    "$out") ;;
    +/*) cat "${a#+}" >> "$out" ;;
    /*.mkv) cat "$a" >> "$out" ;;
  esac
done
`

// halfInfo is a disc whose feature runs for length.
func halfInfo(label, length string) string {
	return strings.ReplaceAll(strings.ReplaceAll(movieInfo, "THE_MATRIX", label), "2:16:18", length)
}

func longFilm() *metadata.Identity {
	return &metadata.Identity{Kind: metadata.KindMovie, Title: "Long Film", Year: 2001, TMDBID: 120, Runtime: 208 * time.Minute, Confidence: 1, Source: "test"}
}

func filmEnv(t *testing.T, info string, id *metadata.Identity) (*env, *fakeApp) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "mkvmerge"), []byte(fakeMkvmerge), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	e := setup(t, info, fakeProvider{id})
	radarr, url := newFakeApp(t, false, filepath.Join(e.out, "radarr"), movie("Long Film", 2001, 120), movie("Other Film", 2002, 121))
	e.cfg.Arr.Radarr.Enabled, e.cfg.Arr.Radarr.URL, e.cfg.Arr.Radarr.APIKey = true, url, "k"
	e.cfg.Arr.Radarr.RootFolder, e.cfg.Arr.Radarr.AddMissing, e.cfg.Arr.Radarr.ImportMode = radarr.root, true, "move"
	e.cfg.Arr.ImportPolicy = PolicyConfident
	e.m.SetConfig(e.cfg)
	return e, radarr
}

// rip puts a disc in and returns its job's saved record.
func (e *env) rip(t *testing.T, fp, info, label string) Job {
	t.Helper()
	if err := os.WriteFile(e.info, []byte(info), 0o644); err != nil {
		t.Fatal(err)
	}
	e.drv.insert(fp, label)
	return e.waitHistory(t, func(j Job) bool { return j.Fingerprint == fp })
}

func size(t *testing.T, path string) int64 {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

// Two halves of a film, put in back to front: the first waits, the second
// completes it, and Radarr gets one file.
func TestFilmOnTwoDiscsIsJoined(t *testing.T) {
	d1, d2 := halfInfo("LONG_FILM_DISC_1", "1:40:00"), halfInfo("LONG_FILM_DISC_2", "1:47:00")
	e, _ := filmEnv(t, d2, longFilm())
	log := listen(t, e)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)

	first := e.rip(t, "fp-2", d2, "LONG_FILM_DISC_2")
	if first.Stage != StageDone || !first.Part.waiting() || first.Part.Number != 2 || !first.Part.Auto {
		t.Fatalf("first disc: stage=%s part=%+v warnings=%v", first.Stage, first.Part, first.Warnings)
	}
	if got := filesUnder(filepath.Join(e.out, "radarr")); len(got) != 0 {
		t.Fatalf("half a film was imported: %v", got)
	}
	sets := e.m.FilmSets()
	if len(sets) != 1 || sets[0].Total != 2 || len(sets[0].Missing) != 1 || sets[0].Missing[0] != 1 {
		t.Fatalf("film sets = %+v", sets)
	}
	log.wait(t, "part")

	last := e.rip(t, "fp-1", d1, "LONG_FILM_DISC_1")
	if last.Stage != StageDone || last.Part == nil || last.Part.State != partJoined || len(last.Warnings) != 0 {
		t.Fatalf("last disc: stage=%s part=%+v warnings=%v", last.Stage, last.Part, last.Warnings)
	}
	want := filepath.Join(e.out, "radarr", "Long Film (2001)", "Long Film (2001).mkv")
	if got := size(t, want); got != 200000 {
		t.Fatalf("joined film is %d bytes, want both discs' 200000", got)
	}
	if len(last.Outputs) != 1 || last.Outputs[0].Import != "imported" || last.Outputs[0].Duration != 207*time.Minute {
		t.Fatalf("outputs = %+v", last.Outputs)
	}
	if len(e.m.FilmSets()) != 0 {
		t.Fatal("the film is still waiting")
	}
	if _, err := os.Stat(filepath.Join(e.out, "_incoming", "_parts")); !os.IsNotExist(err) {
		if left := filesUnder(filepath.Join(e.out, "_incoming")); len(left) != 0 {
			t.Fatalf("left in staging: %v", left)
		}
	}
	// The film counts once; the other disc's record says it is part of it.
	if s := e.m.Stats(); s.Titles != 1 || s.Bytes != 200000 {
		t.Fatalf("stats count %d titles, %d bytes", s.Titles, s.Bytes)
	}
	done, _ := e.m.Record(first.ID)
	if done.Part == nil || done.Part.State != partJoined || done.Part.Number != 2 || len(done.Outputs) != 0 {
		t.Fatalf("first disc's record: part=%+v outputs=%v", done.Part, done.Outputs)
	}
}

// Without Radarr, output.split_films: parts keeps the discs as the numbered
// files Plex and Jellyfin play as one film.
func TestFilmKeptAsParts(t *testing.T) {
	d1, d2 := halfInfo("LONG_FILM_DISC_1", "1:40:00"), halfInfo("LONG_FILM_DISC_2", "1:47:00")
	e, _ := filmEnv(t, d1, longFilm())
	e.cfg.Arr.Radarr.Enabled, e.cfg.Output.SplitFilms = false, "parts"
	e.m.SetConfig(e.cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	e.rip(t, "fp-1", d1, "LONG_FILM_DISC_1")
	last := e.rip(t, "fp-2", d2, "LONG_FILM_DISC_2")
	if len(last.Outputs) != 2 || len(last.Warnings) != 0 {
		t.Fatalf("outputs=%+v warnings=%v", last.Outputs, last.Warnings)
	}
	for _, n := range []string{"1", "2"} {
		size(t, filepath.Join(e.out, "Movies", "Long Film (2001)", "Long Film (2001) - part"+n+".mkv"))
	}
}

// A join that fails leaves both discs and says why; trying again works.
func TestFailedJoinCanBeTriedAgain(t *testing.T) {
	d1, d2 := halfInfo("LONG_FILM_DISC_1", "1:40:00"), halfInfo("LONG_FILM_DISC_2", "1:47:00")
	e, _ := filmEnv(t, d1, longFilm())
	t.Setenv("FAKE_JOIN_FAIL", "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	e.rip(t, "fp-1", d1, "LONG_FILM_DISC_1")
	last := e.rip(t, "fp-2", d2, "LONG_FILM_DISC_2")
	if last.Stage != StageDone || !last.Part.waiting() || len(last.Warnings) != 1 || !strings.Contains(last.Warnings[0], "cannot be appended") {
		t.Fatalf("stage=%s part=%+v warnings=%v", last.Stage, last.Part, last.Warnings)
	}
	set := e.m.FilmSets()[0]
	if set.Error == "" || len(filesUnder(set.Folder)) != 2 {
		t.Fatalf("set = %+v, files %v", set, filesUnder(set.Folder))
	}
	os.Unsetenv("FAKE_JOIN_FAIL")
	if err := e.m.FinishFilmSet(set.ID); err != nil {
		t.Fatal(err)
	}
	e.waitHistory(t, func(j Job) bool { return j.ID == last.ID && len(j.Outputs) == 1 && j.Outputs[0].Import == "imported" })
	if got := size(t, filepath.Join(e.out, "radarr", "Long Film (2001)", "Long Film (2001).mkv")); got != 200000 {
		t.Fatalf("joined film is %d bytes", got)
	}
}

// A disc nothing marks as half a film is held for review; a person says it
// is disc 1 of 2, and the next one completes it. The same number twice is
// refused.
func TestPersonSaysWhichDiscItIs(t *testing.T) {
	d1, d2 := halfInfo("LONG_FILM", "1:40:00"), halfInfo("LONG_FILM", "1:47:00")
	e, _ := filmEnv(t, d1, longFilm())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	a := e.rip(t, "fp-a", d1, "LONG_FILM")
	if a.Stage != StageReview || a.Part != nil {
		t.Fatalf("stage=%s part=%+v", a.Stage, a.Part)
	}
	edit := ReviewEdit{Kind: metadata.KindMovie, Title: "Long Film", Year: 2001, TMDBID: 120, Part: 1, Parts: 2}
	j, msg, err := e.m.CorrectTitle(ctx, a.ID, edit)
	if err != nil || !j.Part.waiting() || !strings.Contains(msg, "disc 1 of 2") {
		t.Fatalf("part=%+v msg=%q err=%v", j.Part, msg, err)
	}
	b := e.rip(t, "fp-b", d2, "LONG_FILM")
	if b.Stage != StageReview {
		t.Fatalf("second disc: stage=%s", b.Stage)
	}
	if _, _, err := e.m.CorrectTitle(ctx, b.ID, edit); err == nil || !strings.Contains(err.Error(), "already ripped") {
		t.Fatalf("the same disc number twice: %v", err)
	}
	if len(e.m.Reviews()) != 1 {
		t.Fatal("a refused correction must leave the review")
	}
	edit.Part = 2
	if j, _, err = e.m.CorrectTitle(ctx, b.ID, edit); err != nil || len(j.Outputs) != 1 || j.Outputs[0].Import != "imported" {
		t.Fatalf("outputs=%+v warnings=%v err=%v", j.Outputs, j.Warnings, err)
	}
	if got := size(t, filepath.Join(e.out, "radarr", "Long Film (2001)", "Long Film (2001).mkv")); got != 200000 {
		t.Fatalf("joined film is %d bytes", got)
	}
}

// A disc wrongly taken for part of a film is let go: as the whole film, or
// as another one.
func TestWaitingDiscCanBeCorrected(t *testing.T) {
	d1 := halfInfo("LONG_FILM_DISC_1", "1:40:00")
	e, _ := filmEnv(t, d1, longFilm())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	a := e.rip(t, "fp-a", d1, "LONG_FILM_DISC_1")
	if !a.Part.waiting() {
		t.Fatalf("part=%+v", a.Part)
	}
	j, _, err := e.m.CorrectTitle(ctx, a.ID, ReviewEdit{Kind: metadata.KindMovie, Title: "Other Film", Year: 2002, TMDBID: 121, Part: -1})
	if err != nil || j.Part != nil || len(e.m.FilmSets()) != 0 {
		t.Fatalf("part=%+v sets=%v err=%v", j.Part, e.m.FilmSets(), err)
	}
	size(t, filepath.Join(e.out, "radarr", "Other Film (2002)", "Other Film (2002).mkv"))
}

// Every disc was there when the service stopped: the next start finishes it.
func TestJoinResumesAtStart(t *testing.T) {
	d1, d2 := halfInfo("LONG_FILM_DISC_1", "1:40:00"), halfInfo("LONG_FILM_DISC_2", "1:47:00")
	e, _ := filmEnv(t, d1, longFilm())
	t.Setenv("FAKE_JOIN_FAIL", "1")
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { _ = e.m.Run(ctx); close(stopped) }()
	e.rip(t, "fp-1", d1, "LONG_FILM_DISC_1")
	last := e.rip(t, "fp-2", d2, "LONG_FILM_DISC_2")
	cancel()
	<-stopped
	// As a stop in the middle leaves it: complete, with no failure noted.
	if _, err := e.st.UpdateFilmSet("tmdb-120", func(f *store.FilmSet) error { f.Error = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	os.Unsetenv("FAKE_JOIN_FAIL")
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	m := New(e.m.deps)
	done := make(chan struct{})
	go func() { _ = m.Run(ctx); close(done) }()
	e.waitHistory(t, func(j Job) bool { return j.ID == last.ID && len(j.Outputs) == 1 && j.Outputs[0].Import == "imported" })
	cancel()
	<-done
}

func TestDetectPart(t *testing.T) {
	whole := longFilm()
	cases := []struct {
		name, label, length string
		want                *DiscPart
	}{
		{"numbered half", "LONG_FILM_DISC_1", "1:40:00", &DiscPart{Number: 1, Total: 2, Auto: true}},
		{"a third", "LONG_FILM_DISC_3", "1:10:00", &DiscPart{Number: 3, Total: 3, Auto: true}},
		{"no number", "LONG_FILM", "1:40:00", nil},
		{"the whole film", "LONG_FILM_DISC_1", "3:27:00", nil},
		{"a slightly shorter cut", "LONG_FILM_DISC_1", "3:00:00", nil},
		{"a short documentary", "LONG_FILM_DISC_2", "0:45:00", nil},
	}
	for _, c := range cases {
		e := setup(t, halfInfo(c.label, c.length), fakeProvider{whole})
		job, err := e.m.ScanOnly(context.Background(), "/dev/fake0")
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got := job.Snapshot().Part
		if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Errorf("%s: part = %+v, want %+v", c.name, got, c.want)
		}
	}

	// Disc 2 of a film disc 1 held whole is a bonus disc.
	e := setup(t, halfInfo("LONG_FILM_DISC_2", "1:40:00"), fakeProvider{whole})
	_ = e.st.AppendHistory(Job{ID: "a", Stage: StageDone, Identity: whole, Outputs: []Output{{Path: "x", Duration: 208 * time.Minute}}})
	job, err := e.m.ScanOnly(context.Background(), "/dev/fake0")
	if err != nil {
		t.Fatal(err)
	}
	if p := job.Snapshot().Part; p != nil {
		t.Fatalf("bonus disc taken for part %+v", p)
	}
}

// Two drives can start a disc in the same millisecond; their records must
// not be mixed up.
func TestJobIDsAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 500; i++ {
		id := newJob("/dev/fake0", nil).ID
		if seen[id] {
			t.Fatalf("job id %s twice", id)
		}
		seen[id] = true
	}
}

// Half of a long cut can be as long as the listed, shorter cut: such a disc
// is held, not imported as the whole film. Once a person has said it is disc
// 1 of 2, disc 2 is taken for the other half.
func TestHalfAsLongAsTheListedCut(t *testing.T) {
	d1, d2 := halfInfo("LONG_FILM_DISC_1", "2:10:30"), halfInfo("LONG_FILM_DISC_2", "2:36:30")
	id := longFilm()
	id.Runtime = 158 * time.Minute
	for _, first := range []struct{ info, label string }{{d2, "LONG_FILM_DISC_2"}, {halfInfo("LONG_FILM_D2", "2:36:30"), "LONG_FILM_D2"}} {
		e, _ := filmEnv(t, first.info, id)
		ctx, cancel := context.WithCancel(context.Background())
		go e.m.Run(ctx)
		j := e.rip(t, "fp-2", first.info, first.label)
		if j.Stage != StageReview || len(filesUnder(filepath.Join(e.out, "radarr"))) != 0 {
			t.Fatalf("%s: stage=%s, want review", first.label, j.Stage)
		}
		if first.label == "LONG_FILM_DISC_2" {
			edit := ReviewEdit{Kind: metadata.KindMovie, Title: "Long Film", Year: 2001, TMDBID: 120, Part: 2, Parts: 2}
			if _, _, err := e.m.CorrectTitle(ctx, j.ID, edit); err != nil {
				t.Fatal(err)
			}
			last := e.rip(t, "fp-1", d1, "LONG_FILM_DISC_1")
			// Whole, but far from the listed length: a person looks once more.
			if last.Stage != StageReview || last.Part == nil || last.Part.State != partJoined || last.Outputs[0].Duration != 287*time.Minute {
				t.Fatalf("other half: stage=%s part=%+v outputs=%+v", last.Stage, last.Part, last.Outputs)
			}
		}
		cancel()
	}
}

func TestNumberedDisc(t *testing.T) {
	for label, want := range map[string]bool{"FILM_DISC_2": true, "FILM_DISC2": true, "FILM_D1": true, "FILM DISK 1": true, "FILM_BD2_WS": true,
		"FILM": false, "KILL_BILL_VOL_1": false, "DUNE_PART_2": false, "FILM_3D": false, "D9": true, "FILM_DVD": false, "APOLLO_13": false} {
		if got := numberedDisc(Job{Label: label, Identity: longFilm()}); got != want {
			t.Errorf("%s: %v", label, got)
		}
	}
}

// The same check without Radarr: the disc waits in staging, not in the
// library, and goes there once a person has approved it or its other half is
// ripped.
func TestHalfFilmHeldWithoutRadarr(t *testing.T) {
	id := longFilm()
	id.Runtime = 158 * time.Minute
	library := func(e *env) string { return filepath.Join(e.out, "Movies", "Long Film (2001)", "Long Film (2001).mkv") }
	start := func(t *testing.T, info string) (*env, context.Context) {
		e, _ := filmEnv(t, info, id)
		e.cfg.Arr.Radarr.Enabled = false
		e.m.SetConfig(e.cfg)
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		go e.m.Run(ctx)
		return e, ctx
	}
	held := func(t *testing.T, e *env, j Job) {
		t.Helper()
		if j.Stage != StageReview || !strings.HasPrefix(j.Outputs[0].Path, filepath.Join(e.out, "_incoming")) || len(filesUnder(filepath.Join(e.out, "Movies"))) != 0 {
			t.Fatalf("stage=%s outputs=%+v, want it held in staging", j.Stage, j.Outputs)
		}
	}
	t.Run("approved as the whole film", func(t *testing.T) {
		info := halfInfo("LONG_FILM_DISC_1", "2:36:30")
		e, ctx := start(t, info)
		j := e.rip(t, "fp-1", info, "LONG_FILM_DISC_1")
		held(t, e, j)
		if _, err := e.m.ApproveReview(ctx, j.ID, nil); err != nil {
			t.Fatal(err)
		}
		size(t, library(e))
		if _, err := os.Stat(filepath.Dir(j.Outputs[0].Path)); !os.IsNotExist(err) {
			t.Fatal("the emptied staging folder is still there")
		}
	})
	t.Run("joined with its other half", func(t *testing.T) {
		d1, d2 := halfInfo("LONG_FILM_DISC_1", "2:10:30"), halfInfo("LONG_FILM_DISC_2", "2:36:30")
		e, ctx := start(t, d2)
		j := e.rip(t, "fp-2", d2, "LONG_FILM_DISC_2")
		held(t, e, j)
		if j, err := e.m.ApproveReview(ctx, j.ID, &ReviewEdit{Kind: metadata.KindMovie, Title: "Long Film", Year: 2001, TMDBID: 120, Part: 2, Parts: 2, Episodes: map[int]int{0: 0}}); err != nil || !j.Part.waiting() {
			t.Fatalf("part=%+v err=%v", j.Part, err)
		}
		if j := e.rip(t, "fp-1", d1, "LONG_FILM_DISC_1"); j.Stage != StageDone {
			t.Fatalf("other half: stage=%s warnings=%v", j.Stage, j.Warnings)
		}
		if got := size(t, library(e)); got != 200000 {
			t.Fatalf("joined film is %d bytes", got)
		}
	})
	t.Run("much shorter, no number", func(t *testing.T) {
		info := halfInfo("LONG_FILM", "1:20:00")
		e, _ := start(t, info)
		held(t, e, e.rip(t, "fp-1", info, "LONG_FILM"))
	})
	t.Run("an ordinary film", func(t *testing.T) {
		info := halfInfo("LONG_FILM", "2:36:30")
		e, _ := start(t, info)
		if j := e.rip(t, "fp-1", info, "LONG_FILM"); j.Stage != StageDone {
			t.Fatalf("stage=%s", j.Stage)
		}
		size(t, library(e))
	})
}
