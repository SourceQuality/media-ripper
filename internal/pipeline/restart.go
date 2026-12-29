package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/drive"
	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/selector"
)

// A restart is not a cancel: a job the service stops in the middle is
// paused. Its workspace is kept, and the next start carries it on under the
// same id: with the disc still in, the drive's runner resumes it (titles
// already ripped are reused); with the disc already ejected, the remaining
// copying and the import are finished from the workspace.

// jobFile is a paused job's snapshot, kept in its workspace.
const jobFile = "job.json"

// readPaused returns the paused job in a workspace.
func readPaused(dir string) (*Job, bool) {
	data, err := os.ReadFile(filepath.Join(dir, jobFile))
	st, ok := readResumeState(dir)
	if err != nil || !ok || !st.Interrupted {
		return nil, false
	}
	job := &Job{}
	if json.Unmarshal(data, job) != nil {
		return nil, false
	}
	job.titleChange = st.TitleChange
	return job, true
}

// shuttingDown reports whether the service is stopping.
func (m *Manager) shuttingDown() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runCtx != nil && m.runCtx.Err() != nil
}

// importCutShort reports whether an import only ended because the service is
// stopping. The next start carries on with it.
func (m *Manager) importCutShort(s Job) bool {
	return s.Stage == StageDone && m.shuttingDown() && slices.ContainsFunc(s.Outputs, func(o Output) bool { return o.Import == importInterrupted })
}

// pausedByShutdown reports whether a job ended only because the service
// is stopping.
func (m *Manager) pausedByShutdown(s Job) bool {
	switch s.Stage {
	case StageDone, StageReview, StageSkipped:
		return false
	}
	return !s.cancelled && m.shuttingDown()
}

// pauseForRestart keeps what a job needs to carry on after the restart:
// no history record, no failure notice, and the disc stays in.
func (m *Manager) pauseForRestart(ctx context.Context, d drive.Drive, job *Job) {
	snap := job.Snapshot()
	m.savePaused(job, snap)
	m.saveInventory(job)
	m.log.Info("paused for a restart; carries on at the next start", "drive", job.Drive, "job", job.ID, "title", displayTitle(job))
	ev := m.event(job, "interrupted")
	if !snap.Ejected {
		snap.Stage = StageRipping // the title in progress starts over
	}
	ev.Items, ev.Summary = progressLines(snap)
	ev.Summary = "⏸ Media Ripper is restarting. The rip resumes automatically."
	job.rt.notifier.Send(context.WithoutCancel(ctx), ev)
	_ = d.Lock(false)
}

// savePaused keeps a job in its workspace, if it has got that far or would
// not start the same way again.
func (m *Manager) savePaused(job *Job, snap Job) {
	cfg, dir := job.rt.cfg, workDir(job.rt.cfg, job)
	switch {
	case snap.onlyRead():
		return
	case snap.restarting:
		m.endPause(dir, nil) // its corrected title decides what is ripped
		return
	}
	_, err := os.Stat(filepath.Join(dir, resumeFile))
	if err != nil {
		if !snap.Manual && !snap.again || snap.Fingerprint == "" || !cfg.Output.Resume {
			return
		}
		// Nothing is ripped yet, but a person asked to label this disc or to
		// rip it again.
		if err = os.MkdirAll(dir, 0o775); err == nil {
			err = openResume(dir, job, true).begin(snap.ID, snap.StartedAt)
		}
	}
	if err == nil {
		err = markInterrupted(dir, snap)
	}
	if err != nil {
		m.log.Warn("save paused job", "job", job.ID, "err", err)
	}
}

// pausedJob is the job on a disc that was cut short and is to be carried on.
func pausedJob(cfg *config.Config, fingerprint string) *Job {
	dir := workDir(cfg, &Job{Fingerprint: fingerprint})
	job, ok := readPaused(dir)
	if !ok || !cfg.Output.Resume || job.Fingerprint != fingerprint {
		return nil
	}
	if st, _ := readResumeState(dir); st.Importing {
		return nil // it needs no disc (finishEjected)
	}
	return job
}

