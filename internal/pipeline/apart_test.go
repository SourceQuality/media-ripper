package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/drive"
	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/selector"
)

// films has discs named after two films and no Radarr. holdCopies keeps
// every copy waiting until it is called once more.
func films(t *testing.T) *env {
	t.Helper()
	return setup(t, movieInfo, byLabel{"FILM_A": film("Film A", 2000, 1), "FILM_B": film("Film B", 2001, 2)})
}

func (e *env) holdCopies() (release func()) {
	e.m.deliverSlot <- struct{}{}
	return func() { <-e.m.deliverSlot }
}

// finishing is the job of a disc that goes on without the drive.
func (e *env) finishing(fp string) (Job, bool) {
	for _, j := range e.m.Snapshot().Finishing {
		if j.Fingerprint == fp {
			return j, true
		}
	}
	return Job{}, false
}

// waitApart waits until a disc is ripped, out, and waits to be copied.
func (e *env) waitApart(t *testing.T, fp string) (id string) {
	t.Helper()
	eventually(t, fp+" to go on without the drive", func() bool {
		j, ok := e.finishing(fp)
		id = j.ID
		return ok && j.Message == waitingForCopy
	})
	return id
}

func fpIs(fp string) func(Job) bool { return func(j Job) bool { return j.Fingerprint == fp } }

