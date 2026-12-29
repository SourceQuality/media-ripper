package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"syscall"
	"time"

	"github.com/sourcequality/media-ripper/internal/drive"
	"github.com/sourcequality/media-ripper/internal/notify"
)

// A USB drive can vanish and come back on its own. The loop does not poll
// while a job runs, so a watcher notices it: a job whose disc could not be
// read while the drive disconnected runs again when the disc is back, an
// eject that failed is tried again, and a drive that stays away is reported.
//
// Which caused which is not known: a drive that disconnects fails the read,
// and a disc the drive cannot read can make it reset. What is reported is
// both facts, not a cause.

// maxDriveRetries is how often one disc is run again after the drive
// disconnected; a disc that does it every time must not loop forever.
const maxDriveRetries = 3

// maxEjectTries limits eject attempts per disc.
const maxEjectTries = 10

var (
	driveWatchEvery = time.Second
	// driveLostAfter is how long a drive stays away before anyone is told.
	// Most resets are over in seconds.
	driveLostAfter = 30 * time.Second
	// driveFailGrace is how long a failed job waits for the watcher: the
	// read errors that fail it come just before the drive disappears.
	driveFailGrace  = 3 * time.Second
	ejectRetryEvery = 5 * time.Second
	// ejectWait is how long an import waits for the eject before it, when
	// that failed: the drive takes no other disc until the disc is out.
	ejectWait = 15 * time.Second
	// driveSettle is how long a drive that has just come back may say that
	// it is empty while it still looks for its disc.
	driveSettle = 20 * time.Second
)

// driveRetry is what is known of the disc in a drive after a run that ended
// with the drive disconnecting. It lasts until the disc comes through, fails
// in some other way or leaves the drive, or a person asks for another go.
type driveRetry struct {
	disc string // fingerprint
	runs int    // in a row
	// label: the disc was to be labelled first, and was not yet.
	label bool
	// gaveUp is the job that failed for good, past the limit, or was
	// cancelled: the disc is left alone while it is in.
	gaveUp *Job
}

// driveGone reports whether a status error means the device is not there.
func driveGone(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENODEV) || errors.Is(err, syscall.ENXIO)
}

func (r *runner) watchDrive(ctx context.Context, d drive.Drive) {
	t := time.NewTicker(driveWatchEvery)
	defer t.Stop()
	var lostAt, nextEject time.Time
	announced := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		st, checked, err := r.lookAtDrive(d)
		if err != nil && driveGone(err) {
			r.mu.Lock()
			job := r.job
			r.backAt = time.Now() // not before now
			r.mu.Unlock()
			if job != nil { // on every tick: startReading clears it
				job.set(func(j *Job) { j.driveLost = true })
			}
			if lostAt.IsZero() {
				lostAt = time.Now()
				r.log.Warn("drive disappeared", "err", err)
				if job != nil {
					job.logDrive("drive disconnected")
				}
			}
			if !announced && time.Since(lostAt) >= driveLostAfter && r.m.servedElsewhere(r) {
				announced = true // back under another name; nothing to tell anyone
				r.log.Info("drive is back under another name")
			}
			if !announced && time.Since(lostAt) >= driveLostAfter {
				announced = true
				r.notifyDrive(ctx, "drive_lost", fmt.Sprintf("`%s` not responding since %s. Check cable and power.", r.path, lostAt.Format("15:04:05 MST")))
			}
			continue
		}
		if !lostAt.IsZero() {
			away := time.Since(lostAt).Round(time.Second).String()
			r.log.Info("drive is back", "after", away)
			if job := r.current(); job != nil {
				job.logDrive("drive reconnected after " + away)
			}
			if announced {
				r.notifyDrive(ctx, "drive_back", fmt.Sprintf("`%s` is available again.", r.path))
			}
			lostAt, announced = time.Time{}, false
			r.plugged()
		}
		if checked && err == nil && time.Now().After(nextEject) && r.retryEject(ctx, d, st) {
			nextEject = time.Now().Add(ejectRetryEvery)
		}
	}
}

