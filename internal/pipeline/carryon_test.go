package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/drive"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/store"
)

// start runs the service. What it returns stops it and makes a new one, as a
// restart does.
func (e *env) start(t *testing.T) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	m, stopped := e.m, make(chan struct{})
	go func() { _ = m.Run(ctx); close(stopped) }()
	e.waitDrives(t, "/dev/fake0")
	return func() {
		t.Helper()
		cancel()
		<-stopped
		e.m = New(e.m.deps)
	}
}

// holdScans makes scans wait until what it returns is called.
func holdScans(t *testing.T) (release func()) {
	t.Helper()
	hold := filepath.Join(t.TempDir(), "hold")
	if err := os.WriteFile(hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_HOLD", hold)
	return func() { _ = os.Remove(hold) }
}

// slowRips makes every title take a second. It returns those begun so far.
func slowRips(t *testing.T) func() string {
	t.Helper()
	log := filepath.Join(t.TempDir(), "rips")
	t.Setenv("FAKE_LOG", log)
	t.Setenv("FAKE_SLOW", "1")
	return ripsIn(log)
}

func (e *env) nextDisc(t *testing.T, mode string) {
	t.Helper()
	if err := e.m.NextDisc("/dev/fake0", mode); err != nil {
		t.Fatal(err)
	}
}

func (e *env) ripAs(t *testing.T, id string, as *ReviewEdit, labels ...TitleLabel) {
	t.Helper()
	if as != nil { // labelling adds the episodes to it
		own := *as
		as = &own
	}
	if err := e.m.SubmitLabels(id, LabelDecision{Action: "rip", Labels: labels, Identity: as}); err != nil {
		t.Fatal(err)
	}
}

// job is the drive's job, if it is not over.
func (e *env) job() Job {
	if d := e.m.Snapshot().Drives; len(d) > 0 && d[0].Job != nil && !d[0].Job.Stage.Terminal() {
		return *d[0].Job
	}
	return Job{}
}

func (e *env) waitScan(t *testing.T) Job {
	t.Helper()
	eventually(t, "a scan", func() bool { return e.job().Stage == StageScanning })
	return e.job()
}

// takeOut is a person taking the disc out.
func (d *fakeDrive) takeOut() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.status, d.fp, d.label = drive.TrayOpen, "", ""
}

var otherFilm = ReviewEdit{Kind: metadata.KindMovie, Title: "Other Film", Year: 2002, TMDBID: 121}

// A title corrected during a rip is still the one that is imported after the
// rip was cut short.
func TestCutShortKeepsCorrectedTitle(t *testing.T) {
	correct := func(t *testing.T, e *env) Job {
		t.Helper()
		e.drv.insert("fp-friends-1", "FRIENDS_S1_D1")
		j := e.waitRipping(t)
		if _, msg, err := e.m.CorrectTitle(context.Background(), j.ID, ReviewEdit{Kind: metadata.KindTV, Title: "Coupling", Season: 1, TVDBID: 7}); err != nil || msg != "Will be imported as Coupling S01" {
			t.Fatalf("%q %v", msg, err)
		}
		return j
	}
	for name, cut := range map[string]func(t *testing.T, e *env) Job{
		"restart": func(t *testing.T, e *env) Job {
			rips := slowRips(t)
			stop := e.start(t)
			j := correct(t, e)
			eventually(t, "the second title", func() bool { return rips() == "1,2" })
			stop()
			e.start(t)
			return j
		},
		"restart twice": func(t *testing.T, e *env) Job {
			rips := slowRips(t)
			stop := e.start(t)
			j := correct(t, e)
			eventually(t, "the second title", func() bool { return rips() == "1,2" })
			stop()
			release := holdScans(t)
			stop = e.start(t)
			if s := e.waitScan(t); s.ID != j.ID || s.PendingTitle != "Coupling S01" {
				t.Fatalf("scanned as %s (was %s), to be %q", s.ID, j.ID, s.PendingTitle)
			}
			stop()
			release()
			e.start(t)
			return j
		},
		"drive": func(t *testing.T, e *env) Job {
			dropOnTitle(t, e)
			t.Setenv("FAKE_SLOW", "1")
			e.start(t)
			j := correct(t, e)
			e.waitRetries(t, "fp-friends-1", 1)
			t.Setenv("FAKE_FAIL_TITLE", "")
			e.drv.setGone(false)
			return j
		},
		"drive and restart": func(t *testing.T, e *env) Job {
			dropOnTitle(t, e)
			t.Setenv("FAKE_SLOW", "1")
			stop := e.start(t)
			j := correct(t, e)
			e.waitRetries(t, "fp-friends-1", 1)
			t.Setenv("FAKE_FAIL_TITLE", "")
			stop()
			e.drv.setGone(false)
			e.start(t)
			return j
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, _, _ := titleEnv(t, tvInfo, fakeProvider{friends()})
			was := cut(t, e)
			j := e.waitHistory(t, func(Job) bool { return true })
			if j.ID != was.ID || j.Stage != StageDone || len(j.Outputs) != 2 || !strings.Contains(j.Outputs[0].Path, "Coupling") {
				t.Fatalf("%s (was %s): stage=%s err=%s outputs=%+v", j.ID, was.ID, j.Stage, j.Error, j.Outputs)
			}
		})
	}
}