// mkvs are the video files in a folder and below it.
func mkvs(dir string) (out []string) {
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Ext(p) == ".mkv" {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func (e *env) inLibrary(t *testing.T, want ...string) {
	t.Helper()
	var got []string
	for _, f := range mkvs(e.out) {
		got = append(got, filepath.Base(f))
	}
	slices.Sort(got)
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("library = %v, want %v", got, want)
	}
}

// The drive takes the next disc while the last one is copied.
func TestNextDiscIsRippedDuringTheCopy(t *testing.T) {
	e := films(t)
	release := e.holdCopies()
	e.run(t)
	e.insert(t, "fp-a", "FILM_A")
	a := e.waitApart(t, "fp-a")
	if d := e.m.Snapshot().Drives[0]; d.Job != nil || d.Status != drive.TrayOpen.String() {
		t.Fatalf("the drive is not free: %+v", d)
	}
	if err := e.m.Eject("/dev/fake0"); err != nil {
		t.Fatalf("the drive is free: %v", err)
	}
	if _, ok := e.st.Disc("fp-a"); ok {
		t.Fatal("counts as ripped before its files are in the library")
	}

	e.insert(t, "fp-b", "FILM_B")
	b := e.waitApart(t, "fp-b")
	if h, _ := e.st.History(0); len(h) != 0 {
		t.Fatalf("recorded before the copy: %s", h)
	}
	if on := e.m.Snapshot().Finishing; len(on) != 2 || on[0].ID != a || on[1].ID != b {
		t.Fatalf("finishing = %+v", on)
	}
	release()
	for _, fp := range []string{"fp-a", "fp-b"} {
		if j := e.waitHistory(t, fpIs(fp)); j.Stage != StageDone || len(j.Outputs) != 1 || len(j.Warnings) != 0 {
			t.Fatalf("%s: %s %s %+v %v", fp, j.Stage, j.Error, j.Outputs, j.Warnings)
		}
		if _, ok := e.st.Disc(fp); !ok {
			t.Fatalf("%s does not count as ripped", fp)
		}
	}
	e.inLibrary(t, "Film A (2000).mkv", "Film B (2001).mkv")
	eventually(t, "nothing to be left", func() bool {
		left, _ := os.ReadDir(e.cfg.RipDir())
		return len(left) == 0 && len(e.m.Snapshot().Finishing) == 0
	})
}

// Cancelling the copy leaves the disc being ripped alone, and the other way
// round.
func TestCancelOneOfTwoDiscs(t *testing.T) {
	for _, cancelled := range []string{"fp-a", "fp-b"} {
		t.Run(cancelled, func(t *testing.T) {
			e := films(t)
			release := e.holdCopies()
			e.run(t)
			e.insert(t, "fp-a", "FILM_A")
			ids := map[string]string{"fp-a": e.waitApart(t, "fp-a")}
			begun := slowRips(t)
			e.insert(t, "fp-b", "FILM_B")
			eventually(t, "the second rip", func() bool { return begun() != "" })
			ids["fp-b"] = e.job().ID
			if err := e.m.Cancel(ids[cancelled]); err != nil {
				t.Fatal(err)
			}
			if j := e.waitHistory(t, fpIs(cancelled)); j.Stage != StageCancelled {
				t.Fatalf("cancelled one: %s %s", j.Stage, j.Error)
			}
			release()
			for fp := range ids {
				if fp == cancelled {
					continue
				}
				if j := e.waitHistory(t, fpIs(fp)); j.Stage != StageDone {
					t.Fatalf("the other one: %s %s", j.Stage, j.Error)
				}
			}
			if got := len(mkvs(e.out)); got != 1 {
				t.Fatalf("%d files in the library, want 1", got)
			}
		})
	}
}

// Copies are carried on after a restart and after a crash, a correction
// included, and the drive does not wait for them then either.
func TestCopiesCarryOnAfterARestart(t *testing.T) {
	for _, how := range []string{"stop", "crash"} {
		t.Run(how, func(t *testing.T) {
			e, _ := twoFilms(t)
			e.holdCopies()
			stop := e.run(t)
			e.insert(t, "fp-a", "WRONG_MOVIE")
			a := e.waitApart(t, "fp-a")
			if _, _, err := e.m.CorrectTitle(t.Context(), a, ReviewEdit{Kind: metadata.KindMovie, Title: "Third Movie", Year: 2002, TMDBID: 3}); err != nil {
				t.Fatal(err)
			}
			e.insert(t, "fp-b", "RIGHT_MOVIE")
			b := e.waitApart(t, "fp-b")
			if how == "stop" {
				stop()
			}
			if h, _ := e.st.History(0); len(h) != 0 {
				t.Fatalf("recorded: %s", h)
			}

			after := e.crash(t)
			release := after.holdCopies()
			after.run(t)
			eventually(t, "both to wait again", func() bool {
				on := after.m.Snapshot().Finishing
				return len(on) == 2 && on[0].ID == a && on[1].ID == b
			})
			after.insert(t, "fp-c", "RIGHT_MOVIE")
			after.waitApart(t, "fp-c")
			release()
			for _, fp := range []string{"fp-a", "fp-b", "fp-c"} {
				if j := after.waitHistory(t, fpIs(fp)); j.Stage != StageDone {
					t.Fatalf("%s: %s %s", fp, j.Stage, j.Error)
				}
			}
			if h, _ := after.st.History(0); len(h) != 3 {
				t.Fatalf("%d records, want 3", len(h))
			}
			if got := strings.Join(mkvs(e.out), " "); !strings.Contains(got, "Third Movie (2002).mkv") || strings.Contains(got, "Wrong Movie") {
				t.Fatalf("the correction got lost: %s", got)
			}
		})
	}
}

// A failed copy keeps its rip, and is not one to carry on by itself.
func TestFailedCopyWithoutTheDrive(t *testing.T) {
	e := films(t)
	if err := os.WriteFile(e.out, nil, 0o644); err != nil { // no folder
		t.Fatal(err)
	}
	release := e.holdCopies()
	e.run(t)
	e.insert(t, "fp-a", "FILM_A")
	a := e.waitApart(t, "fp-a")
	release()
	if j := e.waitHistory(t, fpIs("fp-a")); j.Stage != StageFailed {
		t.Fatalf("stage = %s", j.Stage)
	}
	e.m.waitImports()
	if d, _ := os.ReadDir(e.cfg.RipDir()); len(d) != 1 {
		t.Fatalf("the rip is gone: %v", d)
	} else if _, ok := readPaused(filepath.Join(e.cfg.RipDir(), d[0].Name())); ok {
		t.Fatal("a restart would carry it on, though it failed")
	}
	if err := os.Remove(e.out); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.RetryDelivery(a); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the retry", func() bool { return len(mkvs(e.out)) == 1 })
}

// The disc put back in while its files are copied waits, says which one it
// is, and comes out when they are there.
func TestSameDiscDuringItsCopy(t *testing.T) {
	e := films(t)
	release := e.holdCopies()
	e.run(t)
	e.insert(t, "fp-a", "FILM_A")
	a := e.waitApart(t, "fp-a")
	out := e.drv.ejectCount()
	e.insert(t, "fp-a", "FILM_A")
	eventually(t, "the drive to know the disc", func() bool { return e.m.Snapshot().Drives[0].Finishing == a })
	release()
	e.waitHistory(t, fpIs("fp-a"))
	e.waitEject(t, out+1)
	if h, _ := e.st.History(0); len(h) != 1 {
		t.Fatalf("ripped again: %s", h)
	}
}

// ---- seasons ----

func shows(t *testing.T) *env {
	t.Helper()
	return setup(t, tvInfo, fakeProvider{&metadata.Identity{Kind: metadata.KindTV, Title: "Friends", Year: 1994, TMDBID: 1668, EpisodeRuntime: 22 * time.Minute, Confidence: 1, Source: "test"}})
}

func (e *env) insertShow(t *testing.T, fp, label string) {
	t.Helper()
	if err := os.WriteFile(e.info, []byte(strings.ReplaceAll(tvInfo, "FRIENDS_S1_D1", label)), 0o644); err != nil {
		t.Fatal(err)
	}
	e.drv.insert(fp, label)
}

func episodes(j Job) (out []int) {
	for _, p := range mainPicks(j.Selection) {
		out = append(out, p.Episode)
	}
	slices.Sort(out)
	return out
}

func (e *env) wantEpisodes(t *testing.T, fp string, want ...int) {
	t.Helper()
	if j := e.waitHistory(t, fpIs(fp)); j.Stage != StageDone || !slices.Equal(episodes(j), want) {
		t.Fatalf("%s: %s %s, episodes %v, want %v", fp, j.Stage, j.Error, episodes(j), want)
	}
}

// The next disc of a season goes on after the one being copied.
func TestSeasonGoesOnDuringTheCopy(t *testing.T) {
	e := shows(t)
	release := e.holdCopies()
	e.run(t)
	e.insertShow(t, "fp-1", "FRIENDS_S1_D1")
	e.waitApart(t, "fp-1")
	e.insertShow(t, "fp-2", "FRIENDS_S1_D2")
	e.waitApart(t, "fp-2")
	e.insertShow(t, "fp-3", "FRIENDS_S1_D3")
	e.waitApart(t, "fp-3")
	release()
	e.wantEpisodes(t, "fp-1", 1, 2)
	e.wantEpisodes(t, "fp-2", 3, 4)
	e.wantEpisodes(t, "fp-3", 5, 6)
	if next := e.st.NextEpisode(seriesKey(&metadata.Identity{Title: "Friends", TMDBID: 1668}), 1); next != 7 {
		t.Fatalf("season goes on with %d, want 7", next)
	}
}

// A disc whose copy came to nothing keeps its numbers for when it is ripped
// again, and so do the ones after it.
func TestSeasonAfterACancelledCopy(t *testing.T) {
	e := shows(t)
	e.cfg.Output.Resume = false
	e.m.SetConfig(e.cfg)
	release := e.holdCopies()
	e.run(t)
	e.insertShow(t, "fp-1", "FRIENDS_S1_D1")
	first := e.waitApart(t, "fp-1")
	e.insertShow(t, "fp-2", "FRIENDS_S1_D2")
	e.waitApart(t, "fp-2")
	if err := e.m.Cancel(first); err != nil {
		t.Fatal(err)
	}
	e.waitHistory(t, func(j Job) bool { return j.ID == first })
	release()
	e.wantEpisodes(t, "fp-2", 3, 4)
	e.insertShow(t, "fp-1", "FRIENDS_S1_D1")
	j := e.waitHistory(t, func(j Job) bool { return j.Fingerprint == "fp-1" && j.ID != first })
	if j.Stage != StageDone || !slices.Equal(episodes(j), []int{1, 2}) {
		t.Fatalf("%s %s %v", j.Stage, j.Error, episodes(j))
	}
	if next := e.st.NextEpisode(seriesKey(j.Identity), 1); next != 5 {
		t.Fatalf("season goes on with %d, want 5", next)
	}
}

// A correction during the copy counts for the next disc at once.
func TestSeasonCorrectedDuringTheCopy(t *testing.T) {
	e, _ := sonarrEnv(t, sonarrOpts{})
	release := e.holdCopies()
	e.run(t)
	e.insertShow(t, "fp-1", "FRIENDS_S1_D1")
	first := e.waitApart(t, "fp-1")
	if _, _, err := e.m.CorrectTitle(t.Context(), first, ReviewEdit{Kind: metadata.KindTV, Title: "Friends", Year: 1994, TVDBID: 79168, Season: 2}); err != nil {
		t.Fatal(err)
	}
	e.insertShow(t, "fp-2", "FRIENDS_S1_D1")
	e.waitApart(t, "fp-2")
	e.insertShow(t, "fp-3", "FRIENDS_S2_D2")
	e.waitApart(t, "fp-3")
	release()
	e.wantEpisodes(t, "fp-1", 1, 2)
	e.wantEpisodes(t, "fp-2", 1, 2)
	e.wantEpisodes(t, "fp-3", 3, 4)
	key := seriesKey(&metadata.Identity{Title: "Friends", TVDBID: 79168})
	if s1, s2 := e.st.NextEpisode(key, 1), e.st.NextEpisode(key, 2); s1 != 3 || s2 != 5 {
		t.Fatalf("season 1 goes on with %d, season 2 with %d, want 3 and 5", s1, s2)
	}
}

// What a person sets a season to during the copy stands.
func TestSeasonSetByAPersonDuringTheCopy(t *testing.T) {
	e := shows(t)
	release := e.holdCopies()
	e.run(t)
	e.insertShow(t, "fp-1", "FRIENDS_S1_D1")
	e.waitApart(t, "fp-1")
	key := seriesKey(&metadata.Identity{Title: "Friends", TMDBID: 1668})
	if err := e.st.SetNextEpisode(key, 1, 10, 0); err != nil {
		t.Fatal(err)
	}
	release()
	e.wantEpisodes(t, "fp-1", 1, 2)
	if next := e.st.NextEpisode(key, 1); next != 10 {
		t.Fatalf("season goes on with %d, want 10", next)
	}
}

// ---- movies on several discs ----

// The second disc of a film is told apart, and joined, though the first one
// is still being copied.
func TestFilmOnTwoDiscsDuringTheCopy(t *testing.T) {
	d1, d2 := halfInfo("LONG_FILM_DISC_1", "1:40:00"), halfInfo("LONG_FILM_DISC_2", "1:47:00")
	e, _ := filmEnv(t, d1, longFilm())
	release := e.holdCopies()
	e.run(t)
	e.drv.insert("fp-1", "LONG_FILM_DISC_1")
	e.waitApart(t, "fp-1")
	if err := os.WriteFile(e.info, []byte(d2), 0o644); err != nil {
		t.Fatal(err)
	}
	e.drv.insert("fp-2", "LONG_FILM_DISC_2")
	e.waitApart(t, "fp-2")
	second, _ := e.finishing("fp-2")
	if line, missing := e.m.partLine(second); missing || !strings.Contains(line, "Disc 2 of 2") || strings.Contains(line, "nsert") {
		t.Fatalf("asks for a disc it has: %q", line)
	}
	release()
	for _, fp := range []string{"fp-1", "fp-2"} {
		if j := e.waitHistory(t, fpIs(fp)); j.Stage != StageDone || len(j.Warnings) != 0 {
			t.Fatalf("%s: %s %s %v", fp, j.Stage, j.Error, j.Warnings)
		}
	}
	want := filepath.Join(e.out, "radarr", "Long Film (2001)", "Long Film (2001).mkv")
	eventually(t, "the joined film", func() bool { st, err := os.Stat(want); return err == nil && st.Size() == 200000 })
	if len(e.m.FilmSets()) != 0 {
		t.Fatal("the film is still waiting")
	}
}

// A film can't be marked as done while one of its discs is being copied: that
// disc would open the film again.
func TestMarkedAsDoneDuringTheCopy(t *testing.T) {
	d1, d2 := halfInfo("LONG_FILM_DISC_1", "1:40:00"), halfInfo("LONG_FILM_DISC_2", "1:47:00")
	e, _ := filmEnv(t, d1, longFilm())
	e.run(t)
	e.drv.insert("fp-1", "LONG_FILM_DISC_1")
	e.waitHistory(t, fpIs("fp-1"))
	release := e.holdCopies()
	if err := os.WriteFile(e.info, []byte(d2), 0o644); err != nil {
		t.Fatal(err)
	}
	e.drv.insert("fp-2", "LONG_FILM_DISC_2")
	e.waitApart(t, "fp-2")
	if _, err := e.m.MarkFilmDone(context.Background(), "tmdb-120"); err == nil || !strings.Contains(err.Error(), "still being") {
		t.Fatalf("err = %v", err)
	}
	release()
	if j := e.waitHistory(t, fpIs("fp-2")); j.Stage != StageDone || len(j.Warnings) != 0 {
		t.Fatalf("%s %s %v", j.Stage, j.Error, j.Warnings)
	}
	if len(e.m.FilmSets()) != 0 {
		t.Fatal("the film is still waiting")
	}
}

// A shorter disc of a film whose whole length is being copied is no part.
func TestBonusDiscDuringTheCopy(t *testing.T) {
	e, _ := filmEnv(t, halfInfo("LONG_FILM", "3:28:00"), longFilm())
	release := e.holdCopies()
	e.run(t)
	e.drv.insert("fp-1", "LONG_FILM")
	e.waitApart(t, "fp-1")
	j := e.rip2(t, "fp-2", halfInfo("LONG_FILM_DISC_2", "1:47:00"), "LONG_FILM_DISC_2")
	if j.Part != nil {
		t.Fatalf("taken for a part: %+v", j.Part)
	}
	release()
	e.waitHistory(t, fpIs("fp-1"))
}

// rip2 puts a disc in and returns its job once its titles are selected.
func (e *env) rip2(t *testing.T, fp, info, label string) (j Job) {
	t.Helper()
	if err := os.WriteFile(e.info, []byte(info), 0o644); err != nil {
		t.Fatal(err)
	}
	e.drv.insert(fp, label)
	eventually(t, "its selection", func() bool {
		for _, s := range e.m.atWork() {
			if s.Fingerprint == fp && s.Selection != nil && s.Stage != StageSelecting {
				j = s
				return true
			}
		}
		return false
	})
	return j
}

// ---- disk space ----

// smallDisk gives the workspace a disk of its own that holds size bytes, of
// which every ripped title there takes 70 GB. The library has plenty.
func smallDisk(t *testing.T, size int64) *env {
	t.Helper()
	every, grace := spaceEvery, spaceGrace
	spaceEvery, spaceGrace = 5*time.Millisecond, 150*time.Millisecond
	e := films(t)
	t.Cleanup(func() { spaceEvery, spaceGrace = every, grace }) // once Run has stopped
	work := e.cfg.Workspace
	e.m.space = func(path string) (int64, uint64, error) {
		if !strings.HasPrefix(path, work) {
			return 9000e9, 2, nil
		}
		free := size - int64(len(mkvs(work)))*70e9
		return free, 1, nil
	}
	return e
}

func (e *env) insertBig(t *testing.T, fp, label string) {
	t.Helper()
	info := strings.ReplaceAll(movieInfo, "THE_MATRIX", label) + "TINFO:0,11,0,\"70000000000\"\n"
	if err := os.WriteFile(e.info, []byte(info), 0o644); err != nil {
		t.Fatal(err)
	}
	e.drv.insert(fp, label)
}

func (e *env) waitForRoom(t *testing.T, fp string) (j Job) {
	t.Helper()
	eventually(t, fp+" to wait for disk space", func() bool { j = e.job(); return j.Fingerprint == fp && j.WaitingSpace })
	return j
}

// Without room for the next disc it waits for the copy, and says so and which
// one it is.
func TestNextDiscWaitsForDiskSpace(t *testing.T) {
	e := smallDisk(t, 132e9)
	release := e.holdCopies()
	e.run(t)
	e.insertBig(t, "fp-a", "FILM_A")
	e.waitApart(t, "fp-a")
	begun := slowRips(t)
	e.insertBig(t, "fp-b", "FILM_B")
	j := e.waitForRoom(t, "fp-b")
	if j.Identity == nil || j.Identity.Title != "Film B" || j.Message != "waiting for disk space: 62.0 GB free, 73.5 GB needed" || j.Stage != StageRipping {
		t.Fatalf("%s %q %+v", j.Stage, j.Message, j.Identity)
	}
	if p := display(j); p.Word != "QUEUED" {
		t.Fatalf("display says %q", p.Word)
	}
	if _, s := progressLines(j); s != "Waiting for disk space" {
		t.Fatalf("message says %q", s)
	}
	time.Sleep(3 * spaceGrace) // it does not give up while a copy is to come
	if j := e.job(); !j.WaitingSpace || begun() != "" {
		t.Fatalf("%s %q, began %q", j.Stage, j.Message, begun())
	}
	release()
	eventually(t, "the rip", func() bool { return begun() != "" })
	if j := e.job(); j.WaitingSpace {
		t.Fatal("still says that it waits")
	}
	for _, fp := range []string{"fp-a", "fp-b"} {
		if j := e.waitHistory(t, fpIs(fp)); j.Stage != StageDone {
			t.Fatalf("%s: %s %s", fp, j.Stage, j.Error)
		}
	}
}

func TestCancelAndStopWhileWaitingForDiskSpace(t *testing.T) {
	for _, how := range []string{"cancel", "stop"} {
		t.Run(how, func(t *testing.T) {
			e := smallDisk(t, 132e9)
			release := e.holdCopies()
			stop := e.run(t)
			e.insertBig(t, "fp-a", "FILM_A")
			e.waitApart(t, "fp-a")
			e.insertBig(t, "fp-b", "FILM_B")
			b := e.waitForRoom(t, "fp-b")
			if how == "stop" {
				stop()
				if h, _ := e.st.History(0); len(h) != 0 {
					t.Fatalf("recorded: %s", h)
				}
				return
			}
			if err := e.m.Cancel(b.ID); err != nil {
				t.Fatal(err)
			}
			if j := e.waitHistory(t, fpIs("fp-b")); j.Stage != StageCancelled || j.WaitingSpace {
				t.Fatalf("%s %s", j.Stage, j.Error)
			}
			release()
			if j := e.waitHistory(t, fpIs("fp-a")); j.Stage != StageDone {
				t.Fatalf("%s %s", j.Stage, j.Error)
			}
		})
	}
}

// Nothing is waited for that is not going to happen.
func TestNoDiskSpaceEver(t *testing.T) {
	e := smallDisk(t, 60e9)
	e.run(t)
	e.insertBig(t, "fp-a", "FILM_A")
	if j := e.waitHistory(t, fpIs("fp-a")); j.Stage != StageFailed || !strings.Contains(j.Error, "not enough space: working folder") {
		t.Fatalf("%s %q", j.Stage, j.Error)
	}
}

// The copy that was to make room is cancelled, its rip kept: the disc gives
// up.
func TestDiskSpaceThatDoesNotCome(t *testing.T) {
	e := smallDisk(t, 132e9)
	e.holdCopies()
	e.run(t)
	e.insertBig(t, "fp-a", "FILM_A")
	a := e.waitApart(t, "fp-a")
	e.insertBig(t, "fp-b", "FILM_B")
	e.waitForRoom(t, "fp-b")
	if err := e.m.Cancel(a); err != nil {
		t.Fatal(err)
	}
	if j := e.waitHistory(t, fpIs("fp-b")); j.Stage != StageFailed || !strings.Contains(j.Error, "not enough space") {
		t.Fatalf("%s %q", j.Stage, j.Error)
	}
}

// A copy that failed as the library is away is still to come.
func TestDiskSpaceWhileTheLibraryIsAway(t *testing.T) {
	e := smallDisk(t, 132e9)
	if err := os.WriteFile(e.out, nil, 0o644); err != nil { // no folder
		t.Fatal(err)
	}
	release := e.holdCopies()
	e.run(t)
	e.insertBig(t, "fp-a", "FILM_A")
	e.waitApart(t, "fp-a")
	for _, f := range mkvs(e.cfg.Workspace) {
		if err := os.Truncate(f, 70e9); err != nil { // as large as it is said to be
			t.Fatal(err)
		}
	}
	e.insertBig(t, "fp-b", "FILM_B")
	e.waitForRoom(t, "fp-b")
	release()
	if j := e.waitHistory(t, fpIs("fp-a")); j.Stage != StageFailed {
		t.Fatalf("copied without a library: %s", j.Stage)
	}
	time.Sleep(3 * spaceGrace)
	if j := e.job(); !j.WaitingSpace {
		t.Fatalf("gave up: %s %s", j.Stage, j.Error)
	}
	for _, f := range mkvs(e.cfg.Workspace) {
		if err := os.Truncate(f, 1000); err != nil { // no need to copy it all
			t.Fatal(err)
		}
	}
	if err := os.Remove(e.out); err != nil {
		t.Fatal(err)
	}
	e.m.checkStorage(t.Context())
	if j := e.waitHistory(t, fpIs("fp-b")); j.Stage != StageDone {
		t.Fatalf("%s %s", j.Stage, j.Error)
	}
	if got := len(mkvs(e.out)); got != 2 {
		t.Fatalf("%d films in the library, want 2", got)
	}
}

func TestCheckSpaceCountsOtherDiscs(t *testing.T) {
	sel := &selector.Selection{Picks: []selector.Pick{{Title: &makemkv.Title{ID: 1, SizeBytes: 70e9}}}}
	rs := openResume(t.TempDir(), &Job{Fingerprint: "fp"}, true)
	check := func(ws, lib int64, libDev uint64, others usage) string {
		_, err := checkSpace("/ws", "/lib", sel, rs, 0, others, false, func(path string) (int64, uint64, error) {
			if path == "/lib" {
				return lib, libDev, nil
			}
			return ws, 1, nil
		})
		if err != nil {
			return err.Error()
		}
		return ""
	}
	copying := usage{gives: 70e9, copies: 70e9}
	for _, c := range []struct {
		ws, lib int64
		dev     uint64
		others  usage
		want    string
	}{
		{ws: 62e9, lib: 900e9, dev: 2, others: copying},
		{ws: 62e9, lib: 900e9, dev: 2, want: "working folder"},
		{ws: 62e9, lib: 62e9, dev: 1, others: copying, want: "working folder"}, // a rename makes no room
		{ws: 200e9, lib: 100e9, dev: 2},
		{ws: 200e9, lib: 100e9, dev: 2, others: copying, want: "library"},
	} {
		if got := check(c.ws, c.lib, c.dev, c.others); (got == "") != (c.want == "") || !strings.Contains(got, c.want) {
			t.Errorf("%+v: %q", c, got)
		}
	}
}