// selectionBefore is what a job that was cut short took from its disc, nil if
// the disc's titles are not the same any more.
func selectionBefore(cut *Job, disc *makemkv.Disc) *selector.Selection {
	if cut == nil || cut.Selection == nil {
		return nil
	}
	byID := map[int]*makemkv.Title{}
	for _, t := range disc.Titles {
		byID[t.ID] = t
	}
	sel := *cut.Selection
	sel.Picks = slices.Clone(sel.Picks)
	for i, p := range sel.Picks {
		t := byID[p.Title.ID]
		if t == nil || absDur(t.Duration-p.Title.Duration) >= 2*time.Second {
			return nil
		}
		sel.Picks[i].Title = t
	}
	return &sel
}

// identifiedBefore takes over what a job that was cut short knew of its disc.
// Asked again, a lookup can fail, or number the episodes on from another disc.
func (j *Job) identifiedBefore(disc *makemkv.Disc) *selector.Selection {
	j.mu.Lock()
	defer j.mu.Unlock()
	sel := selectionBefore(j.cut, disc)
	if sel == nil || len(sel.Picks) == 0 || j.cut.Identity == nil || !j.cut.Identity.Identified() {
		return nil
	}
	c := j.cut
	j.Identity, j.Selection, j.Part = c.Identity, sel, c.Part
	j.Catalog, j.CatalogMatched, j.CatalogCompared, j.CatalogDisc, j.HashMatched = c.Catalog, c.CatalogMatched, c.CatalogCompared, c.CatalogDisc, c.HashMatched
	return sel
}

// onlyRead says a job was started for TheDiscDB, not to rip the disc. It
// leaves alone what an earlier job on the disc has to carry on.
func (j *Job) onlyRead() bool { return j.Contribute && !j.Manual }

// begin makes a job its drive's, and the continuation of the one that was cut
// short on its disc: one page, one history record and one Discord message per
// disc. It reports false when that one was cancelled a moment ago, or is
// being copied.
func (m *Manager) begin(r *runner, job *Job) bool {
	key := r.key()
	var left []*Job
	defer func() { // without the lock
		for _, j := range left {
			m.leftBehind(j)
		}
	}()
	m.mu.Lock()
	defer m.mu.Unlock()
	if rec := m.driveRetries[key]; rec != nil && rec.gaveUp != nil {
		return false
	}
	for _, j := range m.finishing {
		if j.Fingerprint == job.Fingerprint {
			return false
		}
	}
	cut, live := job.cut, false
	recent := make([]*Job, 0, len(m.recent)+1)
	for _, j := range m.recent {
		j.mu.Lock()
		same, waits, over := cut != nil && j.ID == cut.ID, j.retryDisc, j.Stage.Terminal()
		if same && waits {
			cut.titleChange = j.titleChange // it may have come since
		}
		live = live || same && !waits && !over
		here := waits && j.driveKeyLocked() == key
		drop := same && (waits || over) || here && j.Fingerprint == job.Fingerprint
		if here && !drop {
			j.retryDisc = false
			left = append(left, j)
		}
		j.mu.Unlock()
		if !drop {
			recent = append(recent, j)
			continue
		}
		for _, o := range m.runners {
			o.mu.Lock()
			if o.job == j {
				o.job = nil
			}
			o.mu.Unlock()
		}
	}
	m.recent = recent
	if cut != nil {
		if !live { // else in another drive, where it waits for its labels
			job.ID, job.StartedAt = cut.ID, cut.StartedAt
		}
		if job.titleChange = cut.titleChange; job.titleChange != nil {
			job.PendingTitle = editLabel(*job.titleChange)
		}
	}
	r.mu.Lock()
	r.job = job
	r.next = "" // once, for this disc
	r.mu.Unlock()
	m.rememberLocked(job)
	return true
}