// presence is a drive that can say it is there without a command to the
// hardware. Every second, for hours of ripping, that matters: this watcher
// exists because USB bridges are fragile.
type presence interface {
	Present() bool
}

// lookAtDrive reports the drive's state for the watcher. The tray is only
// asked about when an eject is waiting; checked says whether it was.
func (r *runner) lookAtDrive(d drive.Drive) (st drive.Status, checked bool, err error) {
	if p, ok := d.(presence); ok {
		if !p.Present() {
			return st, false, os.ErrNotExist
		}
		if !r.ejectWaiting() {
			return st, false, nil
		}
	}
	st, err = d.Status()
	return st, true, err
}

func (r *runner) ejectWaiting() bool {
	r.mu.Lock()
	job := r.job
	r.mu.Unlock()
	if job == nil {
		return false
	}
	job.mu.Lock()
	defer job.mu.Unlock()
	return job.ejectPending
}

func (r *runner) notifyDrive(ctx context.Context, typ, summary string) {
	r.mu.Lock()
	model := r.model
	r.mu.Unlock()
	r.m.rt.Load().notifier.Send(ctx, notify.Event{Type: typ, Drive: r.path, DriveName: model, Summary: summary})
}

// retryEject tries an eject that failed once more and reports whether it
// tried.
func (r *runner) retryEject(ctx context.Context, d drive.Drive, st drive.Status) bool {
	r.mu.Lock()
	job := r.job
	r.mu.Unlock()
	if job == nil {
		return false
	}
	tries, attempt, settled := 0, false, r.settled()
	if st == drive.DiscOK && r.ejectWaiting() {
		if fp, _, err := d.Fingerprint(); err == nil && fp != job.Snapshot().Fingerprint {
			job.set(func(j *Job) { j.ejectPending = false }) // another disc by now
			return false
		}
	}
	job.set(func(j *Job) {
		if !j.ejectPending {
			return
		}
		if (st == drive.TrayOpen || st == drive.NoDisc) && settled {
			j.ejectPending = false // someone took the disc out
			return
		}
		if st != drive.DiscOK {
			return // not ready yet: the flag stays for the next look
		}
		j.ejectPending, attempt = false, true // taken: nobody else ejects meanwhile
		j.ejectTries++
		tries = j.ejectTries
	})
	if !attempt {
		return false
	}
	if err := d.Eject(); err != nil {
		r.log.Warn("eject retry", "job", job.ID, "try", tries, "err", err)
		if tries < maxEjectTries {
			job.set(func(j *Job) { j.ejectPending = true })
		}
		return true
	}
	job.set(func(j *Job) { j.Ejected = true })
	r.m.clearDriveRetry(r.key())
	job.logf("ejected after the drive reconnected")
	r.log.Info("ejected on retry", "job", job.ID)
	job.rt.notifier.Send(context.WithoutCancel(ctx), r.m.readyEvent(job))
	return true
}

// awaitEject reports whether a job's disc is out. If its eject failed, it
// gives retryEject a moment, or until over is closed if that is not nil.
func (m *Manager) awaitEject(ctx context.Context, job *Job, over <-chan struct{}) bool {
	var late <-chan time.Time
	if over == nil {
		late = time.After(ejectWait)
	}
	for {
		out, failed := false, false
		job.set(func(j *Job) { out, failed = j.Ejected, j.ejectPending || j.ejectTries > 0 })
		if out || !failed {
			return out
		}
		select {
		case <-ctx.Done():
			return false
		case <-late:
			return false
		case <-over:
			return false
		case <-time.After(driveWatchEvery):
		}
	}
}

// readyEvent says the tray is open, and how the disc ended if it has.
func (m *Manager) readyEvent(job *Job) notify.Event {
	snap := job.Snapshot()
	ev := m.event(job, "ready")
	switch snap.Stage {
	case StageFailed:
		ev.Summary = fmt.Sprintf("**%s** failed.", displayTitleSnap(snap))
	case StageSkipped:
		ev.Summary = fmt.Sprintf("**%s** skipped.", displayTitleSnap(snap))
	case StageDone, StageReview, StageCancelled:
		ev.Summary = fmt.Sprintf("**%s** finished.", displayTitleSnap(snap))
		if line, _ := m.partLine(snap); line != "" && snap.Stage == StageDone {
			ev.Summary = fmt.Sprintf("**%s** ripped. %s", displayTitleSnap(snap), line)
		}
	}
	return ev
}

