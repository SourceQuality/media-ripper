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
	"time"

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

// pausedState is what jobFile holds: the job, and a correction to its title
// that is still to be applied.
type pausedState struct {
	Job
	TitleChange *ReviewEdit `json:"title_change,omitempty"`
}

func readPaused(dir string) (*Job, error) {
	data, err := os.ReadFile(filepath.Join(dir, jobFile))
	if err != nil {
		return nil, err
	}
	var st pausedState
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, err
	}
	st.titleChange = st.TitleChange
	return &st.Job, nil
}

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

// savePaused keeps a job in its workspace, if it has got that far or would
// not start the same way again.
func (m *Manager) savePaused(job *Job, snap Job) {
	cfg, dir := job.rt.cfg, workDir(job.rt.cfg, job)
	switch {
	case snap.onlyRead():
		return
	case snap.restarting:
		m.endPause(dir) // its corrected title decides what is ripped
		return
	}
	_, err := os.Stat(filepath.Join(dir, resumeFile))
	if err != nil {
		if !snap.Manual && !snap.again || snap.Contribute || snap.Fingerprint == "" || !cfg.Output.Resume {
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
	job, err := readPaused(dir)
	st, ok := readResumeState(dir)
	if err != nil || !ok || !st.Interrupted || !cfg.Output.Resume || job.Fingerprint != fingerprint {
		return nil
	}
	return job
}

// onlyRead says a job was started for TheDiscDB, not to rip the disc. It
// leaves alone what an earlier job on the disc has to carry on.
func (j *Job) onlyRead() bool { return j.Contribute && !j.Manual }

// carryOn makes a new job the continuation of one that was cut short: one
// page, one history record and one Discord message per disc.
func (j *Job) carryOn(cut *Job) {
	j.ID, j.StartedAt, j.cut = cut.ID, cut.StartedAt, cut
	j.titleChange, j.PendingTitle = cut.titleChange, cut.PendingTitle
}

// endPause leaves nothing to carry on in the workspace of a job that is
// over. What it has ripped stays for the next one.
func (m *Manager) endPause(dir string) {
	if err := os.Remove(filepath.Join(dir, jobFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		m.log.Warn("end the pause", "path", dir, "err", err)
	}
	st, ok := readResumeState(dir)
	if !ok || !st.Interrupted {
		return
	}
	st.Interrupted = false
	data, err := json.MarshalIndent(st, "", "  ")
	if err == nil {
		err = atomicWriteFile(filepath.Join(dir, resumeFile), data)
	}
	if err != nil {
		m.log.Warn("end the pause", "path", dir, "err", err)
	}
}

// markInterrupted flags the workspace's resume record and keeps the job.
func markInterrupted(dir string, snap Job) error {
	path := filepath.Join(dir, resumeFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var st resumeState
	if err := json.Unmarshal(data, &st); err != nil {
		return err
	}
	if c := snap.cut; c != nil && !snap.Labelled {
		// It had not got to the rip: what the earlier one did still counts.
		keep := *c
		keep.Manual, keep.titleChange, keep.PendingTitle = snap.Manual, snap.titleChange, snap.PendingTitle
		snap = keep
	}
	st.JobID, st.Started, st.Interrupted, st.Updated = snap.ID, snap.StartedAt, true, time.Now()
	if data, err = json.MarshalIndent(st, "", "  "); err != nil {
		return err
	}
	if err := atomicWriteFile(path, data); err != nil {
		return err
	}
	if data, err = json.Marshal(pausedState{Job: snap, TitleChange: snap.titleChange}); err != nil {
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
		snap, err := readPaused(dir)
		if err != nil || !snap.Ejected || snap.Selection == nil {
			continue // the disc's runner resumes it when the disc is in
		}
		if done, err := m.work(snap.ID); err == nil {
			waiting = append(waiting, pausedRip{*snap, dir, done})
		}
	}
	// One after another, which can take hours.
	for _, p := range waiting {
		if ctx.Err() == nil {
			m.finishOffline(ctx, p.snap, p.dir)
		}
		p.done()
	}
}

// finishOffline delivers the titles a paused job had ripped but not yet
// delivered, imports them and records the job, as if it had never stopped.
func (m *Manager) finishOffline(ctx context.Context, snap Job, dir string) {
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
	if m.needsOCR(job) {
		job.logf("title card OCR needs the disc, reinsert it")
		return
	}
	m.setFinishing(job, true)
	m.remember(job)
	m.completeOffline(ctx, job, rs, snap, "carrying on after a restart; the disc was already ejected")
}

// completeOffline delivers what a job ripped but did not deliver, imports
// it and records the job. The caller has marked the job as finishing.
func (m *Manager) completeOffline(ctx context.Context, job *Job, rs *resume, snap Job, why string) {
	defer m.setFinishing(job, false)
	if err := rs.begin(job.ID, job.StartedAt); err != nil {
		m.log.Warn("resume state", "job", job.ID, "err", err)
	}
	m.log.Info("finishing a job without its disc", "job", job.ID, "title", displayTitle(job), "why", why)
	job.logf("%s", why)
	stop := make(chan struct{})
	go m.liveProgress(ctx, job, stop)
	defer func() {
		close(stop)
		m.finish(ctx, ejectedDrive{path: job.Drive}, job)
	}()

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
