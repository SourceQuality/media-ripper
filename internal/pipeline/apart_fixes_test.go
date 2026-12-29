package pipeline

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/selector"
)

// Corrections, cancels, restarts and crashes while discs wait for their
// copies.

var theShow = metadata.Identity{Kind: metadata.KindTV, Title: "Friends", Year: 1994, TVDBID: 79168}

func testJob(e *env, fp, label string) *Job {
	j := newJob("/dev/fake0", e.m.rt.Load())
	j.Fingerprint, j.Label = fp, label
	return j
}

func asFriends(season int) ReviewEdit {
	return ReviewEdit{Kind: metadata.KindTV, Title: "Friends", Year: 1994, TVDBID: 79168, Season: season}
}

func (e *env) correct(t *testing.T, id string, to ReviewEdit) {
	t.Helper()
	if _, _, err := e.m.CorrectTitle(t.Context(), id, to); err != nil {
		t.Fatal(err)
	}
}

func (e *env) wantNext(t *testing.T, seasons ...int) {
	t.Helper()
	for i, want := range seasons {
		if got := e.st.NextEpisode(seriesKey(&theShow), i+1); got != want {
			t.Fatalf("season %d goes on with %d, want %d", i+1, got, want)
		}
	}
}

// otherDisk puts the library on another disk than the workspace, so that a
// copy is one.
func (e *env) otherDisk(t *testing.T) {
	t.Helper()
	dir, err := os.MkdirTemp("/dev/shm", "library")
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	_, a, err1 := diskSpace(dir)
	_, b, err2 := diskSpace(t.TempDir())
	if err1 != nil || err2 != nil || a == b {
		t.Skip("no second disk")
	}
	e.out, e.cfg.Output.Path = dir, dir
	e.m.SetConfig(e.cfg)
}

// A file that gets a disc's name while the disc is being copied is not
// overwritten.
func TestNameTakenDuringTheCopy(t *testing.T) {
	e := films(t)
	e.otherDisk(t)
	release := e.holdCopies()
	e.run(t)
	e.insert(t, "fp-a", "FILM_A")
	e.waitApart(t, "fp-a")
	const size = 256 << 20 // takes a moment
	if err := os.Truncate(mkvs(e.cfg.Workspace)[0], size); err != nil {
		t.Fatal(err)
	}
	release()
	name := filepath.Join(e.out, "Movies", "Film A (2000)", "Film A (2000).mkv")
	eventually(t, "the copy to begin", func() bool { _, err := os.Stat(name + ".part"); return err == nil })
	namesMu.Lock()
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err == nil {
		_, err = f.WriteString("another disc")
		_ = f.Close()
	}
	namesMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	j := e.waitHistory(t, fpIs("fp-a"))
	second := strings.TrimSuffix(name, ".mkv") + " (2).mkv"
	if j.Stage != StageDone || len(j.Outputs) != 1 || j.Outputs[0].Path != second || j.Outputs[0].Size != size {
		t.Fatalf("%s %s %+v", j.Stage, j.Error, j.Outputs)
	}
	if st, err := os.Stat(second); err != nil || st.Size() != size {
		t.Fatal(st, err)
	}
	if got, _ := os.ReadFile(name); string(got) != "another disc" {
		t.Fatal("the other file is gone")
	}
}