// So it is when only the import was left to do.
func TestCorrectedTitleWithTheDiscOut(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrixID()})
	e.drv.insert("fp-matrix", "THE_MATRIX")
	job, err := e.m.ScanOnly(context.Background(), "/dev/fake0")
	if err != nil {
		t.Fatal(err)
	}
	e.drv.takeOut()
	ws := filepath.Join(e.cfg.RipDir(), "fp-matrix")
	ripped := filepath.Join(ws, "Disc_t00.mkv")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ripped, []byte("movie"), 0o644); err != nil {
		t.Fatal(err)
	}
	as := otherFilm
	job.Ejected, job.DryRun, job.titleChange = true, false, &as
	rs := openResume(ws, job, true)
	if err := rs.markRipped(job.Selection.Picks[0].Title.ID, ripped); err != nil {
		t.Fatal(err)
	}
	if err := markInterrupted(ws, job.Snapshot()); err != nil {
		t.Fatal(err)
	}
	e.start(t)
	if j := e.waitDone(t); j.ID != job.ID || j.Stage != StageDone || len(j.Outputs) != 1 || !strings.Contains(j.Outputs[0].Path, "Other Film (2002)") {
		t.Fatalf("stage=%s err=%s outputs=%+v", j.Stage, j.Error, j.Outputs)
	}
}

// Labels carried over keep the names of the episodes.
func TestRestartKeepsEpisodeNames(t *testing.T) {
	e := manualEnv(t, tvInfo)
	e.m.deps.Metadata = fakeProvider{friends()}
	e.m.SetConfig(e.cfg)
	rips := slowRips(t)
	stop := e.start(t)
	e.drv.insert("fp-friends-1", "FRIENDS_S1_D1")
	e.ripAs(t, e.waitStage(t, StageLabelling).ID, nil,
		TitleLabel{TitleID: 1, Kind: LabelEpisode, Season: 1, Episode: 2, Rip: true},
		TitleLabel{TitleID: 2, Kind: LabelEpisode, Season: 1, Episode: 1, Rip: true})
	eventually(t, "the second title", func() bool { return rips() == "2,1" })
	stop()
	e.start(t)
	j := e.waitDone(t)
	if j.Stage != StageDone || len(j.Outputs) != 2 || rips() != "2,1,1" {
		t.Fatalf("stage=%s err=%s rips=%s", j.Stage, j.Error, rips())
	}
	for _, o := range j.Outputs {
		if !strings.Contains(o.Path, "S01E01 - Pilot") && !strings.Contains(o.Path, "S01E02 - The One with the Sonogram") {
			t.Fatalf("imported as %s", o.Path)
		}
	}
}

// labelledAndCut has a disc labelled by hand, and its rip cut short.
func labelledAndCut(t *testing.T) (e *env, id string) {
	t.Helper()
	e = manualEnv(t, movieInfo)
	e.cfg.Mode = "auto"
	e.m.SetConfig(e.cfg)
	rips := slowRips(t)
	stop := e.start(t)
	e.nextDisc(t, "label")
	e.drv.insert("fp-matrix", "THE_MATRIX")
	id = e.waitStage(t, StageLabelling).ID
	e.ripAs(t, id, &otherFilm, TitleLabel{TitleID: 0, Kind: LabelMain, Rip: true}, TitleLabel{TitleID: 2, Kind: LabelTrailer, Rip: true})
	eventually(t, "the second title", func() bool { return rips() == "0,2" })
	stop()
	return e, id
}

