package pipeline

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/drive"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/udf"
)

// longSettle gives a drive that has just come back time to find its disc.
func longSettle(t *testing.T) {
	t.Helper()
	old := driveSettle
	driveSettle = 2 * time.Second
	t.Cleanup(func() { driveSettle = old })
}

var mainTitle = TitleLabel{TitleID: 0, Kind: LabelMain, Rip: true}

// Right after its drive reconnected, the disc that waits for labels is
// changed for another one. That one is not ripped under the first one's name.
func TestDiscChangedWhileLabelling(t *testing.T) {
	longSettle(t)
	for name, decide := range map[string]string{"nobody decides": "", "labelled while it loads": "rip", "left out while it loads": "contribute"} {
		t.Run(name, func(t *testing.T) {
			e := manualEnv(t, movieInfo)
			e.start(t)
			e.drv.insert("fp-matrix", "THE_MATRIX")
			id := e.waitStage(t, StageLabelling).ID
			e.drv.setGone(true)
			e.waitLost("/dev/fake0")
			e.drv.setGone(false)
			e.drv.takeOut()
			time.Sleep(5 * labelTick)
			e.drv.setStatus(drive.NotReady)
			if decide != "" {
				if err := e.m.SubmitLabels(id, LabelDecision{Action: decide, Identity: &ReviewEdit{Kind: metadata.KindMovie, Title: "Other Film", Year: 2002}, Labels: []TitleLabel{mainTitle}}); err != nil {
					t.Fatal(err)
				}
				time.Sleep(3 * labelTick)
			}
			e.drv.insert("fp-other", "OTHER")
			if j := e.waitJobStage(t, id, StageSkipped); j.Message != discRemoved && j.Message != "" {
				t.Fatalf("message=%q", j.Message)
			}
			eventually(t, "the other disc to ask for labels", func() bool { return e.job().Stage == StageLabelling && e.job().Fingerprint == "fp-other" })
			if n := e.drv.ejectCount(); n != 0 {
				t.Fatalf("%d ejects", n)
			}
			if _, ripped := e.st.Disc("fp-matrix"); ripped {
				t.Fatal("the first disc counts as ripped")
			}
		})
	}
}

// Labels sent while the drive looks for its disc are used once it has it.
func TestLabelsWaitForTheDisc(t *testing.T) {
	longSettle(t)
	e := manualEnv(t, movieInfo)
	e.start(t)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	id := e.waitStage(t, StageLabelling).ID
	e.drv.setGone(true)
	e.waitLost("/dev/fake0")
	e.drv.setStatus(drive.NotReady)
	e.drv.setGone(false)
	e.ripAs(t, id, &otherFilm, mainTitle)
	eventually(t, "the wait", func() bool { return e.job().Message == "waiting for drive" })
	e.drv.setStatus(drive.DiscOK)
	if j := e.waitJobStage(t, id, StageDone); len(j.Outputs) != 1 || !strings.Contains(j.Outputs[0].Path, "Other Film") {
		t.Fatalf("outputs=%+v", j.Outputs)
	}
}

// Cancel works between a drive's return under another name and its disc being
// found there.
func TestCancelAfterTheDriveChangedItsName(t *testing.T) {
	e, h := hotplugged(t)
	h.add("/dev/sr0", "usb2/2-1.3").insert("fp-matrix", "THE_MATRIX")
	eventually(t, "labelling", func() bool { return e.onDrive("/dev/sr0").Stage == StageLabelling })
	id := e.onDrive("/dev/sr0").ID
	h.remove("/dev/sr0")
	d := h.add("/dev/sr1", "usb2/2-1.3")
	d.setStatus(drive.NotReady)
	eventually(t, "the move", func() bool { j, _ := e.m.Job(id); return j.Message == "waiting for drive" })
	if err := e.m.Cancel(id); err != nil {
		t.Fatal(err)
	}
	e.waitJobStage(t, id, StageCancelled)
	e.waitFinalized(t, id)
	if paused(filepath.Join(e.cfg.RipDir(), "fp-matrix")) {
		t.Fatal("still paused")
	}
	d.insert("fp-matrix", "THE_MATRIX")
	time.Sleep(20 * driveWatchEvery)
	if j := e.onDrive("/dev/sr1"); j.ID != id || j.Stage != StageCancelled {
		t.Fatalf("%s %s", j.ID, j.Stage)
	}
	if err := e.m.Rescan("/dev/sr1"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "labelling again", func() bool { return e.onDrive("/dev/sr1").Stage == StageLabelling })
}