// readError is a failure to read the disc, as opposed to one of the steps
// that follow. Only these can have to do with the drive.
type readError struct{ error }

func (e readError) Unwrap() error { return e.error }

// startReading begins a step that reads the disc. That the drive was away
// earlier, while a person labelled the disc or in a step that came through,
// has nothing to do with this one. If it still is, the watcher says so again.
func (j *Job) startReading() {
	j.set(func(j *Job) { j.driveLost = false })
}

// lostDrive reports whether the drive disconnected during the step under
// way.
func (j *Job) lostDrive() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.driveLost
}

// logDrive notes what the drive did in the job's log, unless the job was
// over by then.
func (j *Job) logDrive(msg string) {
	j.mu.Lock()
	over := j.Stage.Terminal() && time.Since(j.FinishedAt) > 2*driveFailGrace
	j.mu.Unlock()
	if !over {
		j.logf("%s", msg)
	}
}

// waitToRetry waits before the disc is read once more, and reports whether
// to. A drive that disconnected may not be back by then, or be back under
// another name; reading it again would only replace the error by one saying
// that no disc opened. The job then ends with the error it has, and runs
// again when the disc is back (pauseForDrive). A rip carries on in the same
// job when the drive is back in time; a scan has nothing to carry on.
func (m *Manager) waitToRetry(ctx context.Context, job *Job, wait time.Duration, rip bool) bool {
	runsAgain := !job.Snapshot().Contribute // pauseForDrive leaves these
	r, _ := m.runner(job.Drive)
	for deadline := time.Now().Add(wait); ; {
		lost := runsAgain && job.lostDrive()
		if lost && (!rip || r != nil && m.servedElsewhere(r)) {
			return false
		}
		left := time.Until(deadline)
		if left <= 0 {
			return !lost || m.discReady(job.Drive)
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(min(left, driveWatchEvery/4)):
		}
	}
}

// discReady reports whether a drive is there with its disc ready.
func (m *Manager) discReady(path string) bool {
	d, err := m.deps.OpenDrive(path)
	if err != nil {
		return false
	}
	st, err := d.Status()
	return err == nil && st == drive.DiscOK
}

// pauseForDrive keeps a job that could not read the disc while the drive
// disconnected, so it runs again when the disc is back, and reports whether
// it did. Past the limit the failure stands, and says so.
func (m *Manager) pauseForDrive(ctx context.Context, d drive.Drive, job *Job) bool {
	s := job.Snapshot()
	if s.moved {
		m.mu.Lock()
		rec := m.driveRetryLocked(job)
		rec.runs, rec.label = max(rec.runs, 1), true
		m.mu.Unlock()
		m.waitForDrive(job, s)
		return true
	}
	if s.Stage != StageFailed || s.Ejected || s.Fingerprint == "" || s.Contribute {
		return false
	}
	job.mu.Lock()
	reading := job.readFailed
	job.mu.Unlock()
	if !reading {
		return false
	}
	lost := job.lostDrive
	for deadline := time.Now().Add(driveFailGrace); !lost() && time.Now().Before(deadline); {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(driveWatchEvery / 4):
		}
	}
	if !lost() {
		return false
	}
	m.mu.Lock()
	rec := m.driveRetryLocked(job)
	rec.runs++
	rec.label = s.Manual && len(s.Labels) == 0
	n := rec.runs
	if n > maxDriveRetries {
		rec.gaveUp = job
	}
	m.mu.Unlock()
	if n > maxDriveRetries {
		msg := fmt.Sprintf("Drive disconnected on %d attempts in a row. Last error: %s", n, s.Error)
		job.logf("%s", msg)
		job.set(func(j *Job) { j.Error = msg })
		return false
	}
	m.log.Warn("drive disconnected; the job runs again when the disc is back", "drive", job.Drive, "job", job.ID, "attempt", n, "of", maxDriveRetries+1, "err", s.Error)
	job.logf("attempt %d of %d failed; retrying when the drive is back", n, maxDriveRetries+1)
	m.waitForDrive(job, s)
	ev := m.event(job, "interrupted")
	ev.Summary = fmt.Sprintf("⏸ Drive disconnected. Resumes when it reconnects (attempt %d of %d).", n+1, maxDriveRetries+1)
	job.rt.notifier.Send(context.WithoutCancel(ctx), ev)
	_ = d.Lock(false)
	return true
}