// Cancel ends a rip that was carried on: nothing of it is left to carry on
// the next time.
func TestCancelEndsThePause(t *testing.T) {
	e, id := labelledAndCut(t)
	release := holdScans(t)
	e.start(t)
	if j := e.waitScan(t); j.ID != id || !j.Manual {
		t.Fatalf("scanned as %s (was %s), manual %v", j.ID, id, j.Manual)
	}
	if err := e.m.Cancel(id); err != nil {
		t.Fatal(err)
	}
	if j := e.waitDone(t); j.ID != id || j.Stage != StageCancelled {
		t.Fatalf("%s: %s", j.ID, j.Stage)
	}
	release()
	t.Setenv("FAKE_SLOW", "")
	eventually(t, "a new scan", func() bool { return e.m.Rescan("/dev/fake0") == nil })
	j := e.waitHistory(t, func(j Job) bool { return j.ID != id })
	if j.Stage != StageDone || j.Manual || j.Labelled || len(j.Outputs) != 1 {
		t.Fatalf("stage=%s err=%s outputs=%+v", j.Stage, j.Error, j.Outputs)
	}
}

// "Label next disc" asks for labels, also for a disc that had some when its
// rip was cut short. That it asked outlives another restart.
func TestLabelNextDiscAsksAgain(t *testing.T) {
	e, id := labelledAndCut(t)
	e.drv.takeOut()
	stop := e.start(t)
	e.nextDisc(t, "label")
	e.drv.insert("fp-matrix", "THE_MATRIX")
	if j := e.waitStage(t, StageLabelling); j.ID != id {
		t.Fatalf("asks as %s, was %s", j.ID, id)
	}
	stop()
	e.start(t)
	if j := e.waitStage(t, StageLabelling); j.ID != id {
		t.Fatalf("asks as %s, was %s", j.ID, id)
	}
	t.Setenv("FAKE_SLOW", "")
	third := ReviewEdit{Kind: metadata.KindMovie, Title: "Third Film", Year: 2003, TMDBID: 122}
	e.ripAs(t, id, &third, TitleLabel{TitleID: 0, Kind: LabelMain, Rip: true})
	if j := e.waitDone(t); j.ID != id || j.Stage != StageDone || len(j.Outputs) != 1 || !strings.Contains(j.Outputs[0].Path, "Third Film") {
		t.Fatalf("stage=%s err=%s outputs=%+v", j.Stage, j.Error, j.Outputs)
	}
}

// A disc that waits for labels still does after a restart, also when an
// earlier rip of it was cut short that had none. The labels win over a title
// corrected before.
func TestLabellingAfterACutRip(t *testing.T) {
	e, _, _ := titleEnv(t, movieInfo, fakeProvider{matrixID()})
	l := listen(t, e)
	rips := slowRips(t)
	stop := e.start(t)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	id := e.waitRipping(t).ID
	eventually(t, "a title", func() bool { return rips() == "0" })
	if _, _, err := e.m.CorrectTitle(context.Background(), id, otherFilm); err != nil {
		t.Fatal(err)
	}
	stop()
	e.drv.takeOut()
	stop = e.start(t)
	e.nextDisc(t, "label")
	e.drv.insert("fp-matrix", "THE_MATRIX")
	e.waitStage(t, StageLabelling)
	ws, asked := filepath.Join(e.cfg.RipDir(), "fp-matrix"), time.Now()
	stop()
	if st := readResume(t, ws); st.Updated.Before(asked) { // it is removed when it is old
		t.Fatalf("kept since %v, asked at %v", st.Updated, asked)
	}
	e.start(t)
	j := e.waitStage(t, StageLabelling)
	if j.ID != id || rips() != "0" {
		t.Fatalf("%s (was %s), ripped %s", j.ID, id, rips())
	}
	t.Setenv("FAKE_SLOW", "")
	third := ReviewEdit{Kind: metadata.KindMovie, Title: "Third Film", Year: 2003, TMDBID: 122}
	e.ripAs(t, id, &third, TitleLabel{TitleID: 0, Kind: LabelMain, Rip: true})
	if j = e.waitDone(t); j.Stage != StageDone || len(j.Outputs) != 1 || !strings.Contains(j.Outputs[0].Path, "Third Film") {
		t.Fatalf("stage=%s err=%s outputs=%+v", j.Stage, j.Error, j.Outputs)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, ev := range l.events {
		if ev.JobID != "" && ev.JobID != id {
			t.Fatalf("%s sent for %s, not %s", ev.Type, ev.JobID, id)
		}
	}
}

// A disc that is to be ripped once more still is when the restart comes
// during its scan.
func TestRestartWhileScanningAgain(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrixID()})
	if err := e.st.MarkDisc(store.DiscRecord{Fingerprint: "fp-matrix", Title: "The Matrix"}); err != nil {
		t.Fatal(err)
	}
	e.cfg.Eject.OnSuccess = false
	e.m.SetConfig(e.cfg)
	release := holdScans(t)
	stop := e.start(t)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	eventually(t, "a disc that is ripped already", func() bool { return e.m.Snapshot().Drives[0].Ignored })
	if err := e.m.Rescan("/dev/fake0"); err != nil {
		t.Fatal(err)
	}
	id := e.waitScan(t).ID
	stop()
	release()
	e.start(t)
	if j := e.waitDone(t); j.ID != id || j.Stage != StageDone || len(j.Outputs) != 1 {
		t.Fatalf("%s (was %s): stage=%s err=%s", j.ID, id, j.Stage, j.Error)
	}
}