// A drive that was plugged into another port is still known when it changes
// its name later, and so is what was known of its disc.
func TestDrivePluggedIntoAnotherPort(t *testing.T) {
	replug := func(e *env, h *hotplug, node, port string) hotDrive {
		h.remove(node)
		eventually(t, "a missing drive", func() bool {
			r, _ := e.m.runner(node)
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.lastErr != ""
		})
		h.mu.Lock()
		h.ports[node] = port
		d := h.drives[node]
		h.nodes = append(h.nodes, node)
		h.mu.Unlock()
		d.setGone(false)
		return d
	}
	t.Run("labelling", func(t *testing.T) {
		e, h := hotplugged(t)
		h.add("/dev/sr0", "usb2/2-1.3")
		e.waitDrives(t, "/dev/sr0")
		replug(e, h, "/dev/sr0", "usb2/2-1.4").insert("fp-matrix", "THE_MATRIX")
		eventually(t, "labelling", func() bool { return e.onDrive("/dev/sr0").Stage == StageLabelling })
		id := e.onDrive("/dev/sr0").ID
		h.remove("/dev/sr0")
		h.add("/dev/sr1", "usb2/2-1.4").insert("fp-matrix", "THE_MATRIX")
		eventually(t, "labelling again", func() bool { return e.onDrive("/dev/sr1").Stage == StageLabelling })
		if j := e.onDrive("/dev/sr1"); j.ID != id {
			t.Fatalf("asks as %s, was %s", j.ID, id)
		}
		e.waitDrives(t, "/dev/sr1")
	})
	t.Run("cancelled", func(t *testing.T) {
		e, h := hotplugged(t)
		h.add("/dev/sr0", "usb2/2-1.3").insert("fp-matrix", "THE_MATRIX")
		eventually(t, "labelling", func() bool { return e.onDrive("/dev/sr0").Stage == StageLabelling })
		id := e.onDrive("/dev/sr0").ID
		if err := e.m.Cancel(id); err != nil {
			t.Fatal(err)
		}
		e.waitFinalized(t, id)
		replug(e, h, "/dev/sr0", "usb2/2-1.4")
		time.Sleep(20 * driveWatchEvery)
		if j := e.onDrive("/dev/sr0"); j.ID != id || j.Stage != StageCancelled {
			t.Fatalf("%s %s", j.ID, j.Stage)
		}
	})
}

// What was chosen for a drive is still so when it is back under another name.
func TestChoicesMoveWithTheDrive(t *testing.T) {
	t.Run("label next disc", func(t *testing.T) {
		e, h := hotplugged(t)
		e.cfg.Mode = "auto"
		e.m.SetConfig(e.cfg)
		h.add("/dev/sr0", "usb2/2-1.3")
		e.waitDrives(t, "/dev/sr0")
		if err := e.m.NextDisc("/dev/sr0", "label"); err != nil {
			t.Fatal(err)
		}
		h.remove("/dev/sr0")
		h.add("/dev/sr1", "usb2/2-1.3").insert("fp-matrix", "THE_MATRIX")
		eventually(t, "labelling", func() bool { return e.onDrive("/dev/sr1").Stage == StageLabelling })
	})
	t.Run("eject", func(t *testing.T) {
		e, h := hotplugged(t)
		e.cfg.Mode = "auto"
		e.m.SetConfig(e.cfg)
		sr0 := h.add("/dev/sr0", "usb2/2-1.3")
		e.waitDrives(t, "/dev/sr0")
		if err := e.m.NextDisc("/dev/sr0", "label"); err != nil {
			t.Fatal(err)
		}
		sr0.insert("fp-matrix", "THE_MATRIX")
		eventually(t, "labelling", func() bool { return e.onDrive("/dev/sr0").Stage == StageLabelling })
		id := e.onDrive("/dev/sr0").ID
		h.remove("/dev/sr0")
		if err := e.m.SubmitLabels(id, LabelDecision{Action: "eject"}); err != nil {
			t.Fatal(err)
		}
		e.waitJobStage(t, id, StageSkipped)
		d := h.add("/dev/sr1", "usb2/2-1.3")
		d.insert("fp-matrix", "THE_MATRIX")
		eventually(t, "the eject", func() bool { return d.ejectCount() == 1 })
		if rs := e.records(t); len(rs) != 1 || rs[0].Stage != StageSkipped {
			t.Fatalf("records=%+v", rs)
		}
	})
}