// waitForDrive keeps a job for the next run on its disc, which carries it on
// (begin).
func (m *Manager) waitForDrive(job *Job, s Job) {
	m.savePaused(job, s)
	job.set(func(j *Job) {
		j.Stage, j.Message, j.Error, j.FinishedAt, j.Elapsed = StageRipping, "waiting for drive", "", time.Time{}, ""
		j.retryDisc = true
	})
}

// endWaiting cancels a job that waits for its drive, and reports whether it
// was one. With leave the disc is left alone when the drive is back.
func (m *Manager) endWaiting(job *Job, leave bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	waits := false
	if slices.Contains(m.recent, job) { // else it has just been carried on
		job.set(func(j *Job) { waits, j.retryDisc, j.moved = j.retryDisc, false, false })
	}
	if !waits {
		return false
	}
	if leave {
		m.driveRetryLocked(job).gaveUp = job
	} else {
		delete(m.driveRetries, job.driveKey())
	}
	job.setStage(StageCancelled, "cancelled")
	m.running.Add(1)
	go func() {
		defer m.running.Done()
		m.finish(context.Background(), ejectedDrive{path: job.Drive}, job)
	}()
	return true
}

// forget drops a job from the recent list.
func (m *Manager) forget(job *Job) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.recent[:0]
	for _, j := range m.recent {
		if j != job {
			out = append(out, j)
		}
	}
	m.recent = out
}

// key names a drive across the names it comes back under: its port, or its
// path when that is not known.
func (r *runner) key() string {
	if port := r.at(); port != "" {
		return port
	}
	return r.path
}

// driveKey is the key of the drive the job runs in.
func (j *Job) driveKey() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.driveKeyLocked()
}

func (j *Job) driveKeyLocked() string {
	if j.port != "" {
		return j.port
	}
	return j.Drive
}

// plugged notes where a drive is attached when it is back. Plugged in
// elsewhere, it takes along what is known of its disc.
func (r *runner) plugged() {
	port := r.m.deps.Port(r.path)
	r.m.mu.Lock()
	was, moved := r.key(), port != "" && port != r.at()
	if moved {
		r.mu.Lock()
		r.port = port
		r.mu.Unlock()
		for _, o := range r.m.runners {
			if at := o.at(); o != r && (at == port || at == was) {
				moved = false // two drives have changed names
			}
		}
	}
	if moved {
		if rec := r.m.driveRetries[was]; rec != nil {
			delete(r.m.driveRetries, was)
			r.m.driveRetries[port] = rec
		}
		for _, j := range append(slices.Clone(r.m.recent), r.current()) {
			if j != nil && j.driveKey() == was {
				j.set(func(j *Job) { j.port = port })
			}
		}
	}
	r.m.mu.Unlock()
	r.m.handOver()
}

// handOver passes what a person chose for a drive on to the runner that has
// the drive under its new name.
func (m *Manager) handOver() {
	m.mu.Lock()
	runners := slices.Clone(m.runners)
	m.mu.Unlock()
	for _, old := range runners {
		port := old.at()
		if port == "" || old.present() {
			continue
		}
		i := slices.IndexFunc(runners, func(r *runner) bool { return r != old && r.at() == port && r.present() })
		if i < 0 {
			continue
		}
		old.mu.Lock()
		next, at, forced := old.next, old.nextAt, old.forced
		old.next, old.forced = "", false
		old.mu.Unlock()
		r := runners[i]
		r.mu.Lock()
		if r.next == "" {
			r.next, r.nextAt = next, at
		}
		if forced {
			r.forced, r.handled = true, ""
		}
		r.mu.Unlock()
	}
}