// leftBehind ends a job that waited for its drive when another disc is in the
// drive. Put in again, its own disc carries it on.
func (m *Manager) leftBehind(job *Job) {
	snap := job.Snapshot()
	if snap.moved { // it only waited for labels
		job.set(func(j *Job) { j.moved, j.removed, j.Ejected = false, true, true })
		job.setStage(StageSkipped, discRemoved)
		m.finish(context.Background(), ejectedDrive{path: job.Drive}, job)
		return
	}
	m.savePaused(job, snap) // its title may have been corrected meanwhile
	if snap.titleChange == nil {
		m.countEpisodes(snap, true) // the next disc does not get its episodes
	}
	job.set(func(j *Job) { j.Error = "Drive disconnected before the rip finished. Reinsert the disc to finish it." })
	job.setStage(StageFailed, "failed")
	snap = job.Snapshot()
	if err := m.deps.Store.AppendHistory(historyRecord(snap)); err != nil {
		m.log.Warn("write history", "job", job.ID, "err", err)
	}
	ev := m.event(job, "failed")
	ev.Error, ev.Elapsed = snap.Error, snap.Elapsed
	if lines, summary := progressLines(snap); lines != nil {
		ev.Items, ev.Summary = lines, summary
	}
	job.rt.notifier.Send(context.Background(), ev)
}

// asked says a job that failed is to start the same way when its disc is put
// in again: a person has labelled the disc, corrected its title or asked for
// it to be ripped once more.
func (j *Job) asked() bool {
	return j.cut != nil && (j.Manual || j.again || j.titleChange != nil) || j.readFailed && (j.Labelled || j.titleChange != nil)
}

// endPause leaves nothing to carry on in the workspace of a job that is
// over. What it has ripped stays for the next one, and a correction to its
// title for when only the copy failed.
func (m *Manager) endPause(dir string, title *ReviewEdit) {
	keepMu.Lock()
	defer keepMu.Unlock()
	if err := os.Remove(filepath.Join(dir, jobFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		m.log.Warn("end the pause", "path", dir, "err", err)
	}
	resumeFileMu.Lock()
	defer resumeFileMu.Unlock()
	st, ok := readResumeState(dir)
	if !ok || !st.Interrupted && st.TitleChange == title {
		return
	}
	st.Interrupted, st.Importing, st.TitleChange = false, false, title
	data, err := json.MarshalIndent(st, "", "  ")
	if err == nil {
		err = atomicWriteFile(filepath.Join(dir, resumeFile), data)
	}
	if err != nil {
		m.log.Warn("end the pause", "path", dir, "err", err)
	}
}

// keepImport keeps a job whose disc is out, so that a crash in the middle of
// its import does not lose it: the import is carried on from there. The files
// are where they are now, also when they were renamed or joined.
func (m *Manager) keepImport(job *Job) {
	s := job.Snapshot()
	dir := workDir(job.rt.cfg, job)
	st, ok := readResumeState(dir)
	if !ok || st.JobID != s.ID || !s.Ejected || !job.rt.cfg.Output.Resume {
		return
	}
	m.countDisc(job) // it is not ripped again
	if err := markStopped(dir, s, true); err != nil {
		m.log.Warn("save job for a restart", "job", job.ID, "err", err)
	}
}

// markInterrupted flags the workspace's resume record and keeps the job.
func markInterrupted(dir string, snap Job) error { return markStopped(dir, snap, false) }

func markStopped(dir string, snap Job, importing bool) error {
	resumeFileMu.Lock()
	defer resumeFileMu.Unlock()
	path := filepath.Join(dir, resumeFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var st resumeState
	if err := json.Unmarshal(data, &st); err != nil {
		return err
	}
	if st.Importing && st.JobID != snap.ID {
		return nil // the earlier job's import still goes on from here
	}
	if c := snap.cut; c != nil && !snap.Labelled {
		// It had not got to the rip: what the earlier one did still counts.
		keep := *c
		keep.Manual, keep.titleChange = snap.Manual, snap.titleChange
		snap = keep
	}
	st.Interrupted, st.Importing = true, st.Importing || importing
	st.Updated, st.TitleChange = time.Now(), snap.titleChange
	if st.JobID == "" { // else what is ripped so far may be another job's
		st.JobID, st.Started = snap.ID, snap.StartedAt
	}
	if data, err = json.MarshalIndent(st, "", "  "); err != nil {
		return err
	}
	if err := atomicWriteFile(path, data); err != nil {
		return err
	}
	if data, err = json.Marshal(snap); err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(dir, jobFile), data)
}

// paused reports whether a workspace is that of a paused job.
func paused(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, jobFile))
	return err == nil
}