// A title corrected while the disc waits for labels is the one it gets.
func TestCorrectTitleWhileLabelling(t *testing.T) {
	e, _, _ := titleEnv(t, movieInfo, fakeProvider{matrixID()})
	e.cfg.Mode = "manual"
	e.m.SetConfig(e.cfg)
	e.start(t)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	id := e.waitStage(t, StageLabelling).ID
	if _, msg, err := e.m.CorrectTitle(context.Background(), id, ReviewEdit{Kind: metadata.KindMovie, Title: "Right Movie", Year: 2001, TMDBID: 2}); err != nil || msg != "Will be imported as Right Movie (2001)" {
		t.Fatalf("%q %v", msg, err)
	}
	e.ripAs(t, id, &ReviewEdit{Kind: metadata.KindMovie, Title: "Wrong Movie", Year: 2000, TMDBID: 1}, mainTitle)
	if j := e.waitJobStage(t, id, StageDone); j.Identity.TMDBID != 2 {
		t.Fatalf("imported as %+v", j.Identity)
	}
}

// flakyProvider stops answering when broken is set.
type flakyProvider struct {
	fakeProvider
	broken *atomic.Bool
}

func (p flakyProvider) Identify(ctx context.Context, h metadata.Hint, d metadata.DiscHints) (*metadata.Identity, error) {
	if p.broken.Load() {
		return nil, errors.New("no answer")
	}
	return p.fakeProvider.Identify(ctx, h, d)
}

// A rip that is carried on does not depend on its disc being found once more.
func TestCarriedOnWithoutALookup(t *testing.T) {
	var broken atomic.Bool
	e := setup(t, tvInfo, flakyProvider{fakeProvider{friends()}, &broken})
	rips := slowRips(t)
	stop := e.start(t)
	e.drv.insert("fp-friends-1", "FRIENDS_S1_D1")
	id := e.waitRipping(t).ID
	eventually(t, "the second title", func() bool { return rips() == "1,2" })
	stop()
	broken.Store(true)
	e.start(t)
	j := e.waitJobStage(t, id, StageDone)
	if len(j.Outputs) != 2 || rips() != "1,2,2" || !strings.Contains(j.Outputs[1].Path, "S01E02 - The One with the Sonogram") {
		t.Fatalf("rips=%s as %+v outputs=%+v", rips(), j.Identity, j.Outputs)
	}
}

// A correction made while the drive is back under another name but has no disc
// yet is saved for the restart.
func TestCorrectedTitleSavedWithoutADrive(t *testing.T) {
	e, h := hotplugEnv(t)
	e.m.deps.Metadata = fakeProvider{matrixID()}
	e.m.SetConfig(e.cfg)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go e.m.Run(ctx)
	t.Setenv("FAKE_FAIL_TITLE", "0")
	t.Setenv("FAKE_SLOW", "1")
	h.add("/dev/sr0", "usb2/2-1.3").insert("fp-matrix", "THE_MATRIX")
	eventually(t, "a rip", func() bool { return e.onDrive("/dev/sr0").Stage == StageRipping })
	id := e.onDrive("/dev/sr0").ID
	h.remove("/dev/sr0")
	h.add("/dev/sr1", "usb2/2-1.3")
	e.waitDrives(t, "/dev/sr1")
	eventually(t, "the wait", func() bool { j, _ := e.m.Job(id); return j.Message == "waiting for drive" })
	as := otherFilm
	e.m.recentJob(id).set(func(j *Job) { j.titleChange = &as })
	e.m.savePausedJobs()
	if c := pausedJob(e.cfg, "fp-matrix"); c == nil || c.titleChange == nil || c.titleChange.Title != "Other Film" {
		t.Fatalf("saved %+v", c)
	}
}