// A run for TheDiscDB leaves the rip that was cut short alone.
func TestReadForTheDiscDBKeepsThePause(t *testing.T) {
	e, id := labelledAndCut(t)
	e.drv.takeOut()
	release := holdScans(t)
	stop := e.start(t)
	e.nextDisc(t, "contribute")
	e.drv.insert("fp-matrix", "THE_MATRIX")
	if j := e.waitScan(t); j.ID == id || !j.Contribute || j.Manual {
		t.Fatalf("scanned as %s, contribute %v, manual %v", j.ID, j.Contribute, j.Manual)
	}
	stop()
	release()
	t.Setenv("FAKE_SLOW", "")
	e.start(t)
	if j := e.waitDone(t); j.ID != id || j.Stage != StageDone || len(j.Outputs) != 2 || !strings.Contains(j.Outputs[0].Path, "Other Film") {
		t.Fatalf("%s (was %s): stage=%s err=%s outputs=%+v", j.ID, id, j.Stage, j.Error, j.Outputs)
	}
}

// Two names for one drive, one of them there only later: its disc is ripped
// once.
func TestLateDriveIsKnownByItsPort(t *testing.T) {
	e, h := hotplugEnv(t)
	d := h.add("/dev/sr0", "usb2/2-1.3")
	var there atomic.Bool
	open := e.m.deps.OpenDrive
	e.m.deps.OpenDrive = func(p string) (drive.Drive, error) {
		if p == "/dev/sr0" && !there.Load() {
			return nil, os.ErrNotExist
		}
		return open(p)
	}
	port := e.m.deps.Port
	e.m.deps.Port = func(p string) string {
		if p == "/dev/sr0" && !there.Load() {
			return ""
		}
		return port(p)
	}
	e.cfg.Drives = []string{"/dev/sr0"}
	e.m.SetConfig(e.cfg)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go e.m.Run(ctx)
	e.waitDrives(t, "/dev/sr0")
	r, err := e.m.runner("/dev/sr0")
	if err != nil {
		t.Fatal(err)
	}
	if at := r.at(); at != "" {
		t.Fatalf("at %q", at)
	}
	there.Store(true)
	eventually(t, "the port", func() bool { return r.at() == "usb2/2-1.3" })
	d.insert("fp-matrix", "THE_MATRIX")
	if j := e.waitDone(t); j.port != "" && j.port != "usb2/2-1.3" {
		t.Fatalf("job at %q", j.port)
	}
}

// What is to happen to the next disc counts from when it was chosen, however
// long the drive has been away.
func TestNextDiscOnADriveThatIsAway(t *testing.T) {
	e := setup(t, movieInfo, nil)
	e.start(t)
	e.drv.setGone(true)
	r, err := e.m.runner("/dev/fake0")
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "a drive that is away", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.lastErr == "" {
			return false
		}
		r.lostAt = time.Now().Add(-2 * lostFor)
		return true
	})
	e.waitBusy(t, "")
	e.nextDisc(t, "label")
	e.waitBusy(t, "drive not responding")
	r.mu.Lock()
	r.nextAt = r.nextAt.Add(-2 * lostFor)
	r.mu.Unlock()
	e.waitBusy(t, "")
}

// A disc labelled as a movie and corrected to a TV show is ripped as one,
// also when a restart comes before it is scanned again.
func TestRestartRightAfterRippingAgain(t *testing.T) {
	e, _, _ := titleEnv(t, tvInfo, fakeProvider{friendsMovie(0)})
	slowRips(t)
	stop := e.start(t)
	e.nextDisc(t, "label")
	e.drv.insert("fp-friends", "FRIENDS_S1_D1")
	e.ripAs(t, e.waitStage(t, StageLabelling).ID, &toMovie, TitleLabel{TitleID: 0, Kind: LabelMain, Rip: true})
	j := e.waitRipping(t)
	if _, _, err := e.m.CorrectTitle(context.Background(), j.ID, ReviewEdit{Kind: metadata.KindMovie, Title: "Right Movie", Year: 2001, TMDBID: 2}); err != nil {
		t.Fatal(err)
	}
	if _, msg, err := e.m.CorrectTitle(context.Background(), j.ID, toTV); err != nil || !strings.HasPrefix(msg, "Changed to Friends S01. Ripping") {
		t.Fatalf("%q %v", msg, err)
	}
	stop()
	t.Setenv("FAKE_SLOW", "")
	e.start(t)
	if j := e.waitHistory(t, func(j Job) bool { return j.Stage != StageCancelled }); !isTVDone(j) || len(j.Outputs) != 2 {
		t.Fatalf("stage=%s err=%s as %+v outputs=%+v", j.Stage, j.Error, j.Identity, j.Outputs)
	}
}

