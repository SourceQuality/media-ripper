package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/drive"
	"github.com/sourcequality/media-ripper/internal/store"
)

// failingScans makes every scan fail: the first of all with a read error,
// the others only with "Failed to open disc", which is also what MakeMKV
// says of a drive that is not there. onScan runs while the nth scan is under
// way. It returns the number of scans so far.
func failingScans(t *testing.T, e *env, onScan func(n int, device string)) func() int {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
for a in "$@"; do case "$a" in dev:*) dev=${a#dev:} ;; esac; done
n=$(printf %03d $(($(ls "` + dir + `" | grep -c '^scan') + 1)))
echo "$dev" > "` + dir + `/tmp$n"; mv "` + dir + `/tmp$n" "` + dir + `/scan$n"
while [ ! -e "` + dir + `/go$n" ]; do sleep 0.01; done
cat "` + dir + `/go$n"
exit 0
`
	if err := os.WriteFile(e.cfg.MakeMKV.Binary, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	scans := 0
	stop, done := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(stop); <-done })
	go func() {
		defer close(done)
		for n := 1; ; {
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Millisecond):
			}
			dev, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("scan%03d", n)))
			if err != nil {
				continue
			}
			mu.Lock()
			scans = n
			mu.Unlock()
			out := "MSG:5010,0,0,\"Failed to open disc\",\"Failed to open disc\"\nTCOUNT:0\n"
			if n == 1 {
				out = "MSG:2003,0,3,\"Error 'Posix error - No such device' occurred while reading\",\"\"\n" + out
			}
			onScan(n, strings.TrimSpace(string(dev)))
			_ = os.WriteFile(filepath.Join(dir, "tmpgo"), []byte(out), 0o644)
			_ = os.Rename(filepath.Join(dir, "tmpgo"), filepath.Join(dir, fmt.Sprintf("go%03d", n)))
			n++
		}
	}()
	return func() int {
		mu.Lock()
		defer mu.Unlock()
		return scans
	}
}

// reconnect brings a drive back on node, in the state it is in by then.
func (h *hotplug) reconnect(node, port, fp string, st drive.Status) hotDrive {
	h.mu.Lock()
	defer h.mu.Unlock()
	d, ok := h.drives[node]
	if !ok {
		d = hotDrive{&fakeDrive{path: node}}
		h.drives[node], h.ports[node] = d, port
	}
	d.mu.Lock()
	d.status, d.fp, d.label, d.gone = st, fp, "BAD_DISC", false
	d.mu.Unlock()
	h.nodes = append(h.nodes, node)
	return d
}

// waitLost waits until the job in a drive has noticed that it is gone.
func (e *env) waitLost(node string) {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if r, _ := e.m.runner(node); r != nil {
			if job := r.current(); job != nil && job.lostDrive() {
				return
			}
		}
	}
}

// record is a finished job as the history has it.
func (e *env) records(t *testing.T) []Job {
	t.Helper()
	h, err := e.st.History(0)
	if err != nil {
		t.Fatal(err)
	}
	var out []Job
	for _, raw := range h {
		var j Job
		if err := json.Unmarshal(raw, &j); err != nil {
			t.Fatal(err)
		}
		out = append(out, j)
	}
	return out
}

func (e *env) retries(fp string) int {
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	for _, rec := range e.m.driveRetries {
		if rec.disc == fp {
			return rec.runs
		}
	}
	return 0
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never: " + what)
		}
	}
}

func (e *env) waitRetries(t *testing.T, fp string, want int) {
	t.Helper()
	eventually(t, fmt.Sprintf("%d runs counted", want), func() bool { return e.retries(fp) == want })
}

// A drive that disconnects on every scan is given up on once and the disc
// ejected, whatever name the drive has by then. The disc still being in when
// the drive is back is no new disc.
func TestGivenUpDiscIsNotStartedOver(t *testing.T) {
	for name, other := range map[string]map[string]string{
		"another name": {"/dev/sr0": "/dev/sr1", "/dev/sr1": "/dev/sr0"},
		"same name":    {"/dev/sr0": "/dev/sr0"},
	} {
		t.Run(name, func(t *testing.T) {
			e, h := hotplugEnv(t)
			l := listen(t, e)
			var last hotDrive
			scans := failingScans(t, e, func(n int, dev string) {
				h.remove(dev)
				if n <= maxDriveRetries {
					e.waitLost(dev)
					last = h.reconnect(other[dev], "usb2/2-1.3", "fp-bad", drive.DiscOK)
					return
				}
				// Away while the job ends, so that its eject fails, and
				// looking for its disc at first when it is back.
				time.AfterFunc(5*driveFailGrace/3, func() {
					last = h.reconnect(other[dev], "usb2/2-1.3", "fp-bad", drive.NotReady)
					time.Sleep(5 * e.cfg.PollInterval.D())
					last.setStatus(drive.DiscOK)
				})
			})
			h.add("/dev/sr0", "usb2/2-1.3").insert("fp-bad", "BAD_DISC")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go e.m.Run(ctx)
			l.wait(t, "failed")
			l.wait(t, "ready") // the tray is open
			time.Sleep(20 * hotplugEvery)
			if n := scans(); n != maxDriveRetries+1 {
				t.Errorf("scanned %d times, want %d", n, maxDriveRetries+1)
			}
			if n := l.count("failed"); n != 1 {
				t.Errorf("reported as failed %d times", n)
			}
			if n := last.ejectCount(); n != 1 {
				t.Errorf("ejected %d times", n)
			}
			recs := e.records(t)
			if len(recs) != 1 {
				t.Fatalf("%d records", len(recs))
			}
			if want := "Drive disconnected on 4 attempts in a row. Last error: scan: MakeMKV could not open the disc"; recs[0].Error != want {
				t.Errorf("error = %q, want %q", recs[0].Error, want)
			}
			// Put in again, it gets its attempts again.
			last.insert("fp-bad", "BAD_DISC")
			for deadline := time.Now().Add(5 * time.Second); scans() < maxDriveRetries+2; time.Sleep(5 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("not started after it was put in again")
				}
			}
		})
	}
}

func (d *fakeDrive) setStatus(st drive.Status) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.status = st
}

// The error of a scan during which the drive disconnected is the one that is
// kept: the disc is not looked for again on a drive that is not there.
func TestScanIsNotRepeatedOnALostDrive(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrix()})
	e.cfg.MakeMKV.Retries = 1
	scans := failingScans(t, e, func(int, string) { e.drv.setGone(true) })
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go e.m.Run(ctx)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	e.waitRetries(t, "fp-matrix", 1)
	time.Sleep(2 * scanRetryWait)
	if n := scans(); n != 1 {
		t.Fatalf("scanned %d times", n)
	}
	log := fmt.Sprint(e.m.Snapshot().Drives[0].Job.Log)
	for _, want := range []string{"Posix error - No such device", "drive disconnected", "attempt 1 of 4 failed"} {
		if !strings.Contains(log, want) {
			t.Errorf("no %q in the log: %s", want, log)
		}
	}
}

// Without a disconnect a scan is tried again and its failure is only that.
func TestFailedScanOnAHealthyDrive(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrix()})
	e.cfg.MakeMKV.Retries = 1
	scans := failingScans(t, e, func(int, string) {})
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go e.m.Run(ctx)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	j := e.waitDone(t)
	if j.Error != "scan: MakeMKV could not open the disc" || scans() != 2 {
		t.Fatalf("error = %q after %d scans", j.Error, scans())
	}
}

// A title whose rip fails is ripped again in the same job when the drive is
// back in time.
func TestRipCarriesOnWhenTheDriveIsBackInTime(t *testing.T) {
	e := setup(t, tvInfo, fakeProvider{friends()})
	e.cfg.MakeMKV.Retries = 1
	rips := dropOnTitle(t, e)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go e.m.Run(ctx)
	e.drv.insert("fp-friends-1", "FRIENDS_S1_D1")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, err := e.drv.Status(); err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("never dropped")
		}
	}
	e.waitLost("/dev/fake0")
	t.Setenv("FAKE_FAIL_TITLE", "")
	e.drv.setGone(false)
	if j := e.waitDone(t); j.Stage != StageDone || !strings.Contains(fmt.Sprint(j.Log), "rip retry 1") {
		t.Fatalf("stage %s, ripped %s, log %v", j.Stage, rips(), j.Log)
	}
}

// Only a failure to read the disc has to do with the drive.
func TestDriveIsNotBlamedForOtherFailures(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrix()})
	job := newJob("/dev/fake0", e.m.rt.Load())
	job.Fingerprint = "fp-matrix"
	job.set(func(j *Job) { j.driveLost = true })
	e.m.fail(job, errors.New("copy to the library: no space left on device"))
	if e.m.pauseForDrive(context.Background(), e.drv, job) || job.Snapshot().Error != "copy to the library: no space left on device" {
		t.Fatalf("job = %+v", job.Snapshot())
	}
	e.m.fail(job, fmt.Errorf("wrapped: %w", readError{errors.New("rip title 2: read error")}))
	if !e.m.pauseForDrive(context.Background(), e.drv, job) {
		t.Fatal("a failed read with the drive gone was not kept")
	}
}

// Attempts are counted in a row: a run that ends some other way or the disc
// leaving the drive start the count again.
func TestDriveRetryCountStartsAgain(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrix()})
	const fp, path = "fp-matrix", "/dev/fake0"
	count := func(gaveUp *Job) {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		e.m.driveRetries = map[string]*driveRetry{path: {disc: fp, runs: 2, gaveUp: gaveUp}}
	}
	job := newJob(path, e.m.rt.Load())
	job.Fingerprint = fp

	count(nil)
	job.setStage(StageCancelled, "cancelled")
	e.m.finish(context.Background(), e.drv, job)
	if n := e.retries(fp); n != 0 {
		t.Errorf("after a cancel: %d", n)
	}
	count(job)
	e.m.driveRetryOver(job, false)
	if n := e.retries(fp); n != 2 {
		t.Errorf("given up, with the disc still in: %d", n)
	}
	other := newJob(path, e.m.rt.Load())
	other.Fingerprint = "fp-other"
	e.m.driveRetryOver(other, true)
	if n := e.retries(fp); n != 2 {
		t.Errorf("after another disc's job: %d", n)
	}
	e.m.driveRetryOver(job, true)
	if n := e.retries(fp); n != 0 {
		t.Errorf("after the eject: %d", n)
	}
	count(nil)
	if n := e.m.driveRetryOf(path, fp).runs; n != 2 {
		t.Errorf("same disc: %d", n)
	}
	if n := e.m.driveRetryOf(path, "fp-other").runs; n != 0 || e.retries(fp) != 0 {
		t.Errorf("another disc: %d", n)
	}
}

// An empty drive says nothing about a disc that another drive fails on,
// though it had the disc before.
func TestAnotherDriveLeavesTheCountAlone(t *testing.T) {
	e, h := hotplugEnv(t)
	l := listen(t, e)
	scans := failingScans(t, e, func(n int, dev string) {
		if dev != "/dev/sr5" {
			return // fails on its own in the first drive
		}
		h.remove(dev)
		e.waitLost(dev)
		h.reconnect(dev, "usb1/1-1", "fp-bad", drive.DiscOK)
	})
	first, second := h.add("/dev/sr0", "usb2/2-1.3"), h.add("/dev/sr5", "usb1/1-1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	first.insert("fp-bad", "BAD_DISC")
	eventually(t, "ejected by the first drive", func() bool { return first.ejectCount() == 1 })
	time.Sleep(2 * driveSettle)
	second.insert("fp-bad", "BAD_DISC")
	eventually(t, "ejected by the second drive", func() bool { return second.ejectCount() == 1 })
	time.Sleep(10 * hotplugEvery)
	if n := scans(); n != 1+maxDriveRetries+1 || l.count("failed") != 2 {
		t.Fatalf("%d scans, %d failures", n, l.count("failed"))
	}
}

// givenUpWhileAway runs a disc until it is given up on with the drive gone,
// so that its eject is still to come.
func givenUpWhileAway(t *testing.T) (*env, *hotplug, *eventLog, func() int) {
	t.Helper()
	e, h := hotplugEnv(t)
	l := listen(t, e)
	scans := failingScans(t, e, func(n int, dev string) {
		if n > maxDriveRetries+1 {
			return
		}
		h.remove(dev)
		if n <= maxDriveRetries {
			e.waitLost(dev)
			h.reconnect(dev, "usb2/2-1.3", "fp-bad", drive.DiscOK)
		}
	})
	h.add("/dev/sr0", "usb2/2-1.3").insert("fp-bad", "BAD_DISC")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go e.m.Run(ctx)
	l.wait(t, "failed")
	eventually(t, "a pending eject", func() bool {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		return len(e.m.runners) > 0 && !e.m.runners[0].isBusy() && e.m.runners[0].ejectWaiting()
	})
	return e, h, l, scans
}

func (r *runner) isBusy() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.busy
}

// An update would forget that the disc was given up on.
func TestGivenUpDiscHoldsAnUpdateBack(t *testing.T) {
	e, h, _, _ := givenUpWhileAway(t)
	e.waitBusy(t, "drive not responding")
	d := h.reconnect("/dev/sr1", "usb2/2-1.3", "fp-bad", drive.DiscOK)
	eventually(t, "the eject", func() bool { return d.ejectCount() == 1 })
	e.waitBusy(t, "")
}

// Tried in another drive, the disc is read there.
func TestGivenUpDiscIsReadByAnotherDrive(t *testing.T) {
	_, h, _, scans := givenUpWhileAway(t)
	h.add("/dev/sr5", "usb1/1-1").insert("fp-bad", "BAD_DISC")
	eventually(t, "a scan in the other drive", func() bool { return scans() == maxDriveRetries+2 })
}

// Taken out of the drive under its new name, the disc is read when it is put
// in again.
func TestGivenUpDiscTakenOutIsReadAgain(t *testing.T) {
	e, h, _, scans := givenUpWhileAway(t)
	d := h.reconnect("/dev/sr1", "usb2/2-1.3", "", drive.TrayOpen)
	e.waitDrives(t, "/dev/sr1")
	time.Sleep(3 * driveSettle)
	d.insert("fp-bad", "BAD_DISC")
	eventually(t, "a new scan", func() bool { return scans() == maxDriveRetries+2 })
	if n := d.ejectCount(); n > 1 { // once at most, for the scan that failed again
		t.Fatalf("ejected %d times", n)
	}
}

// An eject that was left over is not carried out on the next disc.
func TestPendingEjectSparesTheNextDisc(t *testing.T) {
	_, h, _, scans := givenUpWhileAway(t)
	d := h.reconnect("/dev/sr0", "usb2/2-1.3", "", drive.TrayOpen)
	time.Sleep(3 * driveWatchEvery) // and before the drive has settled:
	d.insert("fp-next", "NEXT_DISC")
	eventually(t, "a scan of the next disc", func() bool { return scans() == maxDriveRetries+2 })
}

// While a job is still ending under the drive's old name, the new name does
// not start the same disc.
func TestNewNameWaitsForTheOldJob(t *testing.T) {
	e, h := hotplugEnv(t)
	h.add("/dev/sr0", "usb2/2-1.3")
	d := h.add("/dev/sr1", "usb2/2-1.3")
	job := newJob("/dev/sr0", e.m.rt.Load())
	job.Stage = StageRipping
	old := &runner{m: e.m, path: "/dev/sr0", port: "usb2/2-1.3", drv: h.drives["/dev/sr0"], job: job, busy: true}
	r := &runner{m: e.m, path: "/dev/sr1", port: "usb2/2-1.3", drv: d}
	e.m.runners = []*runner{old, r}
	if e.m.endingElsewhere(r) {
		t.Error("two drives that are both there wait for each other")
	}
	h.remove("/dev/sr0")
	if !e.m.endingElsewhere(r) || old.idle() {
		t.Error("the old job is not waited for")
	}
	job.setStage(StageFailed, "failed") // but not finished yet
	if !e.m.endingElsewhere(r) || old.idle() {
		t.Error("the old job's last steps are not waited for")
	}
	old.setBusy(false)
	if e.m.endingElsewhere(r) || !old.idle() {
		t.Error("still waited for")
	}
}

// A drive that goes away as a step comes through is still gone for the next.
func TestDisconnectAtTheEndOfAStepCounts(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrix()})
	d := &presentDrive{}
	job := newJob("/dev/fake0", e.m.rt.Load())
	r := &runner{m: e.m, path: "/dev/fake0", job: job, log: e.m.log}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.watchDrive(ctx, d)
	eventually(t, "noticed", job.lostDrive)
	job.startReading() // the next step
	eventually(t, "noticed again", job.lostDrive)
}

// A drive that was away while a person labelled the disc has nothing to do
// with a title that cannot be read later.
func TestEarlierDisconnectIsNotBlamed(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrix()})
	l := listen(t, e)
	rips := filepath.Join(t.TempDir(), "rips.log")
	t.Setenv("FAKE_LOG", rips)
	t.Setenv("FAKE_FAIL_TITLE", "0")
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go e.m.Run(ctx)
	e.waitDrives(t, "/dev/fake0")
	if err := e.m.NextDisc("/dev/fake0", "label"); err != nil {
		t.Fatal(err)
	}
	e.drv.insert("fp-matrix", "THE_MATRIX")
	id := ""
	eventually(t, "labelling", func() bool {
		job := e.m.Snapshot().Drives[0].Job
		if job == nil || job.Stage != StageLabelling {
			return false
		}
		id = job.ID
		return true
	})
	e.drv.setGone(true)
	e.waitLost("/dev/fake0")
	e.drv.setGone(false)
	time.Sleep(3 * driveWatchEvery)
	if err := e.m.SubmitLabels(id, LabelDecision{Action: "rip", Labels: []TitleLabel{{TitleID: 0, Kind: LabelMain, Rip: true}}}); err != nil {
		t.Fatal(err)
	}
	l.wait(t, "failed")
	if data, _ := os.ReadFile(rips); strings.Count(string(data), "\n") != 1 {
		t.Fatalf("put down to the drive and ripped again: %q", data)
	}
}

// A disc that was ripped before and is ripped again on request still is when
// its first run fails that way.
func TestRequestedRipSurvivesADisconnect(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrix()})
	if err := e.st.MarkDisc(store.DiscRecord{Fingerprint: "fp-matrix", Title: "The Matrix"}); err != nil {
		t.Fatal(err)
	}
	scans := failingScans(t, e, func(n int, _ string) {
		if n == 1 {
			e.drv.setGone(true)
		}
	})
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go e.m.Run(ctx)
	e.waitDrives(t, "/dev/fake0")
	if err := e.m.Rescan("/dev/fake0"); err != nil {
		t.Fatal(err)
	}
	e.drv.insert("fp-matrix", "THE_MATRIX")
	e.waitRetries(t, "fp-matrix", 1)
	e.drv.setGone(false)
	eventually(t, "a second scan", func() bool { return scans() == 2 })
}

// A disc to be labelled first still is after its scan failed that way.
func TestLabelFirstSurvivesADisconnect(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrix()})
	real, err := os.ReadFile(e.cfg.MakeMKV.Binary)
	if err != nil {
		t.Fatal(err)
	}
	failingScans(t, e, func(int, string) { e.drv.setGone(true) })
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go e.m.Run(ctx)
	e.waitDrives(t, "/dev/fake0")
	if err := e.m.NextDisc("/dev/fake0", "label"); err != nil {
		t.Fatal(err)
	}
	e.drv.insert("fp-matrix", "THE_MATRIX")
	e.waitRetries(t, "fp-matrix", 1)
	if err := os.WriteFile(e.cfg.MakeMKV.Binary, real, 0o755); err != nil {
		t.Fatal(err)
	}
	e.drv.setGone(false)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if d := e.m.Snapshot().Drives[0]; d.Job != nil && d.Job.Stage == StageLabelling {
			return
		}
	}
	t.Fatalf("not waiting for labels: %+v", e.m.Snapshot().Drives[0].Job)
}

// The web UI asks for the state every two seconds; a drive being read is not
// asked anything for it.
func TestStatusLeavesADriveBeingReadAlone(t *testing.T) {
	d := &presentDrive{}
	r := &runner{drv: d, lastState: drive.DiscOK, tray: drive.DiscOK, job: &Job{mu: &sync.Mutex{}, Stage: StageScanning}}
	for _, st := range []Stage{StageScanning, StageRipping} {
		r.job.Stage = st
		if s := r.status(); s.Status != "disc-ok" || d.statuses.Load() != 0 {
			t.Fatalf("%s: status %q, asked %d times", st, s.Status, d.statuses.Load())
		}
	}
	r.job.Ejected = true
	if r.status(); d.statuses.Load() != 1 {
		t.Fatal("not asked after the eject")
	}
}