// A job cancelled just before the service stops is cancelled, not paused.
func TestCancelJustBeforeARestart(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrixID()})
	rips := slowRips(t)
	stop := e.start(t)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	id := e.waitRipping(t).ID
	eventually(t, "a title", func() bool { return rips() == "0" })
	if err := e.m.Cancel(id); err != nil {
		t.Fatal(err)
	}
	stop()
	if pausedJob(e.cfg, "fp-matrix") != nil {
		t.Fatal("paused")
	}
	if rs := e.records(t); len(rs) != 1 || rs[0].ID != id || rs[0].Stage != StageCancelled {
		t.Fatalf("records=%+v", rs)
	}
}

// A disc whose rip was cut short by its drive is on record when another disc
// goes in, and carried on when it is put in again.
func TestAnotherDiscAfterADisconnect(t *testing.T) {
	e, id := waitingForDrive(t)
	e.drv.takeOut()
	e.drv.insert("fp-other", "FRIENDS_S1_D2")
	e.drv.setGone(false)
	if j := e.waitJobStage(t, id, StageFailed); !strings.Contains(j.Error, "Reinsert the disc") {
		t.Fatalf("err=%q", j.Error)
	}
	if j := e.waitHistory(t, func(j Job) bool { return j.ID != id }); j.Fingerprint != "fp-other" || j.Stage != StageDone {
		t.Fatalf("%s %s err=%s", j.Fingerprint, j.Stage, j.Error)
	}
	e.waitEject(t, 1)
	e.drv.insert("fp-friends-1", "FRIENDS_S1_D1")
	if j := e.waitJobStage(t, id, StageDone); len(j.Outputs) != 2 || !strings.Contains(j.Outputs[0].Path, "S01E01") {
		t.Fatalf("outputs=%+v", j.Outputs)
	}
	if n := len(e.records(t)); n != 2 {
		t.Fatalf("%d records", n)
	}
}

// With resuming off, a failed rip leaves nothing to carry on.
func TestFailedRipWithResumeOff(t *testing.T) {
	e := manualEnv(t, movieInfo)
	e.cfg.Output.Resume, e.cfg.Output.KeepWorkspaceOnError = false, true
	e.m.SetConfig(e.cfg)
	t.Setenv("FAKE_FAIL_TITLE", "2")
	e.start(t)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	id := e.waitStage(t, StageLabelling).ID
	e.ripAs(t, id, &otherFilm, mainTitle, TitleLabel{TitleID: 2, Kind: LabelTrailer, Rip: true})
	e.waitJobStage(t, id, StageFailed)
	e.waitFinalized(t, id)
	if ws := filepath.Join(e.cfg.RipDir(), "fp-matrix"); paused(ws) {
		t.Fatal("paused")
	} else if _, err := os.Stat(ws); err != nil {
		t.Fatal(err)
	}
}

// waitStorageCheck waits for the check of the library made at the start. Were
// the library taken away under it, it could report an error after the test
// has said the library is back, and the copy would wait for the next check.
func (e *env) waitStorageCheck(t *testing.T) {
	t.Helper()
	eventually(t, "the first storage check", func() bool { return e.m.storage.get().State != "" })
}

// A rip whose copy failed is still there after its disc was put in again and
// not ripped.
func TestFailedCopySurvivesTheDiscPutInAgain(t *testing.T) {
	for _, action := range []string{"eject", "contribute"} {
		t.Run(action, func(t *testing.T) {
			e := setup(t, movieInfo, fakeProvider{matrix()})
			fakeDisc(e)
			e.cfg.Metadata.TheDiscDB.DiscFolder = "off"
			e.m.SetConfig(e.cfg)
			e.start(t)
			e.waitStorageCheck(t)
			j, unblock := failedCopy(t, e)
			e.nextDisc(t, "label")
			e.reinsert(t, "fp-matrix", "THE_MATRIX")
			again := e.waitStage(t, StageLabelling).ID
			if again == j.ID {
				t.Fatal("the same job")
			}
			if err := e.m.SubmitLabels(again, LabelDecision{Action: action}); err != nil {
				t.Fatal(err)
			}
			e.waitFinalized(t, again)
			unblock()
			eventually(t, "a retry", func() bool { // it may have begun by itself
				_, err := e.m.RetryDelivery(j.ID)
				s, _ := e.m.Record(j.ID)
				return err == nil || s.Stage == StageDone
			})
			assertDelivered(t, e, e.waitJobStage(t, j.ID, StageDone))
		})
	}
}

