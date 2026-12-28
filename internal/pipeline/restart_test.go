package pipeline

import (
	"context"
	"encoding/json"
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

func friends() *metadata.Identity {
	return &metadata.Identity{Kind: metadata.KindTV, Title: "Friends", Year: 1994, TMDBID: 1668, EpisodeRuntime: 22 * time.Minute, Confidence: 1, Source: "test",
		Episodes: []metadata.Episode{{Number: 1, Title: "Pilot"}, {Number: 2, Title: "The One with the Sonogram"}}}
}

func readResume(t *testing.T, dir string) resumeState {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, resumeFile))
	if err != nil {
		t.Fatal(err)
	}
	var st resumeState
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

// A restart mid-rip is a pause, not a cancel: nothing is recorded, the
// workspace is kept, and the next start carries on under the same job id,
// reusing the titles already ripped. Only the title in progress is ripped
// again.
func TestRestartMidRipCarriesOnUnderSameID(t *testing.T) {
	e := setup(t, tvInfo, fakeProvider{friends()})
	ripLog := filepath.Join(t.TempDir(), "rips.log")
	t.Setenv("FAKE_LOG", ripLog)
	t.Setenv("FAKE_SLOW", "1")
	ctx, stop := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { _ = e.m.Run(ctx); close(stopped) }()
	e.drv.insert("fp-friends-1", "FRIENDS_S1_D1")

	// Stop the service while title 2 rips.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if data, _ := os.ReadFile(ripLog); strings.Join(strings.Fields(string(data)), ",") == "1,2" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	first := e.m.Snapshot().Drives[0].Job
	if first == nil {
		t.Fatal("no job running")
	}
	stop()
	<-stopped
	if h, _ := e.st.History(0); len(h) != 0 {
		t.Fatalf("a restart was recorded: %s", h)
	}
	ws := filepath.Join(e.cfg.RipDir(), "fp-friends-1")
	if st := readResume(t, ws); !st.Interrupted || st.JobID != first.ID {
		t.Fatalf("resume state = %+v, want interrupted %s", st, first.ID)
	}
	if e.drv.ejectCount() != 0 {
		t.Fatal("a restart ejected the disc")
	}

	// The service starts again with the disc still in.
	t.Setenv("FAKE_SLOW", "")
	e.m = New(e.m.deps)
	ctx2, stop2 := context.WithCancel(context.Background())
	defer stop2()
	go e.m.Run(ctx2)
	j := e.waitDone(t)
	if j.ID != first.ID || j.Stage != StageDone || len(j.Outputs) != 2 {
		t.Fatalf("carried on as %s (want %s): stage=%s outputs=%d err=%s", j.ID, first.ID, j.Stage, len(j.Outputs), j.Error)
	}
	if !j.StartedAt.Equal(first.StartedAt) {
		t.Fatalf("started %v, want the first attempt's %v", j.StartedAt, first.StartedAt)
	}
	if data, _ := os.ReadFile(ripLog); strings.Join(strings.Fields(string(data)), ",") != "1,2,2" {
		t.Fatalf("rips = %q, want title 1 once and title 2 again", data)
	}
	if h, _ := e.st.History(0); len(h) != 1 {
		t.Fatalf("history has %d records, want 1", len(h))
	}
	if _, err := os.Stat(ws); !os.IsNotExist(err) {
		t.Fatalf("workspace not removed after success: %v", err)
	}
}

// A restart early on, before any title is ripped, keeps the workspace too:
// it is no longer mistaken for a stale one.
func TestRestartBeforeFirstTitleKeepsWorkspace(t *testing.T) {
	e := setup(t, tvInfo, fakeProvider{friends()})
	ripLog := filepath.Join(t.TempDir(), "rips.log")
	t.Setenv("FAKE_LOG", ripLog)
	t.Setenv("FAKE_SLOW", "2")
	ctx, stop := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { _ = e.m.Run(ctx); close(stopped) }()
	e.drv.insert("fp-friends-1", "FRIENDS_S1_D1")
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if data, _ := os.ReadFile(ripLog); len(data) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	<-stopped
	e.m = New(e.m.deps)
	e.m.cleanWorkspace()
	if st := readResume(t, filepath.Join(e.cfg.RipDir(), "fp-friends-1")); !st.Interrupted {
		t.Fatalf("resume state = %+v", st)
	}
}

