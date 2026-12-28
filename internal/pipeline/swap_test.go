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