// The library comes back while the disc of a failed copy is in the drive
// again: it is copied once.
func TestCopyRetriedWhileTheDiscIsReadAgain(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrix()})
	e.start(t)
	e.waitStorageCheck(t)
	j, unblock := failedCopy(t, e)
	e.nextDisc(t, "label")
	e.reinsert(t, "fp-matrix", "THE_MATRIX")
	again := e.waitStage(t, StageLabelling).ID
	unblock()
	if _, err := e.m.RetryDelivery(j.ID); err == nil {
		t.Fatal("copied while the disc is read")
	}
	e.m.setStorage(StorageStatus{State: "error", Path: e.cfg.Output.Path, Error: "gone"})
	e.m.setStorage(StorageStatus{State: "ok", Path: e.cfg.Output.Path})
	time.Sleep(100 * time.Millisecond)
	if err := e.m.SubmitLabels(again, LabelDecision{Action: "eject"}); err != nil {
		t.Fatal(err)
	}
	assertDelivered(t, e, e.waitJobStage(t, j.ID, StageDone))
}

// "TheDiscDB only" chosen while the drive is away waits for it.
func TestReadForTheDiscDBWaitsForTheDrive(t *testing.T) {
	longSettle(t)
	e := manualEnv(t, movieInfo)
	fakeDisc(e)
	read := e.m.deps.ReadDisc
	e.m.deps.ReadDisc = func(p string, want func(udf.File) bool, limit int64) ([]udf.File, map[string][]byte, error) {
		if _, err := e.drv.Status(); err != nil {
			return nil, nil, err
		}
		return read(p, want, limit)
	}
	e.start(t)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	id := e.waitStage(t, StageLabelling).ID
	e.drv.setGone(true)
	e.waitLost("/dev/fake0")
	if err := e.m.SubmitLabels(id, LabelDecision{Action: "contribute", Labels: []TitleLabel{mainTitle}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the wait", func() bool { return e.job().Message == "waiting for drive" })
	e.drv.setGone(false)
	if j := e.waitHistory(t, func(j Job) bool { return j.ID == id }); j.Stage != StageDone {
		t.Fatalf("%s err=%s", j.Stage, j.Error)
	}
}

// The same choice, and the drive is back under another name: asked again.
func TestReadForTheDiscDBInARenamedDrive(t *testing.T) {
	e, h := hotplugged(t)
	h.add("/dev/sr0", "usb2/2-1.3").insert("fp-matrix", "THE_MATRIX")
	eventually(t, "labelling", func() bool { return e.onDrive("/dev/sr0").Stage == StageLabelling })
	id := e.onDrive("/dev/sr0").ID
	h.remove("/dev/sr0")
	if err := e.m.SubmitLabels(id, LabelDecision{Action: "contribute", Labels: []TitleLabel{mainTitle}}); err != nil {
		t.Fatal(err)
	}
	h.add("/dev/sr1", "usb2/2-1.3").insert("fp-matrix", "THE_MATRIX")
	eventually(t, "labelling again", func() bool {
		j := e.onDrive("/dev/sr1")
		return j.Stage == StageLabelling && j.ID == id
	})
}

// A rip that was cut short waits for the import of an earlier rip of the same
// disc. The disc is not ejected as already ripped.
func TestCutRipWaitsForAnEarlierImport(t *testing.T) {
	e, _, sonarr := titleEnv(t, tvInfo, fakeProvider{friends()})
	waits := handoffRetryWaits
	handoffRetryWaits = nil
	t.Cleanup(func() { handoffRetryWaits = waits })
	e.set(t)
	sonarr.set(func() { sonarr.down = true })
	e.start(t)
	e.drv.insert("fp-friends-1", "FRIENDS_S1_D1")
	first := e.waitHistory(t, importFailed).ID
	eventually(t, "a free drive", func() bool { return e.job().ID == "" })
	e.waitEject(t, 1)

	dropOnTitle(t, e)
	e.drv.insert("fp-friends-1", "FRIENDS_S1_D1")
	if err := e.m.Rescan("/dev/fake0"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a job that waits for its drive", func() bool { return e.job().Message == "waiting for drive" })
	t.Setenv("FAKE_FAIL_TITLE", "")
	second := e.job().ID
	sonarr.set(func() { sonarr.down, sonarr.hold = false, true })
	imported := make(chan struct{})
	go func() { _, _ = e.m.RetryImport(context.Background(), first); close(imported) }()
	sonarr.waitStarted(t, 1)

	e.drv.setGone(false)
	time.Sleep(20 * driveWatchEvery)
	if n := e.drv.ejectCount(); n != 1 {
		t.Fatalf("%d ejects during the import", n)
	}
	sonarr.letGo()
	<-imported
	if j := e.waitJobStage(t, second, StageDone); len(j.Outputs) != 2 {
		t.Fatalf("outputs=%+v", j.Outputs)
	}
}

// Stopping during the import of an earlier rip of a disc keeps what the later,
// unfinished one has saved.
func TestStopKeepsTheLaterRip(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrix()})
	rip := func(id string) *Job {
		j := newJob("/dev/fake0", e.m.rt.Load())
		j.ID, j.Fingerprint, j.Stage = id, "fp-matrix", StageHandoff
		return j
	}
	earlier, later := rip("earlier"), rip("later")
	ws := workDir(e.cfg, later)
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := openResume(ws, later, true).begin(later.ID, later.StartedAt); err != nil {
		t.Fatal(err)
	}
	if err := markInterrupted(ws, later.Snapshot()); err != nil {
		t.Fatal(err)
	}
	e.m.setFinishing(earlier, true)
	e.m.savePausedJobs()
	if j, ok := readPaused(ws); !ok || j.ID != "later" {
		t.Fatalf("saved: %+v", j)
	}
}

// A season numbered by the order of its discs keeps that order when another
// disc goes in before the unfinished one.
func TestSeasonAfterAnUnfinishedDisc(t *testing.T) {
	e, _ := waitingForDrive(t)
	e.drv.takeOut()
	e.drv.setGone(false)
	for i, want := range []struct {
		fp          string
		first, next int
	}{{"fp-friends-2", 3, 5}, {"fp-friends-1", 1, 5}, {"fp-friends-3", 5, 7}} {
		e.drv.insert(want.fp, "FRIENDS_S1_D"+want.fp[len("fp-friends-"):])
		j := e.waitHistory(t, func(j Job) bool { return j.Fingerprint == want.fp && j.Stage == StageDone })
		e.waitEject(t, i+1)
		if got := j.Selection.Picks[0].Episode; got != want.first {
			t.Errorf("%s starts at episode %d, want %d", want.fp, got, want.first)
		}
		if got := e.st.NextEpisode(seriesKey(j.Identity), 1); got != want.next {
			t.Errorf("after %s the next episode is %d, want %d", want.fp, got, want.next)
		}
	}
}

// The drive disconnects just when the disc is to be ejected. It is ejected
// once the drive is back, and the drive takes the next one during the import.
func TestDisconnectAtTheEject(t *testing.T) {
	e, app := twoFilms(t)
	app.hold = true
	e.drv.mu.Lock()
	e.drv.ejectErrs = 1
	e.drv.mu.Unlock()
	e.run(t)
	e.insert(t, "fp-a", "WRONG_MOVIE")
	app.waitStarted(t, 1)
	if n := e.drv.ejectCount(); n != 1 {
		t.Fatalf("%d ejects before the import", n)
	}
	e.insert(t, "fp-b", "RIGHT_MOVIE")
	app.waitStarted(t, 2)
	app.letGo()
	for _, title := range []string{"Wrong Movie", "Right Movie"} {
		e.waitHistory(t, titleIs(title))
	}
}