// A restart after the disc was ripped and ejected (while copying) is
// finished at the next start without the disc.
func TestPausedAfterEjectFinishesWithoutDisc(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{&metadata.Identity{Kind: metadata.KindMovie, Title: "The Matrix", Year: 1999, TMDBID: 603, Runtime: 136 * time.Minute, Confidence: 1, Source: "test"}})
	e.drv.insert("fp-matrix", "THE_MATRIX")
	job, err := e.m.ScanOnly(context.Background(), "/dev/fake0")
	if err != nil || job.Selection == nil || len(job.Selection.Picks) != 1 {
		t.Fatalf("scan: %v %+v", err, job)
	}
	_ = e.drv.Eject()

	// What the service left behind: the title ripped into the workspace,
	// the job paused after the eject.
	ws := filepath.Join(e.cfg.RipDir(), "fp-matrix")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	ripped := filepath.Join(ws, "Disc_t00.mkv")
	if err := os.WriteFile(ripped, []byte("movie"), 0o644); err != nil {
		t.Fatal(err)
	}
	job.ID, job.Fingerprint, job.Ejected, job.DryRun = "20261004-120000-001", "fp-matrix", true, false
	pick := job.Selection.Picks[0]
	rs := openResume(ws, job, true)
	if err := rs.begin(job.ID, job.StartedAt); err != nil {
		t.Fatal(err)
	}
	if err := rs.markRipped(pick.Title.ID, ripped); err != nil {
		t.Fatal(err)
	}
	if err := markInterrupted(ws, job.Snapshot()); err != nil {
		t.Fatal(err)
	}

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go e.m.Run(ctx)
	e.waitFinalized(t, job.ID)
	j, ok := e.m.Record(job.ID)
	if !ok || j.Stage != StageDone || len(j.Outputs) != 1 {
		t.Fatalf("finished: ok=%v stage=%s outputs=%+v err=%s", ok, j.Stage, j.Outputs, j.Error)
	}
	if data, err := os.ReadFile(j.Outputs[0].Path); err != nil || string(data) != "movie" {
		t.Fatalf("delivered file: %q %v", data, err)
	}
	if _, err := os.Stat(ws); !os.IsNotExist(err) {
		t.Fatalf("workspace not removed: %v", err)
	}
	if e.drv.ejectCount() != 1 {
		t.Fatalf("ejects = %d", e.drv.ejectCount())
	}
}

// restartWhile starts the service, runs until ready says so, stops it and
// starts it again.
func (e *env) restartWhile(t *testing.T, ready func() bool) {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { _ = e.m.Run(ctx); close(stopped) }()
	eventually(t, "the moment to restart", ready)
	stop()
	<-stopped
	if n := e.drv.ejectCount(); n != 0 {
		t.Fatalf("ejected %d times by a restart", n)
	}
	e.m = New(e.m.deps)
	ctx, stop = context.WithCancel(context.Background())
	t.Cleanup(stop)
	go e.m.Run(ctx)
}

func ripsIn(log string) func() string {
	return func() string {
		data, _ := os.ReadFile(log)
		return strings.Join(strings.Fields(string(data)), ",")
	}
}

// What a person said about a disc still counts after a restart: also its
// extras, and without asking again.
func TestRestartKeepsLabels(t *testing.T) {
	for _, mode := range []string{"manual", "auto"} {
		t.Run(mode, func(t *testing.T) {
			e := manualEnv(t, movieInfo)
			e.cfg.Mode = mode
			e.m.SetConfig(e.cfg)
			ripLog := filepath.Join(t.TempDir(), "rips")
			rips := ripsIn(ripLog)
			t.Setenv("FAKE_LOG", ripLog)
			t.Setenv("FAKE_SLOW", "1")
			said := false
			first := ""
			e.restartWhile(t, func() bool {
				drives := e.m.Snapshot().Drives
				if len(drives) == 0 {
					return false
				}
				j := drives[0].Job
				switch {
				case j == nil && mode == "auto" && drives[0].NextDisc == "":
					if err := e.m.NextDisc("/dev/fake0", "label"); err != nil {
						t.Fatal(err)
					}
					fallthrough
				case j == nil:
					e.drv.insert("fp-matrix", "THE_MATRIX")
				case j.Stage == StageLabelling && !said:
					first, said = j.ID, true
					if err := e.m.SubmitLabels(j.ID, LabelDecision{Action: "rip", Labels: []TitleLabel{
						{TitleID: 0, Kind: LabelMain, Rip: true},
						{TitleID: 2, Kind: LabelTrailer, Name: "Teaser", Rip: true},
					}, Identity: &ReviewEdit{Kind: metadata.KindMovie, Title: "Other Film", Year: 2002, TMDBID: 121}}); err != nil {
						t.Fatal(err)
					}
				}
				return rips() == "0,2"
			})
			t.Setenv("FAKE_SLOW", "")
			j := e.waitDone(t)
			if j.ID != first || j.Stage != StageDone || len(j.Outputs) != 2 || rips() != "0,2,2" {
				t.Fatalf("%s (was %s): stage=%s outputs=%+v rips=%s err=%s", j.ID, first, j.Stage, j.Outputs, rips(), j.Error)
			}
			if _, err := os.Stat(filepath.Join(e.out, "Movies", "Other Film (2002)", "Trailers", "Teaser.mkv")); err != nil {
				t.Fatalf("%v (outputs %+v)", err, j.Outputs)
			}
		})
	}
}

