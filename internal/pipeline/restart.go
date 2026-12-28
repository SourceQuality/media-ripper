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

	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/drive"
	"github.com/sourcequality/media-ripper/internal/makemkv"
)

// A restart is not a cancel: a job the service stops in the middle is
// paused. Its workspace is kept, and the next start carries it on under the
// same id: with the disc still in, the drive's runner resumes it (titles
// already ripped are reused); with the disc already ejected, the remaining
// copying and the import are finished from the workspace.

// jobFile is a paused job's snapshot, kept in its workspace.
const jobFile = "job.json"

// shuttingDown reports whether the service is stopping.
func (m *Manager) shuttingDown() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runCtx != nil && m.runCtx.Err() != nil
}

// pausedByShutdown reports whether a job ended only because the service
// is stopping.
func (m *Manager) pausedByShutdown(s Job) bool {
	switch s.Stage {
	case StageDone, StageReview, StageSkipped:
		return false
	}
	return m.shuttingDown()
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

// savePaused keeps a job in its workspace, if it has got that far.
func (m *Manager) savePaused(job *Job, snap Job) {
	cfg, dir := job.rt.cfg, workDir(job.rt.cfg, job)
	_, err := os.Stat(filepath.Join(dir, resumeFile))
	if err != nil {
		if !snap.Manual || snap.Contribute || snap.Fingerprint == "" || !cfg.Output.Resume {
			return
		}
		// Nothing is ripped yet, but a person wants to label this disc.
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
	data, err := os.ReadFile(filepath.Join(dir, jobFile))
	st, ok := readResumeState(dir)
	if err != nil || !ok || !st.Interrupted || !cfg.Output.Resume {
		return nil
	}
	job := &Job{}
	if json.Unmarshal(data, job) != nil || job.Fingerprint != fingerprint {
		return nil
	}
	return job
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
	path := filepath.Join(dir, resumeFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var st resumeState
	if err := json.Unmarshal(data, &st); err != nil {
		return err
	}
	if st.Interrupted && st.JobID != snap.ID {
		return nil // still the earlier job's: this one had not taken it over
	}
	st.Interrupted, st.Importing = true, st.Importing || importing
	if st.JobID == "" {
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

// finishEjected carries on, without the disc, the paused jobs whose disc
// had already been ripped and ejected.
func (m *Manager) finishEjected(ctx context.Context) {
	cfg := m.Config()
	entries, err := os.ReadDir(cfg.RipDir())
	if err != nil {
		return
	}
	type pausedRip struct {
		snap Job
		dir  string
		done func()
	}
	var waiting []pausedRip
	for _, e := range entries {
		dir := filepath.Join(cfg.RipDir(), e.Name())
		data, err := os.ReadFile(filepath.Join(dir, jobFile))
		if err != nil {
			continue
		}
		var snap Job
		if json.Unmarshal(data, &snap) != nil || !snap.Ejected || snap.Selection == nil {
			continue // the disc's runner resumes it when the disc is in
		}
		if done, err := m.work(snap.ID); err == nil {
			waiting = append(waiting, pausedRip{snap, dir, done})
		}
	}
	// The copying is done one after another. The imports go on by themselves:
	// one can take hours, and the next may be for the other app.
	var wg sync.WaitGroup
	defer wg.Wait()
	for _, p := range waiting {
		if ctx.Err() != nil {
			p.done()
			continue
		}
		copied := make(chan struct{})
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer p.done()
			done := sync.OnceFunc(func() { close(copied) })
			defer done()
			m.finishOffline(ctx, p.snap, p.dir, done)
		}()
		<-copied
	}
}

// finishOffline delivers the titles a paused job had ripped but not yet
// delivered, imports them and records the job, as if it had never stopped.
// copied is called when only the import is left.
func (m *Manager) finishOffline(ctx context.Context, snap Job, dir string, copied func()) {
	job := new(Job)
	*job = snap
	job.mu, job.rt = &sync.Mutex{}, m.rt.Load()
	job.set(func(j *Job) {
		j.Outputs, j.Activities, j.Error = nil, nil, ""
		j.Stage = StageDelivering
	})
	rs := openResume(dir, job, true)
	if _, _, ok := rs.restarted(); !ok {
		return // not ours to carry on
	}
	if !rs.state.Importing && m.needsOCR(job) {
		job.logf("title card OCR needs the disc, reinsert it")
		return
	}
	m.setFinishing(job, true)
	m.remember(job)
	m.completeOffline(ctx, job, rs, snap, "carrying on after a restart; the disc was already ejected", copied)
}

// completeOffline delivers what a job ripped but did not deliver, imports
// it and records the job. The caller has marked the job as finishing. copied
// is called when only the import is left.
func (m *Manager) completeOffline(ctx context.Context, job *Job, rs *resume, snap Job, why string, copied func()) {
	defer m.setFinishing(job, false)
	importing := rs.state.Importing && len(snap.Outputs) > 0
	if !importing { // else it stays as it was saved, for another crash
		if err := rs.begin(job.ID, job.StartedAt); err != nil {
			m.log.Warn("resume state", "job", job.ID, "err", err)
		}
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
		file2, err := m.postProcess(ctx, job, pick, file)
		if err == nil {
			var out Output
			if out, err = m.deliver(ctx, job, disc, pick, file2); err == nil {
				out.RippedAs = filepath.Base(file)
				job.set(func(j *Job) {
					for k := range j.Outputs {
						if j.Outputs[k].Path == out.Path {
							j.Outputs[k].RippedAs = out.RippedAs
						}
					}
				})
				err = rs.markDelivered(pick.Title.ID, out)
			}
		}
		if err != nil {
			m.fail(job, err)
			return
		}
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

// finishingDisc reports whether a disc's paused job is being finished.
func (m *Manager) finishingDisc(fp string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.finishing {
		if j.Fingerprint == fp {
			return true
		}
	}
	return false
}

// ejectedDrive stands in for the drive of a job whose disc is gone.
type ejectedDrive struct{ path string }

func (d ejectedDrive) Path() string                         { return d.path }
func (d ejectedDrive) Status() (drive.Status, error)        { return drive.TrayOpen, nil }
func (d ejectedDrive) Eject() error                         { return nil }
func (d ejectedDrive) CloseTray() error                     { return errors.New("not the job's drive") }
func (d ejectedDrive) Lock(bool) error                      { return nil }
func (d ejectedDrive) Fingerprint() (string, string, error) { return "", "", errors.New("no disc") }