func atomicWriteFile(path string, data []byte) error {
	// Its own temp name: a job in progress may be saving the same file.
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, 0o644)
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// pausedRip is a paused job whose disc has been ripped and is out.
type pausedRip struct {
	job  *Job
	rs   *resume
	snap Job    // as it was saved
	done func() // ends m.work
}

// pausedRips finds these jobs and has them count as finishing at once, the
// earliest first: the next disc of a season or a film has to know of all of
// them, and people see that they wait.
func (m *Manager) pausedRips() []pausedRip {
	cfg := m.Config()
	entries, err := os.ReadDir(cfg.RipDir())
	if err != nil {
		return nil
	}
	var out []pausedRip
	for _, e := range entries {
		dir := filepath.Join(cfg.RipDir(), e.Name())
		snap, ok := readPaused(dir)
		if !ok || !snap.Ejected || snap.Selection == nil {
			continue // the disc's runner resumes it when the disc is in
		}
		done, err := m.work(snap.ID)
		if err != nil {
			continue
		}
		p := pausedRip{job: new(Job), snap: *snap, done: done}
		*p.job = *snap
		p.job.mu, p.job.rt = &sync.Mutex{}, m.rt.Load()
		p.rs = openResume(dir, p.job, true)
		if _, _, ok := p.rs.restarted(); !ok {
			done() // not ours to carry on
			continue
		}
		if !p.importing() && !p.rs.state.TitleCard && needsOCR(p.job.rt, *snap) {
			done()
			m.log.Warn("title card OCR needs the disc, reinsert it", "job", snap.ID, "label", snap.Label)
			continue
		}
		p.job.holdRips(p.rs) // the next disc may wait for their room
		p.job.set(func(j *Job) {
			j.Activities, j.Error, j.Message = nil, "", waitingForCopy
			j.Stage = StageDelivering
			j.queued = !p.importing()
			if !p.importing() {
				j.Outputs = nil // told again as they are found
				j.record = p.rs
			}
		})
		out = append(out, p)
	}
	slices.SortStableFunc(out, func(a, b pausedRip) int { return a.snap.StartedAt.Compare(b.snap.StartedAt) })
	for _, p := range out {
		if !p.importing() {
			m.carryAhead(p.job)
		}
		m.setFinishing(p.job, true)
		m.remember(p.job)
	}
	return out
}

// importing reports whether only the import is left.
func (p pausedRip) importing() bool { return p.rs.state.Importing && len(p.snap.Outputs) > 0 }

// finishEjected carries these jobs on without their discs.
func (m *Manager) finishEjected(ctx context.Context, waiting []pausedRip) {
	// The copying is done one after another. The imports go on by themselves:
	// one can take hours, and the next may be for the other app.
	var wg sync.WaitGroup
	defer wg.Wait()
	finish := func(p pausedRip) (copied chan struct{}) {
		copied = make(chan struct{})
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer p.done()
			done := sync.OnceFunc(func() { close(copied) })
			defer done()
			m.completeOffline(ctx, p.job, p.rs, p.snap, "carrying on after a restart; the disc was already ejected", done)
		}()
		return copied
	}
	var copies []pausedRip
	for _, p := range waiting {
		if p.importing() {
			finish(p)
		} else {
			copies = append(copies, p)
		}
	}
	for _, p := range copies {
		if ctx.Err() != nil { // still saved as it was
			m.setFinishing(p.job, false)
			p.done()
			continue
		}
		<-finish(p)
	}
}