// A disc copied as the second of its name gets the plain one when the first
// turned out to be another film.
func TestPlainNames(t *testing.T) {
	e := films(t)
	title := func(id int) *makemkv.Title { return &makemkv.Title{ID: id, Duration: time.Hour} }
	job := testJob(e, "fp", "FILM_A")
	show := theShow
	show.Season = 1
	job.Identity = &show
	job.Selection = &selector.Selection{Picks: []selector.Pick{{Title: title(1), Season: 1, Episode: 1}, {Title: title(2), Season: 1, Episode: 2}, {Title: title(3), Season: 1, Episode: 3}}}
	name := func(i int, suffix string) string {
		p, err := destPath(e.cfg, job.rt, job.Snapshot(), job.Selection.Picks[i-1], ".mkv", false)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSuffix(p, ".mkv") + suffix + ".mkv"
	}
	have := []string{name(1, " (2)"), name(2, " (2)"), name(3, "")}
	for i, p := range append(have, name(2, "")) { // the last is another disc's
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(fmt.Sprint(i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i, p := range have {
		job.Outputs = append(job.Outputs, Output{Path: p, TitleID: i + 1})
	}
	e.m.plainNames(job)
	for i, want := range []string{name(1, ""), name(2, " (2)"), name(3, "")} {
		if got := job.Outputs[i].Path; got != want {
			t.Errorf("title %d is %s, want %s", i+1, got, want)
		}
		if got, _ := os.ReadFile(want); string(got) != fmt.Sprint(i) {
			t.Errorf("%s holds %q", want, got)
		}
	}
}

// A title can be corrected after a restart too, while the disc waits its turn.
func TestCorrectedAfterARestart(t *testing.T) {
	e, _ := sonarrEnv(t, sonarrOpts{})
	e.holdCopies()
	stop := e.run(t)
	e.insertShow(t, "fp-1", "FRIENDS_S1_D1")
	e.waitApart(t, "fp-1")
	e.insertShow(t, "fp-2", "FRIENDS_S1_D2")
	second := e.waitApart(t, "fp-2")
	stop()

	waiting := func(e *env) func() bool {
		return func() bool { return len(e.m.Snapshot().Finishing) == 2 }
	}
	after := e.crash(t)
	after.holdCopies()
	stop = after.run(t)
	eventually(t, "both to wait again", waiting(after))
	after.wantNext(t, 5, 1)
	after.correct(t, second, asFriends(2))
	after.wantNext(t, 3, 3)

	last := after.crash(t) // without a stop
	stop()
	release := last.holdCopies()
	last.run(t)
	eventually(t, "both to wait once more", waiting(last))
	last.wantNext(t, 3, 3)
	last.insertShow(t, "fp-3", "FRIENDS_S1_D2")
	last.waitApart(t, "fp-3")
	last.insertShow(t, "fp-4", "FRIENDS_S2_D2")
	last.waitApart(t, "fp-4")
	release()
	last.wantEpisodes(t, "fp-1", 1, 2)
	last.wantEpisodes(t, "fp-2", 1, 2)
	last.wantEpisodes(t, "fp-3", 3, 4)
	last.wantEpisodes(t, "fp-4", 3, 4)
	last.wantNext(t, 5, 5)
}

// A cancelled copy gives its episodes back when no disc was counted after it.
func TestSeasonAfterTheLastCopyIsCancelled(t *testing.T) {
	e, _ := sonarrEnv(t, sonarrOpts{})
	release := e.holdCopies()
	e.run(t)
	e.insertShow(t, "fp-x", "FRIENDS_S1_D1")
	x := e.waitApart(t, "fp-x")
	e.wantNext(t, 3)
	if err := e.m.Cancel(x); err != nil {
		t.Fatal(err)
	}
	e.waitHistory(t, fpIs("fp-x"))
	e.wantNext(t, 1)
	release()
	e.insertShow(t, "fp-1", "FRIENDS_S1_D1")
	e.wantEpisodes(t, "fp-1", 1, 2)
}

// A disc that turns out to be of a season, and has to be ripped again for it,
// has its episodes kept.
func TestSeasonOfADiscToRipAgain(t *testing.T) {
	e, _ := sonarrEnv(t, sonarrOpts{})
	show := theShow
	show.Season, show.EpisodeRuntime, show.Confidence, show.Source = 1, 22*time.Minute, 1, "test"
	e.m.deps.Metadata = byLabel{"SOME_FILM": film("Some Film", 2000, 9), "FRIENDS_S1_D2": &show}
	e.m.SetConfig(e.cfg)
	release := e.holdCopies()
	e.run(t)
	e.insertShow(t, "fp-1", "SOME_FILM")
	first := e.waitApart(t, "fp-1")
	e.correct(t, first, asFriends(1))
	e.wantNext(t, 3)
	e.insertShow(t, "fp-2", "FRIENDS_S1_D2")
	e.waitApart(t, "fp-2")
	release()
	if j := e.waitHistory(t, fpIs("fp-1")); len(j.Warnings) == 0 || !strings.Contains(j.Warnings[0], "Reinsert the disc") {
		t.Fatalf("%s %v", j.Stage, j.Warnings)
	}
	e.wantEpisodes(t, "fp-2", 3, 4)
	e.insertShow(t, "fp-1", "SOME_FILM")
	j := e.waitHistory(t, func(j Job) bool { return j.Fingerprint == "fp-1" && j.ID != first })
	if j.Stage != StageDone || !slices.Equal(episodes(j), []int{1, 2}) {
		t.Fatalf("%s %s %v", j.Stage, j.Error, episodes(j))
	}
	e.wantNext(t, 5)
}

// What is asked while discs are copied does not look at their files: the
// library may not answer.
func TestCorrectedWithoutTheLibrary(t *testing.T) {
	e := setup(t, tvInfo, byLabel{"SOME_FILM": film("Some Film", 2000, 9)})
	e.run(t)
	e.insertShow(t, "fp-1", "SOME_FILM")
	j := e.waitHistory(t, fpIs("fp-1"))
	j.Stage = StageDelivering
	e1 := asFriends(1)
	j.titleChange = &e1
	c, again := e.m.corrected(j)
	if !again || c.Identity.Title != "Friends" || len(mainPicks(c.Selection)) != 2 || c.Selection.NextEpisode != 3 {
		t.Fatalf("%+v %+v, again %v", c.Identity, c.Selection, again)
	}
	if as := e.m.asCorrected(j); as.Identity.Title != "Some Film" {
		t.Fatalf("a disc to rip again counts as %s", as.Identity.Title)
	}
	for _, p := range mainPicks(c.Selection) { // known by what was copied
		j.Outputs = append(j.Outputs, Output{TitleID: p.Title.ID, Path: "/nowhere"})
	}
	if as := e.m.asCorrected(j); as.Identity.Title != "Friends" {
		t.Fatalf("looks at the files: %+v", as.Identity)
	}
	for i := range j.Outputs {
		j.Outputs[i].Import = "imported"
	}
	if _, again := e.m.corrected(j); !again {
		t.Fatal("takes files that are not there any more")
	}
}

// The first disc of a long film may be long enough for a whole one. It is not
// taken for that when its label is numbered.
func TestSecondDiscAfterALongFirst(t *testing.T) {
	e, _ := filmEnv(t, halfInfo("LONG_FILM_DISC_1", "2:55:00"), longFilm())
	release := e.holdCopies()
	e.run(t)
	e.drv.insert("fp-1", "LONG_FILM_DISC_1")
	e.waitApart(t, "fp-1")
	j := e.rip2(t, "fp-2", halfInfo("LONG_FILM_DISC_2", "1:20:00"), "LONG_FILM_DISC_2")
	if j.Part == nil || j.Part.Number != 2 {
		t.Fatalf("part %+v", j.Part)
	}
	release()
	e.waitHistory(t, fpIs("fp-1"))
	e.waitHistory(t, fpIs("fp-2"))
}

// A disc still in the drive is not one that is ripped.
func TestPartLineWhileTheOtherDiscIsRead(t *testing.T) {
	e, _ := filmEnv(t, halfInfo("LONG_FILM_DISC_1", "1:40:00"), longFilm())
	release := e.holdCopies()
	e.run(t)
	e.drv.insert("fp-1", "LONG_FILM_DISC_1")
	e.waitApart(t, "fp-1")
	slowRips(t)
	e.rip2(t, "fp-2", halfInfo("LONG_FILM_DISC_2", "1:47:00"), "LONG_FILM_DISC_2")
	first, _ := e.finishing("fp-1")
	if line, missing := e.m.partLine(first); missing || line != "Disc 1 of 2. Ripping disc 2." {
		t.Fatalf("%q", line)
	}
	e.waitApart(t, "fp-2")
	if line, missing := e.m.partLine(first); missing || line != "Disc 1 of 2. All discs ripped." {
		t.Fatalf("%q", line)
	}
	if ev := e.m.doneEvent(waitingPart(e, first)); ev.Type != "part" || !ev.NoneMissing {
		t.Fatalf("%s, none missing: %v", ev.Type, ev.NoneMissing)
	}
	release()
	e.waitHistory(t, fpIs("fp-1"))
	e.waitHistory(t, fpIs("fp-2"))
}

// waitingPart is the job of a film's disc once its copy is done.
func waitingPart(e *env, s Job) *Job {
	j := testJob(e, s.Fingerprint, s.Label)
	part := *s.Part
	part.State = partWaiting
	j.ID, j.Stage, j.Identity, j.Part = s.ID, StageDone, s.Identity, &part
	return j
}

// A disc that is still being copied is not ripped again on demand: the wish
// would come true only hours later, and then for whichever disc is in.
func TestRipDuringItsOwnCopy(t *testing.T) {
	e := films(t)
	release := e.holdCopies()
	e.run(t)
	e.insert(t, "fp-a", "FILM_A")
	a := e.waitApart(t, "fp-a")
	out := e.drv.ejectCount()
	e.insert(t, "fp-a", "FILM_A")
	eventually(t, "the drive to know the disc", func() bool { return e.m.Snapshot().Drives[0].Finishing == a })
	if err := e.m.Rescan("/dev/fake0"); err == nil {
		t.Fatal("accepted")
	}
	release()
	e.waitHistory(t, fpIs("fp-a"))
	e.waitEject(t, out+1)
	e.inLibrary(t, "Film A (2000).mkv")
}

// The folder a copy is about to go to can be removed at that moment, when a
// corrected title moves the only file in it away.
func TestFolderGoneAsACopyBegins(t *testing.T) {
	e := films(t)
	e.otherDisk(t)
	release := e.holdCopies()
	e.run(t)
	e.insert(t, "fp-a", "FILM_A")
	e.waitApart(t, "fp-a")
	namesMu.Lock()
	release()
	folder := filepath.Join(e.out, "Movies", "Film A (2000)")
	eventually(t, "the folder", func() bool { _, err := os.Stat(folder); return err == nil })
	err := os.Remove(folder)
	namesMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if j := e.waitHistory(t, fpIs("fp-a")); j.Stage != StageDone {
		t.Fatalf("%s %s", j.Stage, j.Error)
	}
	e.inLibrary(t, "Film A (2000).mkv")
}

// What a copy that was cut off has left goes, also when the title gets
// another name now.
func TestLeftoverOfACutOffCopy(t *testing.T) {
	e := films(t)
	release := e.holdCopies()
	e.run(t)
	e.insert(t, "fp-a", "FILM_A")
	id := e.waitApart(t, "fp-a")
	job := e.m.recentJob(id)
	second := filepath.Join(e.out, "Movies", "Film A (2000)", "Film A (2000) (2).mkv")
	if err := os.MkdirAll(filepath.Dir(second), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second+".part", []byte("half"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := job.Snapshot().record.markPlaced(0, Output{TitleID: 0, Path: second}, false); err != nil {
		t.Fatal(err)
	}
	release()
	e.waitHistory(t, fpIs("fp-a"))
	e.inLibrary(t, "Film A (2000).mkv")
	if _, err := os.Stat(second + ".part"); !os.IsNotExist(err) {
		t.Fatalf("left behind: %v", err)
	}
}

// The hours in which one disc waits for another's copy count once.
func TestStatsCountTheTimeOnce(t *testing.T) {
	e := films(t)
	at := time.Date(2026, 12, 29, 1, 0, 0, 0, time.UTC)
	for i, j := range []Job{
		{Stage: StageDone, StartedAt: at.Add(time.Hour), Elapsed: "2h30m0s"},
		{Stage: StageDone, StartedAt: at, Elapsed: "3h0m0s"},
		{Stage: StageDone, StartedAt: at.Add(time.Hour), Elapsed: "1h0m0s"},
		{Stage: StageFailed, StartedAt: at.Add(20 * time.Hour), Elapsed: "1h0m0s"},
		{Stage: StageReview, StartedAt: at.Add(10 * time.Hour), Elapsed: "30m0s"},
	} {
		j.ID = fmt.Sprint("job-", i)
		if err := e.st.AppendHistory(j); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := e.m.Stats().BusySeconds, (4 * time.Hour).Seconds(); got != want {
		t.Fatalf("busy %v s, want %v", got, want)
	}
}

// ---- restarts and crashes ----

// rewriting has every title processed into a new file, and returns how often
// that was done.
func (e *env) rewriting(t *testing.T) (times func() int) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "log")
	e.cfg.PostProcess.Mode = "custom"
	e.cfg.PostProcess.CustomCommand = []string{"sh", "-c", `echo x >> "$0"; cp "$1" "$2"`, log, "{input}", "{output}"}
	e.m.SetConfig(e.cfg)
	return func() int { data, _ := os.ReadFile(log); return strings.Count(string(data), "x") }
}

func TestProcessedTitlesCarryOnAfterARestart(t *testing.T) {
	for _, how := range []string{"stop", "crash"} {
		t.Run(how, func(t *testing.T) {
			e := films(t)
			times := e.rewriting(t)
			e.holdCopies()
			stop := e.run(t)
			e.insert(t, "fp-a", "FILM_A")
			e.waitApart(t, "fp-a")
			e.insert(t, "fp-b", "FILM_B")
			e.waitApart(t, "fp-b")
			if how == "stop" {
				stop()
			}
			after := e.crash(t)
			after.run(t)
			for _, fp := range []string{"fp-a", "fp-b"} {
				if j := after.waitHistory(t, fpIs(fp)); j.Stage != StageDone || j.Outputs[0].RippedAs != "Disc_t00.mkv" {
					t.Fatalf("%s: %s %s %+v", fp, j.Stage, j.Error, j.Outputs)
				}
			}
			e.inLibrary(t, "Film A (2000).mkv", "Film B (2001).mkv")
			if n := times(); n != 2 {
				t.Fatalf("processed %d times, want 2", n)
			}
		})
	}
}

func TestProcessedTitleIsCopiedAgain(t *testing.T) {
	e := films(t)
	times := e.rewriting(t)
	if err := os.WriteFile(e.out, nil, 0o644); err != nil { // no folder
		t.Fatal(err)
	}
	e.run(t)
	e.insert(t, "fp-a", "FILM_A")
	failed := e.waitHistory(t, fpIs("fp-a"))
	if failed.Stage != StageFailed || !e.m.RetryDeliveries([]Job{failed})[failed.ID] {
		t.Fatalf("%s %s, no retry", failed.Stage, failed.Error)
	}
	if err := os.Remove(e.out); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.RetryDelivery(failed.ID); err != nil {
		t.Fatal(err)
	}
	e.waitHistory(t, func(j Job) bool { return j.Fingerprint == "fp-a" && j.Stage == StageDone })
	e.inLibrary(t, "Film A (2000).mkv")
	if n := times(); n != 1 {
		t.Fatalf("processed %d times, want once", n)
	}
}

// The service ends just as a file has got its name in the library.
func TestCrashAsATitleIsCopied(t *testing.T) {
	for _, how := range []string{"moved", "copied", "copied, rip not deleted yet", "not there"} {
		t.Run(how, func(t *testing.T) {
			e := films(t)
			e.holdCopies()
			stop := e.run(t)
			e.insert(t, "fp-a", "FILM_A")
			e.waitApart(t, "fp-a")
			stop()
			j := &Job{Fingerprint: "fp-a"}
			rs := openResume(workDir(e.cfg, j), j, true)
			var id int
			for id = range rs.state.Titles {
			}
			file, _ := rs.ripped(id)
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			placed := filepath.Join(e.out, "Movies", "Film A (2000)", "Film A (2000).mkv")
			if err := rs.markPlaced(id, Output{Path: placed, Size: int64(len(data)), TitleID: id}, strings.HasPrefix(how, "copied")); err != nil {
				t.Fatal(err)
			}
			if how != "not there" {
				if err := os.MkdirAll(filepath.Dir(placed), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(placed, data, 0o644); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(how, "not deleted") {
					_ = os.Remove(file)
				}
			}
			after := e.crash(t)
			after.run(t)
			if j := after.waitHistory(t, fpIs("fp-a")); j.Stage != StageDone || len(j.Outputs) != 1 || j.Outputs[0].Path != placed {
				t.Fatalf("%s %s %+v", j.Stage, j.Error, j.Outputs)
			}
			e.inLibrary(t, "Film A (2000).mkv")
		})
	}
}

// A copy that hangs in the library cannot end when it is cancelled. The next
// start does not carry it on all the same.
func TestCancelACopyThatHangs(t *testing.T) {
	e := films(t)
	e.otherDisk(t)
	release := e.holdCopies()
	e.run(t)
	e.insert(t, "fp-a", "FILM_A")
	a := e.waitApart(t, "fp-a")
	part := filepath.Join(e.out, "Movies", "Film A (2000)", "Film A (2000).mkv.part")
	if err := os.MkdirAll(filepath.Dir(part), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(part, 0o644); err != nil { // nobody reads it
		t.Fatal(err)
	}
	release()
	eventually(t, "the copy to begin", func() bool { j, _ := e.finishing("fp-a"); return strings.HasPrefix(j.Message, "copying") })
	time.Sleep(20 * time.Millisecond)
	if err := e.m.Cancel(a); err != nil {
		t.Fatal(err)
	}
	after := e.crash(t)
	after.run(t)
	time.Sleep(100 * time.Millisecond)
	if on := after.m.Snapshot().Finishing; len(on) != 0 {
		t.Fatalf("carried on: %s %s", on[0].Stage, on[0].Message)
	}
	f, err := os.Open(part)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if j := e.waitHistory(t, fpIs("fp-a")); j.Stage != StageCancelled {
		t.Fatalf("%s %s", j.Stage, j.Error)
	}
}

// A copy carried on after a restart can be cancelled.
func TestCancelACopyThatIsCarriedOn(t *testing.T) {
	e := films(t)
	e.holdCopies()
	stop := e.run(t)
	e.insert(t, "fp-a", "FILM_A")
	a := e.waitApart(t, "fp-a")
	stop()
	after := e.crash(t)
	after.holdCopies()
	after.run(t)
	eventually(t, "the copy to wait", func() bool { return after.m.Cancel(a) == nil })
	if j := after.waitHistory(t, fpIs("fp-a")); j.Stage != StageCancelled {
		t.Fatalf("%s %s", j.Stage, j.Error)
	}
}

// A job that is over is not marked as one to carry on.
func TestKeepCopyOfAJobThatIsOver(t *testing.T) {
	e := films(t)
	job := testJob(e, "fp-a", "FILM_A")
	job.Ejected = true
	dir := workDir(e.cfg, job)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	job.record = openResume(dir, job, true)
	if err := job.record.begin(job.ID, job.StartedAt); err != nil {
		t.Fatal(err)
	}
	kept := func() bool { st, _ := readResumeState(dir); return st.Interrupted || paused(dir) }
	job.setStage(StageFailed, "failed")
	if e.m.keepCopy(job); kept() {
		t.Fatal("a failed copy is to be carried on")
	}
	job.setStage(StageDelivering, waitingForCopy)
	if e.m.keepCopy(job); !kept() {
		t.Fatal("a copy is not to be carried on")
	}
}

// Discs that were looked at for a title card, in vain, do not need it again.
func TestUnknownDiscsCarryOnAfterARestart(t *testing.T) {
	e := setup(t, movieInfo, byLabel{})
	e.cfg.Metadata.OCR.Enabled = true
	e.m.deps.OCRTools = []string{"/nonexistent/ffmpeg", "/nonexistent/tesseract"}
	e.m.SetConfig(e.cfg)
	e.holdCopies()
	stop := e.run(t)
	e.insert(t, "fp-a", "UNKNOWN_A")
	e.waitApart(t, "fp-a")
	e.insert(t, "fp-b", "UNKNOWN_B")
	e.waitApart(t, "fp-b")
	stop()
	after := e.crash(t)
	after.run(t)
	for _, fp := range []string{"fp-a", "fp-b"} {
		if j := after.waitHistory(t, fpIs(fp)); j.Stage != StageDone || len(j.Outputs) == 0 {
			t.Fatalf("%s: %s %s", fp, j.Stage, j.Error)
		}
	}
}

// ---- disk space ----

// The second file that processing makes needs room as well.
func TestProcessingWaitsForDiskSpace(t *testing.T) {
	e := smallDisk(t, 190e9)
	times := e.rewriting(t)
	e.cfg.PostProcess.CustomExt = "mkv"
	e.m.SetConfig(e.cfg)
	release := e.holdCopies()
	e.run(t)
	e.insertBig(t, "fp-a", "FILM_A")
	e.waitApart(t, "fp-a")
	e.insertBig(t, "fp-b", "FILM_B")
	var b Job
	eventually(t, "the second disc to wait", func() bool {
		b, _ = e.finishing("fp-b")
		return b.WaitingSpace
	})
	if b.Stage != StagePostProcess || b.Message != "waiting for disk space: 50.0 GB free, 70.0 GB needed" {
		t.Fatalf("%s %q", b.Stage, b.Message)
	}
	if p := display(b); p.Word != "QUEUED" {
		t.Fatalf("display says %q", p.Word)
	}
	if _, s := progressLines(b); s != "Waiting for disk space · 0 of 1 copied" {
		t.Fatalf("message says %q", s)
	}
	time.Sleep(10 * spaceEvery)
	if n := times(); n != 1 {
		t.Fatalf("processed %d times", n)
	}
	release()
	for _, fp := range []string{"fp-a", "fp-b"} {
		if j := e.waitHistory(t, fpIs(fp)); j.Stage != StageDone || j.WaitingSpace {
			t.Fatalf("%s: %s %s", fp, j.Stage, j.Error)
		}
	}
}

// When no room is to come, processing is tried: the new file may be smaller.
func TestProcessingWithoutDiskSpace(t *testing.T) {
	e := smallDisk(t, 132e9)
	e.rewriting(t)
	e.run(t)
	e.insertBig(t, "fp-a", "FILM_A")
	if j := e.waitHistory(t, fpIs("fp-a")); j.Stage != StageDone {
		t.Fatalf("%s %s", j.Stage, j.Error)
	}
}

// atWorkWith makes jobs that hold ripped titles of 70 GB.
func atWorkWith(e *env, set ...func(*Job)) []*Job {
	var jobs []*Job
	for i, f := range set {
		j := testJob(e, fmt.Sprintf("fp-%d", i), "")
		j.Stage = StageDelivering
		j.held = map[int]rippedTitle{1: {size: 70e9}}
		if f != nil {
			f(j)
		}
		jobs = append(jobs, j)
		e.m.setFinishing(j, true)
	}
	return jobs
}

func TestRoomComing(t *testing.T) {
	reads := func(j *Job) { j.copiesLast = true }
	stuck := func(j *Job) { j.copiesLast, j.WaitingSpace = true, true }
	waits := func(j *Job) { j.rewriteWaits, j.held[1] = true, rippedTitle{70e9, true} }
	for name, c := range map[string]struct {
		jobs    []func(*Job) // the first one asks
		more    int64
		rewrite bool
		want    bool
	}{
		"its own copies":                         {[]func(*Job){nil}, 60e9, false, true},
		"not that much":                          {[]func(*Job){nil}, 80e9, false, false},
		"its own copies come last":               {[]func(*Job){reads}, 60e9, false, false},
		"another disc's copies":                  {[]func(*Job){reads, nil}, 60e9, false, true},
		"another disc is read on":                {[]func(*Job){reads, reads}, 60e9, false, true},
		"another disc waits for this one":        {[]func(*Job){reads, stuck}, 60e9, false, false},
		"a third one is copied":                  {[]func(*Job){reads, stuck, nil}, 130e9, false, true},
		"processing needs its own":               {[]func(*Job){waits}, 1, true, false},
		"processing waits for another's copy":    {[]func(*Job){waits, nil}, 1, true, true},
		"two wait to be processed":               {[]func(*Job){waits, waits}, 1, true, false},
		"a rip waits behind one to be processed": {[]func(*Job){func(j *Job) { j.held = nil }, waits}, 60e9, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			e := smallDisk(t, 132e9)
			jobs := atWorkWith(e, c.jobs...)
			if err := os.MkdirAll(workDir(e.cfg, jobs[0]), 0o755); err != nil {
				t.Fatal(err)
			}
			if got := e.m.roomComing(jobs[0], c.more, c.rewrite); got != c.want {
				t.Fatalf("%v, want %v", got, c.want)
			}
		})
	}
}

// Of two that wait for each other one goes first.
func TestTwoToBeProcessed(t *testing.T) {
	e := smallDisk(t, 50e9)
	rewrite := func(j *Job) { j.held[1] = rippedTitle{70e9, true} }
	jobs := atWorkWith(e, rewrite, rewrite)
	dir := e.cfg.Workspace
	if _, ok := e.m.mayRewrite(jobs[0], 70e9, dir); ok {
		t.Fatal("did not wait for the other one")
	}
	if _, ok := e.m.mayRewrite(jobs[1], 70e9, dir); !ok {
		t.Fatal("both wait")
	}
	if _, ok := e.m.mayRewrite(jobs[0], 70e9, dir); ok {
		t.Fatal("both go")
	}
}

// All titles have to fit when none is copied before the last is ripped.
func TestCheckSpaceWhenCopiesComeLast(t *testing.T) {
	sel := &selector.Selection{Picks: []selector.Pick{{Title: &makemkv.Title{ID: 1, SizeBytes: 40e9}}, {Title: &makemkv.Title{ID: 2, SizeBytes: 40e9}}}}
	rs := openResume(t.TempDir(), &Job{Fingerprint: "fp"}, true)
	space := func(path string) (int64, uint64, error) {
		if path == "/lib" {
			return 900e9, 2, nil
		}
		return 70e9, 1, nil
	}
	if _, err := checkSpace("/ws", "/lib", sel, rs, 0, usage{}, false, space); err != nil {
		t.Fatal(err)
	}
	if _, err := checkSpace("/ws", "/lib", sel, rs, 0, usage{}, true, space); err == nil || !strings.Contains(err.Error(), "all titles need 84.0 GB") {
		t.Fatal(err)
	}
	if _, err := checkSpace("/ws", "/lib", sel, rs, 0, usage{gives: 40e9}, true, space); err != nil {
		t.Fatal(err)
	}
}

// A disc that needs its title card read waits for no room that only itself
// takes.
func TestDiskSpaceForADiscCopiedLast(t *testing.T) {
	e := smallDisk(t, 132e9)
	e.m.deps.Metadata = byLabel{}
	e.cfg.Metadata.OCR.Enabled = true
	e.m.deps.OCRTools = []string{"/nonexistent/ffmpeg", "/nonexistent/tesseract"}
	e.cfg.Selection.UnidentifiedStrategy = "all"
	e.m.SetConfig(e.cfg)
	e.run(t)
	e.insertBig(t, "fp-a", "FILM_A")
	if j := e.waitHistory(t, fpIs("fp-a")); j.Stage != StageDone {
		t.Fatalf("%s %q", j.Stage, j.Error)
	}
}

// A disc put in after the copy of another one failed, as the library is away,
// waits for it to come back like one put in before.
func TestDiskSpaceAfterACopyFailed(t *testing.T) {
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
	release()
	if j := e.waitHistory(t, fpIs("fp-a")); j.Stage != StageFailed {
		t.Fatalf("copied without a library: %s", j.Stage)
	}
	eventually(t, "the library to be known as away", func() bool { e.m.checkStorage(t.Context()); return e.m.keptForLater() })
	e.insertBig(t, "fp-b", "FILM_B")
	e.waitForRoom(t, "fp-b")
}

func TestWaitingToCopySummary(t *testing.T) {
	j := Job{Stage: StageDelivering, Message: waitingForCopy, Selection: &selector.Selection{Picks: make([]selector.Pick, 2)}, Outputs: make([]Output, 1)}
	if got := progressSummary(j); got != "Waiting to copy · 1 of 2 copied" {
		t.Fatal(got)
	}
	j.Message = "copying title 1 to library"
	if got := progressSummary(j); got != "Copying to library · 1 of 2 copied" {
		t.Fatal(got)
	}
}

// showAndFilm has a show of 15 GB and second GB, and a film of 70 GB, on
// a disk of 132 GB, where post-processing writes second files.
func showAndFilm(t *testing.T, second int64) (e *env, insertShow func()) {
	t.Helper()
	e = smallDisk(t, 132e9)
	friends := theShow
	friends.EpisodeRuntime, friends.Confidence = 22*time.Minute, 1
	e.m.deps.Metadata = byLabel{"FRIENDS_S1_D1": &friends, "FILM_B": film("Film B", 2001, 2)}
	e.rewriting(t)
	work := e.cfg.Workspace
	e.m.space = func(path string) (int64, uint64, error) {
		if !strings.HasPrefix(path, work) {
			return 9000e9, 2, nil
		}
		free := int64(132e9)
		for _, f := range mkvs(work) {
			switch {
			case strings.Contains(f, "fp-b"):
				free -= 70e9
			case strings.Contains(f, "t01"):
				free -= 15e9
			default:
				free -= second * 1e9
			}
		}
		return free, 1, nil
	}
	return e, func() {
		t.Helper()
		info := tvInfo + "TINFO:1,11,0,\"15000000000\"\nTINFO:2,11,0,\"" + fmt.Sprint(second) + "000000000\"\n"
		if err := os.WriteFile(e.info, []byte(info), 0o644); err != nil {
			t.Fatal(err)
		}
		e.drv.insert("fp-a", "FRIENDS_S1_D1")
	}
}

// Discs that are carried on after a restart take turns: the first one does not
// wait for room that one behind it is to make.
func TestRoomAfterARestart(t *testing.T) {
	e, insertShow := showAndFilm(t, 15)
	e.holdCopies()
	stop := e.run(t)
	insertShow()
	e.waitApart(t, "fp-a")
	e.insertBig(t, "fp-b", "FILM_B")
	eventually(t, "the film to wait for room", func() bool { b, _ := e.finishing("fp-b"); return b.WaitingSpace })
	stop()
	space := e.m.space
	e.m = New(e.m.deps)
	e.m.space = space
	e.run(t)
	for _, fp := range []string{"fp-a", "fp-b"} {
		if j := e.waitHistory(t, fpIs(fp)); j.Stage != StageDone {
			t.Fatalf("%s: %s %s", fp, j.Stage, j.Error)
		}
	}
}

// Nor does a kept rip wait for others that are only copied after it, or never.
func TestRoomWhenTheLibraryIsBack(t *testing.T) {
	e, insertShow := showAndFilm(t, 32)
	release := e.holdCopies()
	e.run(t)
	e.insertBig(t, "fp-b", "FILM_B")
	if err := e.m.Cancel(e.waitApart(t, "fp-b")); err != nil { // its rip stays
		t.Fatal(err)
	}
	e.waitHistory(t, fpIs("fp-b"))
	insertShow()
	e.waitApart(t, "fp-a")
	_ = os.RemoveAll(e.out)
	if err := os.WriteFile(e.out, nil, 0o644); err != nil { // no folder
		t.Fatal(err)
	}
	release()
	if j := e.waitHistory(t, fpIs("fp-a")); j.Stage != StageFailed {
		t.Fatalf("copied without a library: %s", j.Stage)
	}
	e.m.checkStorage(t.Context())
	if err := os.Remove(e.out); err != nil {
		t.Fatal(err)
	}
	e.m.checkStorage(t.Context())
	eventually(t, "both episodes", func() bool { return len(mkvs(e.out)) == 2 && !e.m.redelivering.Load() })
}

// A drive that was switched off and on during the wait may have another disc.
func TestDiscReplacedWhileWaitingForDiskSpace(t *testing.T) {
	e := smallDisk(t, 132e9)
	e.m.deps.Metadata = byLabel{"FILM_A": film("Film A", 2000, 1), "FILM_B": film("Film B", 2001, 2), "FILM_C": film("Film C", 2002, 3)}
	e.m.SetConfig(e.cfg)
	release := e.holdCopies()
	e.run(t)
	e.insertBig(t, "fp-a", "FILM_A")
	e.waitApart(t, "fp-a")
	e.insertBig(t, "fp-b", "FILM_B")
	e.waitForRoom(t, "fp-b")
	e.insertBig(t, "fp-c", "FILM_C")
	release()
	if j := e.waitHistory(t, fpIs("fp-b")); j.Stage != StageFailed || !strings.Contains(j.Error, "disc was replaced") {
		t.Fatalf("%s %s", j.Stage, j.Error)
	}
	if j := e.waitHistory(t, fpIs("fp-c")); j.Stage != StageDone {
		t.Fatalf("%s %s", j.Stage, j.Error)
	}
	e.inLibrary(t, "Film A (2000).mkv", "Film C (2002).mkv")
}

// A correction that is taken back, or cannot be made, gives a disc no episodes
// that the next disc has got meanwhile.
func TestSeasonAndBackDuringTheCopy(t *testing.T) {
	for _, how := range []string{"taken back", "failed"} {
		t.Run(how, func(t *testing.T) {
			e, _ := sonarrEnv(t, sonarrOpts{})
			release := e.holdCopies()
			e.run(t)
			e.insertShow(t, "fp-1", "FRIENDS_S1_D1")
			a := e.waitApart(t, "fp-1")
			e.correct(t, a, asFriends(2))
			e.insertShow(t, "fp-2", "FRIENDS_S1_D2")
			e.waitApart(t, "fp-2")
			if how == "taken back" {
				e.correct(t, a, asFriends(1))
				release()
				e.wantEpisodes(t, "fp-1", 3, 4)
				e.wantEpisodes(t, "fp-2", 1, 2)
				return
			}
			s, _ := e.finishing("fp-1")
			dest, err := destPath(e.cfg, e.m.rt.Load(), s, s.Selection.Picks[0], ".mkv", false)
			if err != nil {
				t.Fatal(err)
			}
			show := filepath.Dir(filepath.Dir(dest))
			if err := os.MkdirAll(show, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(show, "Season 02"), nil, 0o644); err != nil { // no folder
				t.Fatal(err)
			}
			release()
			j := e.waitHistory(t, fpIs("fp-1"))
			if w := strings.Join(j.Warnings, "|"); !strings.Contains(w, "another disc has the same episodes") {
				t.Fatalf("%s %v %s", j.Stage, episodes(j), w)
			}
			for _, o := range j.Outputs {
				if o.Import == "imported" {
					t.Fatalf("imported %s", o.Path)
				}
			}
			e.wantEpisodes(t, "fp-2", 1, 2)
			e.wantNext(t, 3, 1)
		})
	}
}

// A finished film that was taken for a show leaves the show's season.
func TestShowAndBackToAFilm(t *testing.T) {
	e, _ := sonarrEnv(t, sonarrOpts{})
	e.m.deps.Metadata = byLabel{"SOME_FILM": film("Some Film", 2000, 9)}
	e.m.SetConfig(e.cfg)
	release := e.holdCopies()
	e.run(t)
	e.insertShow(t, "fp-1", "SOME_FILM")
	id := e.waitApart(t, "fp-1")
	e.correct(t, id, asFriends(1))
	e.wantNext(t, 3)
	release()
	e.waitHistory(t, fpIs("fp-1"))
	e.correct(t, id, ReviewEdit{Kind: metadata.KindMovie, Title: "Some Film", Year: 2000, TMDBID: 9})
	e.wantNext(t, 1)
}
