package pipeline

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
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

// titleTurn waits until no other disc is imported as the same movie or series.
func (m *Manager) titleTurn(ctx context.Context, kind arr.Kind, item int) (done func(), err error) {
	key := fmt.Sprintf("%s|%d", kind, item)
	for {
		m.mu.Lock()
		before := m.turns[key]
		if before == nil {
			mine := make(chan struct{})
			if m.turns == nil {
				m.turns = map[string]chan struct{}{}
			}
			m.turns[key] = mine
			m.mu.Unlock()
			return func() {
				m.mu.Lock()
				defer m.mu.Unlock()
				delete(m.turns, key)
				close(mine)
			}, nil
		}
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-before:
		}
	}
}

// beingWorkedOn reports whether a finished disc is claimed, or on its way
// into Radarr or Sonarr.
func (m *Manager) beingWorkedOn(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.claimed[id] || slices.ContainsFunc(m.finishing, func(j *Job) bool { return j.currentID() == id })
}

// importing shows a finished disc as being imported until done is called.
// Its titles are final meanwhile: a correction has to wait. It needs no
// drive, not even the one that still shows it as its last disc.
func (m *Manager) importing(job *Job) (done func()) {
	r := m.runnerOf(job)
	if r != nil && !r.letGo(job) {
		r = nil
	}
	var ejected bool
	job.set(func(j *Job) { j.titleFixed, ejected, j.Ejected = true, j.Ejected, true })
	job.setStage(StageHandoff, "importing")
	m.setFinishing(job, true)
	return func() {
		job.set(func(j *Job) { j.Ejected = ejected })
		m.setFinishing(job, false)
		if r != nil {
			r.keepLast(job)
		}
	}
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
// it, or to the end when wait is negative. It reports whether fn is done; if
// not, fn goes on, and the outcome shows on the disc. fn's context lasts as
// long as the service runs. The error says that fn did not start.
func (m *Manager) Background(wait time.Duration, fn func(ctx context.Context)) (bool, error) {
	done := make(chan struct{})
	ctx, end, err := m.startImport()
	if err != nil {
		return false, err
	}
	go func() {
		defer end()
		defer close(done)
		fn(ctx)
	}()
	var late <-chan time.Time
	if wait >= 0 {
		late = time.After(wait)
	}
	select {
	case <-done:
		return true, nil
	case <-late:
		return false, nil
	}
}

// startImport is called before an import goes on by itself. Run waits for
// end, so that a stop leaves every import recorded.
func (m *Manager) startImport() (ctx context.Context, end func(), err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx = cmp.Or(m.runCtx, m.until, context.Background()) // the last in tests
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
func (m *Manager) importApart(jobCtx context.Context, job *Job) bool {
	s := job.Snapshot()
	if len(s.Outputs) == 0 || job.rt.arrFor(s.Identity) == nil || !m.awaitEject(jobCtx, job) {
		return false
	}
	ctx, end, err := m.startImport()
	if err != nil {
		return false
	}
	// The next disc counts on what this one leaves behind.
	m.countDisc(job)
	m.keepImport(job)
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
		r.lastState, r.tray, r.lastLabel = drive.TrayOpen, drive.TrayOpen, ""
	}
}

// letGo stops showing a finished job as the drive's last one.
func (r *runner) letGo(job *Job) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.job != job || r.busy {
		return false
	}
	r.job = nil
	return true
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
// this machine knows as local: a library made of the staging folder. An app on
// Windows may spell it in another case.
func samePath(client *arr.Client, remote, local string) bool {
	return strings.EqualFold(filepath.Clean(client.LocalPath(remote)), filepath.Clean(local)) || strings.EqualFold(remote, client.RemotePath(filepath.ToSlash(local)))
}