// failScans makes scans fail as when MakeMKV cannot open the disc, until
// what it returns is called.
func failScans(t *testing.T, e *env) (mend func()) {
	t.Helper()
	real, err := os.ReadFile(e.info)
	if err != nil {
		t.Fatal(err)
	}
	write := func(data []byte) {
		if err := os.WriteFile(e.info, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write([]byte("MSG:5010,0,0,\"Failed to open disc\",\"Failed to open disc\"\nTCOUNT:0\n"))
	return func() { write(real) }
}

// reinsert puts the disc in again after the drive has seen the tray open.
func (e *env) reinsert(t *testing.T, fp, label string) {
	t.Helper()
	e.drv.takeOut()
	eventually(t, "an open tray", func() bool {
		r, _ := e.m.runner("/dev/fake0")
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.lastState == drive.TrayOpen && r.handled == ""
	})
	e.drv.insert(fp, label)
}

// A labelled disc whose next run cannot read it keeps its labels for when it
// is put in again.
func TestFailedRunKeepsLabels(t *testing.T) {
	done := func(t *testing.T, e *env, id string) {
		t.Helper()
		if j := e.waitJobStage(t, id, StageDone); !j.Labelled && len(j.Labels) == 0 || len(j.Outputs) != 2 || !strings.Contains(j.Outputs[0].Path, "Other Film") {
			t.Fatalf("outputs=%+v", j.Outputs)
		}
		if n := len(e.records(t)); n != 1 {
			t.Fatalf("%d records", n)
		}
	}
	t.Run("scan", func(t *testing.T) {
		e, id := labelledAndCut(t)
		mend := failScans(t, e)
		e.start(t)
		e.waitJobStage(t, id, StageFailed)
		mend()
		t.Setenv("FAKE_SLOW", "")
		e.reinsert(t, "fp-matrix", "THE_MATRIX")
		done(t, e, id)
	})
	t.Run("rip", func(t *testing.T) {
		e, id := labelledAndCut(t)
		t.Setenv("FAKE_FAIL_TITLE", "2")
		e.start(t)
		e.waitJobStage(t, id, StageFailed)
		t.Setenv("FAKE_FAIL_TITLE", "")
		t.Setenv("FAKE_SLOW", "")
		e.reinsert(t, "fp-matrix", "THE_MATRIX")
		done(t, e, id)
	})
}

// A title corrected while the disc is scanned once more leaves its labels as
// they are.
func TestCorrectTitleDuringTheSecondScan(t *testing.T) {
	e, _, _ := titleEnv(t, movieInfo, fakeProvider{matrixID()})
	rips := slowRips(t)
	stop := e.start(t)
	e.nextDisc(t, "label")
	e.drv.insert("fp-matrix", "THE_MATRIX")
	id := e.waitStage(t, StageLabelling).ID
	e.ripAs(t, id, &ReviewEdit{Kind: metadata.KindMovie, Title: "Wrong Movie", Year: 2000, TMDBID: 1},
		TitleLabel{TitleID: 1, Kind: LabelMain, Rip: true}, TitleLabel{TitleID: 2, Kind: LabelTrailer, Rip: true})
	eventually(t, "the second title", func() bool { return rips() == "1,2" })
	stop()
	release := holdScans(t)
	e.start(t)
	e.waitScan(t)
	if _, msg, err := e.m.CorrectTitle(context.Background(), id, ReviewEdit{Kind: metadata.KindMovie, Title: "Right Movie", Year: 2001, TMDBID: 2}); err != nil || msg != "Will be imported as Right Movie (2001)" {
		t.Fatalf("%q %v", msg, err)
	}
	t.Setenv("FAKE_SLOW", "")
	release()
	if j := e.waitJobStage(t, id, StageDone); j.Identity.TMDBID != 2 || len(j.Outputs) != 2 || rips() != "1,2,2" {
		t.Fatalf("as %+v, rips=%s, outputs=%+v", j.Identity, rips(), j.Outputs)
	}
}

// A disc that asks for labels after its title was corrected starts from the
// corrected title.
func TestLabellingStartsFromTheCorrectedTitle(t *testing.T) {
	e, _, _ := titleEnv(t, movieInfo, fakeProvider{matrixID()})
	slowRips(t)
	stop := e.start(t)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	id := e.waitRipping(t).ID
	if _, _, err := e.m.CorrectTitle(context.Background(), id, ReviewEdit{Kind: metadata.KindMovie, Title: "Right Movie", Year: 2001, TMDBID: 2}); err != nil {
		t.Fatal(err)
	}
	stop()
	e.cfg.Mode = "manual"
	e.m.SetConfig(e.cfg)
	e.start(t)
	if j := e.waitStage(t, StageLabelling); j.ID != id || j.Identity.Title != "Right Movie" {
		t.Fatalf("%s (was %s) as %+v", j.ID, id, j.Identity)
	}
	t.Setenv("FAKE_SLOW", "")
	e.ripAs(t, id, nil, TitleLabel{TitleID: 0, Kind: LabelMain, Rip: true})
	if j := e.waitJobStage(t, id, StageDone); j.Identity.TMDBID != 2 {
		t.Fatalf("imported as %+v", j.Identity)
	}
}

// waitingForDrive has a rip cut short by its drive, which is still away.
func waitingForDrive(t *testing.T) (*env, string) {
	t.Helper()
	e, _, _ := titleEnv(t, tvInfo, fakeProvider{friends()})
	dropOnTitle(t, e)
	e.start(t)
	e.drv.insert("fp-friends-1", "FRIENDS_S1_D1")
	eventually(t, "a job that waits for its drive", func() bool { return e.job().Message == "waiting for drive" })
	t.Setenv("FAKE_FAIL_TITLE", "")
	return e, e.job().ID
}

// flicker is a drive that is back and still looks for its disc.
func (e *env) flicker(t *testing.T) {
	t.Helper()
	e.drv.setStatus(drive.NotReady)
	e.drv.setGone(false)
	eventually(t, "a drive that is not ready", func() bool {
		r, _ := e.m.runner("/dev/fake0")
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.lastState == drive.NotReady && r.lastErr == ""
	})
	e.drv.setStatus(drive.DiscOK)
}

// Cancel ends a job that waits for its drive. The disc is left alone when
// the drive is back, until a person asks for it.
func TestCancelWhileTheDriveIsAway(t *testing.T) {
	e, id := waitingForDrive(t)
	if err := e.m.Cancel(id); err != nil {
		t.Fatal(err)
	}
	if j := e.waitJobStage(t, id, StageCancelled); j.Error != "" {
		t.Fatalf("err=%s", j.Error)
	}
	e.waitFinalized(t, id)
	if paused(filepath.Join(e.cfg.RipDir(), "fp-friends-1")) {
		t.Fatal("still paused")
	}
	e.flicker(t)
	time.Sleep(10 * driveWatchEvery)
	if j := e.job(); j.ID != "" {
		t.Fatalf("%s runs: %s", j.ID, j.Stage)
	}
	if err := e.m.Cancel(id); err == nil && len(e.records(t)) != 1 {
		t.Fatal("cancelled twice")
	}
	if err := e.m.Rescan("/dev/fake0"); err != nil {
		t.Fatal(err)
	}
	if j := e.waitHistory(t, func(j Job) bool { return j.ID != id }); j.Stage != StageDone || len(j.Outputs) != 2 {
		t.Fatalf("stage=%s err=%s", j.Stage, j.Error)
	}
}

// The same goes for a disc that was being ripped when it was cancelled.
func TestCancelledDiscIsLeftAlone(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrixID()})
	rips := slowRips(t)
	e.start(t)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	id := e.waitRipping(t).ID
	eventually(t, "a title", func() bool { return rips() == "0" })
	if err := e.m.Cancel(id); err != nil {
		t.Fatal(err)
	}
	e.waitFinalized(t, id)
	e.drv.setGone(true)
	eventually(t, "a drive that is away", func() bool { return e.m.Snapshot().Drives[0].LastError != "" })
	e.flicker(t)
	time.Sleep(10 * driveWatchEvery)
	if j := e.job(); j.ID != "" {
		t.Fatalf("%s runs: %s", j.ID, j.Stage)
	}
	time.Sleep(2 * driveSettle)
	t.Setenv("FAKE_SLOW", "")
	e.reinsert(t, "fp-matrix", "THE_MATRIX")
	if j := e.waitHistory(t, func(j Job) bool { return j.ID != id }); j.Stage != StageDone {
		t.Fatalf("stage=%s err=%s", j.Stage, j.Error)
	}
}