// A disc that waits for labels is not ripped without them after a restart.
func TestRestartWhileLabelling(t *testing.T) {
	e := manualEnv(t, movieInfo)
	e.cfg.Mode = "auto"
	e.m.SetConfig(e.cfg)
	inserted := false
	e.restartWhile(t, func() bool {
		drives := e.m.Snapshot().Drives
		if len(drives) == 0 {
			return false
		}
		if !inserted {
			inserted = true
			if err := e.m.NextDisc("/dev/fake0", "label"); err != nil {
				t.Fatal(err)
			}
			e.drv.insert("fp-matrix", "THE_MATRIX")
		}
		return drives[0].Job != nil && drives[0].Job.Stage == StageLabelling
	})
	j := e.waitStage(t, StageLabelling)
	if err := e.m.SubmitLabels(j.ID, LabelDecision{Action: "rip", Labels: []TitleLabel{{TitleID: 2, Kind: LabelTrailer, Rip: true}}}); err != nil {
		t.Fatal(err)
	}
	if j = e.waitDone(t); j.Stage != StageDone || len(j.Outputs) != 1 {
		t.Fatalf("stage=%s outputs=%+v err=%s", j.Stage, j.Outputs, j.Error)
	}
}

// A disc that is ripped once more on request is carried on, not ejected as
// one that is ripped already.
func TestRestartWhileRippingAgain(t *testing.T) {
	e := setup(t, tvInfo, fakeProvider{friends()})
	if err := e.st.MarkDisc(store.DiscRecord{Fingerprint: "fp-friends-1", Title: "Friends"}); err != nil {
		t.Fatal(err)
	}
	e.cfg.Eject.OnSuccess = false
	e.m.SetConfig(e.cfg)
	ripLog := filepath.Join(t.TempDir(), "rips")
	rips := ripsIn(ripLog)
	t.Setenv("FAKE_LOG", ripLog)
	t.Setenv("FAKE_SLOW", "1")
	e.drv.insert("fp-friends-1", "FRIENDS_S1_D1")
	asked := false
	e.restartWhile(t, func() bool {
		if d := e.m.Snapshot().Drives; !asked && len(d) > 0 && d[0].Ignored {
			asked = true
			if err := e.m.Rescan("/dev/fake0"); err != nil {
				t.Fatal(err)
			}
		}
		return rips() == "1,2"
	})
	t.Setenv("FAKE_SLOW", "")
	if j := e.waitDone(t); j.Stage != StageDone || len(j.Outputs) != 2 || rips() != "1,2,2" {
		t.Fatalf("stage=%s outputs=%+v rips=%s", j.Stage, j.Outputs, rips())
	}
}

// A drive that is switched off at the start is used once it is there.
func TestDriveThatComesLater(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrixID()})
	var there atomic.Bool
	e.m.deps.OpenDrive = func(string) (drive.Drive, error) {
		if !there.Load() {
			return nil, os.ErrNotExist
		}
		return e.drv, nil
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go e.m.Run(ctx)
	eventually(t, "the error", func() bool {
		d := e.m.Snapshot().Drives
		return len(d) == 1 && d[0].LastError != ""
	})
	// Not at once: the start looks for kept rips to deliver.
	eventually(t, "idle", func() bool { return e.m.Busy() == "" })
	there.Store(true)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	if j := e.waitDone(t); j.Stage != StageDone {
		t.Fatalf("stage=%s err=%s", j.Stage, j.Error)
	}
}

// A title delivered while the service is told to stop stays delivered in the
// record, so it is not ripped and copied again.
func TestStopKeepsWhatIsDelivered(t *testing.T) {
	dir := t.TempDir()
	job := Job{ID: "a", Fingerprint: "fp"}
	rs := openResume(dir, &job, true)
	if err := rs.begin(job.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 300; i++ {
		done := make(chan error, 1)
		go func() { done <- rs.markDelivered(i, Output{TitleID: i}) }()
		if err := markInterrupted(dir, job); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if st, ok := readResumeState(dir); !ok || st.Titles[i] == nil || st.Titles[i].Delivered == nil {
			t.Fatalf("title %d is no longer recorded as delivered", i)
		}
	}
}
