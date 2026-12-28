package pipeline

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/sourcequality/media-ripper/internal/arr"
	"github.com/sourcequality/media-ripper/internal/drive"
)

// Radarr and Sonarr copy a large film for as long as the disks take, which
// can be hours, one import at a time. So nothing waits for an import that
// does not have to: the drive takes the next disc, other discs can be
// approved or corrected, and a person's request is answered while the import
// goes on.

// slowestCopy is the slowest an import is expected to copy, in bytes per
// second. It takes that long before an app that says it is still at work is
// taken to be stuck.
const slowestCopy = 5 << 20

// importWait is how long Radarr or Sonarr may work on these files: the
// configured time, and more the larger they are.
func importWait(rt *runtime, outs []Output) time.Duration {
	var size int64
	for _, o := range outs {
		size += o.Size
	}
	return rt.cfg.Arr.ImportTimeout.D() + time.Duration(size/slowestCopy)*time.Second
}

var errImporting = errors.New("already importing")

// claim reserves a finished disc's files, so that its import, a correction
// and the check of its import do not get in each other's way. It fails while
// the disc is still being worked on.
func (m *Manager) claim(id string) (release func(), err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.clearing[id] {
		return nil, errCleared
	}
	if m.claimed[id] {
		return nil, errImporting
	}
	for _, j := range append(append([]*Job(nil), m.finishing...), m.recent...) {
		if s := j.Snapshot(); s.ID == id && !s.Stage.Terminal() {
			if s.Stage == StageHandoff {
				return nil, errImporting
			}
			return nil, errors.New("disc is still in progress")
		}
	}
	if m.claimed == nil {
		m.claimed = map[string]bool{}
	}
	m.claimed[id] = true
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.claimed, id)
	}, nil
}

// importing shows a finished disc as being imported until done is called.
// Its titles are final meanwhile: a correction has to wait.
func (m *Manager) importing(job *Job) (done func()) {
	job.set(func(j *Job) { j.titleFixed = true })
	job.setStage(StageHandoff, "importing")
	m.setFinishing(job, true)
	return func() { m.setFinishing(job, false) }
}

// liveJob is the job with this id that is being worked on, or else the one
// still in memory.
func (m *Manager) liveJob(id string) *Job {
	m.mu.Lock()
	for _, j := range m.finishing {
		if j.currentID() == id {
			m.mu.Unlock()
			return j
		}
	}
	m.mu.Unlock()
	return m.recentJob(id)
}

// Background runs an import that a person asked for and waits up to wait for
// it. It reports whether fn is done; if not, fn goes on, and the outcome
// shows on the disc. fn's context lasts as long as the service runs.
func (m *Manager) Background(wait time.Duration, fn func(ctx context.Context)) bool {
	done := make(chan struct{})
	ctx, end, err := m.startImport()
	if err != nil {
		return false
	}
	go func() {
		defer end()
		defer close(done)
		fn(ctx)
	}()
	select {
	case <-done:
		return true
	case <-time.After(wait):
		return false
	}
}

// startImport is called before an import goes on by itself. Run waits for
// end, so that a stop leaves every import recorded.
func (m *Manager) startImport() (ctx context.Context, end func(), err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx = m.runCtx
	if ctx == nil {
		ctx = context.Background() // not running, as in tests
	}
	if ctx.Err() != nil {
		return nil, nil, errors.New("Media Ripper is stopping")
	}
	m.running.Add(1)
	m.imports.Add(1)
	return ctx, func() { m.imports.Done(); m.running.Done() }, nil
}

// waitImports waits, once Run's context is done, for the imports under way
// to be recorded as interrupted.
func (m *Manager) waitImports() {
	m.mu.Lock() // whoever has it may be starting one; none starts later
	m.mu.Unlock()
	m.imports.Wait()
}

// importApart imports a job whose disc has left the drive on its own, so
// that the drive takes the next disc meanwhile. It reports whether it does;
// the job is then no longer the drive's.
func (m *Manager) importApart(job *Job) bool {
	s := job.Snapshot()
	if !s.Ejected || len(s.Outputs) == 0 || job.rt.arrFor(s.Identity) == nil {
		return false
	}
	ctx, end, err := m.startImport()
	if err != nil {
		return false
	}
	// The next disc counts on what this one leaves behind.
	m.countDisc(job)
	job.set(func(j *Job) { j.counted = true })
	// After a crash the import is carried on from the workspace.
	if dir := workDir(job.rt.cfg, job); job.rt.cfg.Output.Resume {
		if err := markInterrupted(dir, job.Snapshot()); err != nil {
			m.log.Warn("save job for a restart", "job", job.ID, "err", err)
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	job.set(func(j *Job) { j.cancel = cancel })
	m.setFinishing(job, true)
	r := m.runnerOf(job)
	if r != nil {
		r.release(job)
	}
	go func() {
		defer end()
		defer cancel()
		defer m.setFinishing(job, false)
		defer func() {
			if r != nil {
				r.keepLast(job)
			}
		}()
		stop := make(chan struct{})
		go m.liveProgress(ctx, job, stop)
		defer func() {
			if rec := recover(); rec != nil {
				m.log.Error("job panicked", "job", job.ID, "panic", rec)
				job.set(func(j *Job) { j.Error = fmt.Sprintf("internal error: %v", rec) })
				job.setStage(StageFailed, "internal error")
			}
			close(stop)
			m.finish(ctx, ejectedDrive{path: job.Drive}, job)
		}()
		m.settle(ctx, job)
	}()
	return true
}

// release frees the drive of a job that goes on without it. The disc is out.
func (r *runner) release(job *Job) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.job == job {
		r.job, r.handled = nil, ""
		r.lastState, r.lastLabel = drive.TrayOpen, ""
	}
}

// keepLast shows a job that ended apart as the drive's last one, unless
// another disc went in meanwhile.
func (r *runner) keepLast(job *Job) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.job == nil {
		r.job = job
	}
}

// samePath reports whether a file as the app lists it is the very file that
// this machine knows as local: a library made of the staging folder.
func samePath(client *arr.Client, remote, local string) bool {
	return filepath.Clean(client.LocalPath(remote)) == filepath.Clean(local) || remote == client.RemotePath(filepath.ToSlash(local))
}