// completeOffline delivers what a job ripped but did not deliver, imports
// it and records the job. The caller has marked the job as finishing. copied
// is called when only the import is left.
func (m *Manager) completeOffline(ctx context.Context, job *Job, rs *resume, snap Job, why string, copied func()) {
	defer m.setFinishing(job, false)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	job.set(func(j *Job) { j.cancel, j.cancelled, j.queued = cancel, false, false })
	importing := rs.state.Importing && len(snap.Outputs) > 0
	if !importing { // else it stays as it was saved, for another crash
		// One that a restart cut short stays marked as that all the time: a
		// crash right now would lose it.
		if id, _, cut := rs.restarted(); !cut || id != job.ID {
			if err := rs.begin(job.ID, job.StartedAt); err != nil {
				m.log.Warn("resume state", "job", job.ID, "err", err)
			}
		}
		job.set(func(j *Job) { j.record = rs })
		m.carryAhead(job)
		job.holdRips(rs)
		m.keepCopy(job)
	}
	m.log.Info("finishing a job without its disc", "job", job.ID, "title", displayTitle(job), "why", why)
	job.logf("%s", why)
	stop := make(chan struct{})
	go m.liveProgress(ctx, job, stop)
	defer func() {
		close(stop)
		m.finish(ctx, ejectedDrive{path: job.Drive}, job)
	}()

	if importing {
		// The app may have taken some of the files already; the import sorts
		// that out.
		job.set(func(j *Job) { j.Outputs, j.titleFixed, j.counted = snap.Outputs, true, true })
		copied()
		m.settle(ctx, job)
		return
	}
	disc := &makemkv.Disc{Type: snap.DiscType}
	var missing []string
	for _, pick := range snap.Selection.Picks {
		if ctx.Err() != nil {
			job.setStage(StageCancelled, "cancelled")
			return
		}
		if out, ok := rs.delivered(pick.Title.ID); ok {
			job.set(func(j *Job) { j.Outputs = append(j.Outputs, out) })
			continue
		}
		file, ok := rs.ripped(pick.Title.ID)
		if !ok {
			missing = append(missing, pickName(pick))
			continue
		}
		if err := m.copyTitle(ctx, job, rs, disc, pick, file); err != nil {
			m.fail(job, err)
			return
		}
		job.letGo(pick.Title.ID)
	}
	if len(missing) > 0 {
		m.fail(job, fmt.Errorf("%s not ripped before the restart, reinsert the disc", strings.Join(missing, ", ")))
		return
	}
	if !m.applyTitleChange(job) {
		job.setStage(StageDone, "done")
		return
	}
	copied()
	m.settle(ctx, job)
}

// setFinishing tracks the jobs finished without their disc, for the UI and
// so the same disc put back in meanwhile waits for it.
func (m *Manager) setFinishing(job *Job, on bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.finishing[:0]
	for _, j := range m.finishing {
		if j != job {
			out = append(out, j)
		}
	}
	if on {
		out = append(out, job)
	}
	m.finishing = out
}

// finishingJob reports whether a job goes on without its drive.
func (m *Manager) finishingJob(job *Job) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Contains(m.finishing, job)
}

// beingImported reports whether a file is one that Radarr or Sonarr may be
// copying, for a job that goes on without its drive.
func (m *Manager) beingImported(path string) bool {
	m.mu.Lock()
	working := slices.Clone(m.finishing)
	m.mu.Unlock()
	for _, j := range working {
		for _, o := range j.Snapshot().Outputs {
			if o.Path == path {
				return true
			}
		}
	}
	return false
}

// finishingDisc reports whether a job goes on without its disc, this one.
func (m *Manager) finishingDisc(fp string) bool { return m.finishingID(fp) != "" }

// finishingID is that job's id.
func (m *Manager) finishingID(fp string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.finishing {
		if j.Fingerprint == fp {
			return j.ID
		}
	}
	return ""
}

// ejectedDrive stands in for the drive of a job whose disc is gone.
type ejectedDrive struct{ path string }

func (d ejectedDrive) Path() string                         { return d.path }
func (d ejectedDrive) Status() (drive.Status, error)        { return drive.TrayOpen, nil }
func (d ejectedDrive) Eject() error                         { return nil }
func (d ejectedDrive) CloseTray() error                     { return errors.New("not the job's drive") }
func (d ejectedDrive) Lock(bool) error                      { return nil }
func (d ejectedDrive) Fingerprint() (string, string, error) { return "", "", errors.New("no disc") }