// A job that waits for its drive has a page, and its title can be changed.
func TestCorrectTitleWhileTheDriveIsAway(t *testing.T) {
	for _, restart := range []bool{false, true} {
		e, id := waitingForDrive(t)
		if j, ok := e.m.Job(id); !ok || j.Stage.Terminal() {
			t.Fatalf("no page: %v %s", ok, j.Stage)
		}
		if _, msg, err := e.m.CorrectTitle(context.Background(), id, ReviewEdit{Kind: metadata.KindTV, Title: "Coupling", Season: 1, TVDBID: 7}); err != nil || msg != "Will be imported as Coupling S01" {
			t.Fatalf("%q %v", msg, err)
		}
		if restart {
			e.m.savePausedJobs()
			if c := pausedJob(e.cfg, "fp-friends-1"); c == nil || c.titleChange == nil {
				t.Fatalf("not saved: %+v", c)
			}
		}
		e.drv.setGone(false)
		if j := e.waitJobStage(t, id, StageDone); j.Identity.Title != "Coupling" || len(j.Outputs) != 2 {
			t.Fatalf("as %+v, outputs=%+v", j.Identity, j.Outputs)
		}
		if n := len(e.m.Snapshot().Recent); n != 1 {
			t.Fatalf("%d jobs", n)
		}
	}
}