// retrying reports whether a drive's disc is to be tried again, or was given
// up on and is still in.
func (m *Manager) retrying(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.driveRetries[key] != nil
}

func (m *Manager) clearDriveRetry(key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.driveRetries, key)
}

// driveRetryOf returns what is known of a disc found in a drive. What was
// known of another disc is over with that disc gone.
func (m *Manager) driveRetryOf(key, disc string) driveRetry {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.driveRetries[key]
	if rec == nil {
		return driveRetry{}
	}
	if rec.disc != disc {
		delete(m.driveRetries, key)
		return driveRetry{}
	}
	return *rec
}

// driveRetryLocked returns the record of a job's disc, a new one if there is
// none. The caller holds m.mu.
func (m *Manager) driveRetryLocked(job *Job) *driveRetry {
	if m.driveRetries == nil {
		m.driveRetries = map[string]*driveRetry{}
	}
	key := job.driveKey()
	rec := m.driveRetries[key]
	if rec == nil || rec.disc != job.Fingerprint {
		rec = &driveRetry{disc: job.Fingerprint}
		m.driveRetries[key] = rec
	}
	return rec
}

// leaveAlone keeps the disc of a job that is over, and is still in, from being
// taken for a new one when its drive disconnects and comes back.
func (m *Manager) leaveAlone(job *Job) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.driveRetryLocked(job).gaveUp = job
}

// driveRetryOver forgets the count of a disc whose job ended, unless it
// ended by giving up on the disc and the disc is still in.
func (m *Manager) driveRetryOver(job *Job, ejected bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := job.driveKey()
	rec := m.driveRetries[key]
	if rec != nil && rec.disc == job.Fingerprint && (ejected || rec.gaveUp != job) {
		delete(m.driveRetries, key)
	}
}

// keepGivenUp leaves a disc alone that was given up on and is still in. The
// eject at the end of its job fails while the drive is away, and a drive
// that is back, perhaps under another name, looks like one with a new disc.
// This runner takes the failed job over, so that its watcher ejects it.
func (r *runner) keepGivenUp(job *Job, fp string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.handled, r.job = fp, job
}

// settled reports whether the drive has been there long enough for "no
// disc" to mean it.
func (r *runner) settled() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return time.Since(r.backAt) > driveSettle
}

// setBusy notes whether the loop is running a job, to its very end.
func (r *runner) setBusy(on bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.busy = on
}

// savePausedJobs records what a restart needs the moment the service is told
// to stop. Stopping can then block for as long as the kernel needs to flush
// a copy to a slow share, or be killed, without losing the pause.
func (m *Manager) savePausedJobs() {
	m.mu.Lock()
	finishing := slices.Clone(m.finishing)
	jobs := slices.Clone(finishing)
	runners := append([]*runner(nil), m.runners...)
	for _, j := range m.recent { // one that waits for its drive has no runner
		j.mu.Lock()
		if j.retryDisc {
			jobs = append(jobs, j)
		}
		j.mu.Unlock()
	}
	m.mu.Unlock()
	for _, r := range runners {
		r.mu.Lock()
		if r.job != nil && !slices.Contains(jobs, r.job) {
			jobs = append(jobs, r.job)
		}
		r.mu.Unlock()
	}
	for _, job := range jobs {
		s := job.Snapshot()
		if s.Stage.Terminal() || job.rt == nil || s.onlyRead() || s.restarting || s.cancelled {
			continue
		}
		dir := workDir(job.rt.cfg, job)
		st, ok := readResumeState(dir)
		if !ok || slices.Contains(finishing, job) && st.JobID != s.ID {
			continue // nothing to carry on, or it is of a later rip of the disc
		}
		if err := markInterrupted(dir, s); err != nil {
			m.log.Warn("save paused job", "job", job.ID, "err", err)
		}
	}
}