// One that switches to titles that are still to be ripped starts over when
// the drive is back.
func TestSwitchKindWhileTheDriveIsAway(t *testing.T) {
	e, id := waitingForDrive(t)
	if _, msg, err := e.m.CorrectTitle(context.Background(), id, toMovie); err != nil || !strings.HasPrefix(msg, "Changed to Friends Movie (2001). Ripping") {
		t.Fatalf("%q %v", msg, err)
	}
	e.waitJobStage(t, id, StageCancelled)
	e.flicker(t)
	if j := e.waitHistory(t, func(j Job) bool { return j.ID != id }); !isMovieDone(j) {
		t.Fatalf("stage=%s err=%s as %+v", j.Stage, j.Error, j.Identity)
	}
}

// hotplugged is a hotplugEnv whose discs are identified and labelled.
func hotplugged(t *testing.T) (*env, *hotplug) {
	t.Helper()
	e, h := hotplugEnv(t)
	e.m.deps.Metadata = fakeProvider{matrixID()}
	e.cfg.Mode = "manual"
	e.m.SetConfig(e.cfg)
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	go e.m.Run(ctx)
	return e, h
}

func (e *env) onDrive(path string) Job {
	for _, d := range e.m.Snapshot().Drives {
		if d.Path == path && d.Job != nil {
			return *d.Job
		}
	}
	return Job{}
}

// A disc that waits for labels does so once, also when its drive comes back
// under another name.
func TestLabellingMovesWithTheDrive(t *testing.T) {
	e, h := hotplugged(t)
	h.add("/dev/sr0", "usb2/2-1.3").insert("fp-matrix", "THE_MATRIX")
	eventually(t, "labelling", func() bool { return e.onDrive("/dev/sr0").Stage == StageLabelling })
	id := e.onDrive("/dev/sr0").ID
	h.remove("/dev/sr0")
	h.add("/dev/sr1", "usb2/2-1.3").insert("fp-matrix", "THE_MATRIX")
	eventually(t, "labelling again", func() bool { return e.onDrive("/dev/sr1").Stage == StageLabelling })
	if j := e.onDrive("/dev/sr1"); j.ID != id {
		t.Fatalf("asks as %s, was %s", j.ID, id)
	}
	e.waitDrives(t, "/dev/sr1")
	e.ripAs(t, id, &otherFilm, TitleLabel{TitleID: 0, Kind: LabelMain, Rip: true})
	if j := e.waitJobStage(t, id, StageDone); len(j.Outputs) != 1 {
		t.Fatalf("outputs=%+v", j.Outputs)
	}
}

// While a disc waits for labels in a drive that is gone for good, it is a
// disc of its own in another one.
func TestLabellingInTwoDrives(t *testing.T) {
	e, h := hotplugged(t)
	h.add("/dev/sr0", "usb2/2-1.3").insert("fp-matrix", "THE_MATRIX")
	eventually(t, "labelling", func() bool { return e.onDrive("/dev/sr0").Stage == StageLabelling })
	id := e.onDrive("/dev/sr0").ID
	e.m.savePausedJobs() // nothing to keep yet
	job := e.m.recentJob(id)
	e.m.savePaused(job, job.Snapshot()) // as an earlier restart did
	h.remove("/dev/sr0")
	h.add("/dev/sr5", "usb1/1-1").insert("fp-matrix", "THE_MATRIX")
	eventually(t, "labelling in the other drive", func() bool { return e.onDrive("/dev/sr5").Stage == StageLabelling })
	other := e.onDrive("/dev/sr5").ID
	if other == id {
		t.Fatal("two jobs with one id")
	}
	e.ripAs(t, other, &otherFilm, TitleLabel{TitleID: 0, Kind: LabelMain, Rip: true})
	if j := e.waitJobStage(t, other, StageDone); len(j.Outputs) != 1 {
		t.Fatalf("outputs=%+v", j.Outputs)
	}
}

// A copy that failed can still be finished after the disc was read again and
// that was cut short and cancelled.
func TestFailedCopySurvivesALaterScan(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrix()})
	stop := e.start(t)
	j, unblock := failedCopy(t, e)
	release := holdScans(t)
	e.reinsert(t, "fp-matrix", "THE_MATRIX")
	e.waitScan(t)
	stop()
	e.start(t)
	later := e.waitScan(t)
	if later.ID == j.ID {
		t.Fatal("the same job")
	}
	if err := e.m.Cancel(later.ID); err != nil {
		t.Fatal(err)
	}
	e.waitFinalized(t, later.ID)
	release()
	unblock()
	if _, err := e.m.RetryDelivery(j.ID); err != nil {
		t.Fatal(err)
	}
	e.waitJobStage(t, j.ID, StageDone)
}

// A title corrected during a rip whose copy then fails is the one that is
// copied later, also after a restart.
func TestCorrectedTitleSurvivesAFailedCopy(t *testing.T) {
	e, radarr, _ := titleEnv(t, movieInfo, fakeProvider{matrix()})
	t.Setenv("FAKE_SLOW", "1")
	stop := e.start(t)
	incoming := filepath.Join(e.out, "_incoming")
	if err := os.WriteFile(incoming, nil, 0o644); err != nil { // mkdir under it fails
		t.Fatal(err)
	}
	e.drv.insert("fp-matrix", "THE_MATRIX")
	id := e.waitRipping(t).ID
	if _, _, err := e.m.CorrectTitle(context.Background(), id, ReviewEdit{Kind: metadata.KindMovie, Title: "Right Movie", Year: 2001, TMDBID: 2}); err != nil {
		t.Fatal(err)
	}
	e.waitJobStage(t, id, StageFailed)
	e.waitFinalized(t, id)
	stop()
	if err := os.Remove(incoming); err != nil {
		t.Fatal(err)
	}
	e.start(t)
	if j := e.waitJobStage(t, id, StageDone); j.Identity.TMDBID != 2 || radarr.item(2) == nil {
		t.Fatalf("imported as %+v", j.Identity)
	}
}

// "TheDiscDB only" that comes through leaves the rip that was cut short.
func TestReadForTheDiscDBKeepsTheRip(t *testing.T) {
	e, id := labelledAndCut(t)
	e.drv.takeOut()
	fakeDisc(e)
	e.cfg.Metadata.TheDiscDB.DiscFolder = "off"
	e.m.SetConfig(e.cfg)
	e.start(t)
	e.nextDisc(t, "contribute")
	e.drv.insert("fp-matrix", "THE_MATRIX")
	if j := e.waitHistory(t, func(j Job) bool { return j.ID != id }); !j.Contribute || j.Stage != StageDone {
		t.Fatalf("contribute=%v stage=%s err=%s", j.Contribute, j.Stage, j.Error)
	}
	t.Setenv("FAKE_SLOW", "")
	e.waitEject(t, 1)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	if j := e.waitJobStage(t, id, StageDone); len(j.Outputs) != 2 {
		t.Fatalf("outputs=%+v", j.Outputs)
	}
}

// A drive that has just come back may say that it is empty. A disc that
// waits for labels in it still does.
func TestLabellingSparesADriveThatIsJustBack(t *testing.T) {
	old := driveSettle
	driveSettle = time.Second
	t.Cleanup(func() { driveSettle = old })
	e := manualEnv(t, movieInfo)
	e.start(t)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	id := e.waitStage(t, StageLabelling).ID
	e.drv.setGone(true)
	e.waitLost("/dev/fake0")
	e.drv.setStatus(drive.NoDisc)
	e.drv.setGone(false)
	time.Sleep(5 * labelTick)
	e.drv.setStatus(drive.DiscOK)
	if j := e.job(); j.ID != id || j.Stage != StageLabelling {
		t.Fatalf("%s %s", j.ID, j.Stage)
	}
	time.Sleep(driveSettle)
	e.drv.takeOut()
	e.waitJobStage(t, id, StageSkipped)
}
