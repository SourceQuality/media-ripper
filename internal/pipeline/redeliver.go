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

	"github.com/sourcequality/media-ripper/internal/notify"
	"github.com/sourcequality/media-ripper/internal/postprocess"
)

// A copy that fails leaves a finished rip in the workspace, so nothing more
// is needed from the disc. Such a job is finished from there: by a person
// (Retry delivery), or by itself when the library storage answers.

// expiryWarning is how long before a kept rip's removal a notice goes out.
const expiryWarning = 24 * time.Hour

var errNothingToDeliver = errors.New("nothing to copy for this disc")

// redeliverable returns the workspace a failed job can be finished from.
func (m *Manager) redeliverable(s Job) (string, error) { return m.keptRip(s, (*resume).delivered) }

// keptRip is the same with another way to tell which titles were copied.
func (m *Manager) keptRip(s Job, copied func(rs *resume, titleID int) (Output, bool)) (string, error) {
	if s.Stage != StageFailed || s.Selection == nil || len(s.Selection.Picks) == 0 || s.Contribute || s.DryRun {
		return "", errNothingToDeliver
	}
	dir := workDir(m.Config(), &s)
	if _, err := os.Stat(filepath.Join(dir, resumeFile)); err != nil {
		return "", fmt.Errorf("%w: rip was deleted", errNothingToDeliver)
	}
	rs := openResume(dir, &s, true)
	if id, _, _ := rs.restarted(); id != s.ID {
		return "", fmt.Errorf("%w: replaced by a later rip", errNothingToDeliver)
	}
	var missing []string
	for _, pick := range s.Selection.Picks {
		if _, ok := copied(rs, pick.Title.ID); ok {
			continue
		}
		if _, ok := rs.ripped(pick.Title.ID); !ok {
			missing = append(missing, pickName(pick))
		}
	}
	if len(missing) > 0 {
		return "", fmt.Errorf("%s not ripped, reinsert the disc", strings.Join(missing, ", "))
	}
	return dir, nil
}

// RetryDeliveries returns the ids of the failed jobs that can be finished
// without their disc right now, for the UI. While the library does not answer,
// titles that were copied there count as still there.
func (m *Manager) RetryDeliveries(failed []Job) map[string]bool {
	var kept []Job
	can, sure := map[string]bool{}, map[string]bool{}
	for _, s := range failed {
		if _, err := m.keptRip(s, (*resume).recorded); err == nil && !m.finishingDisc(s.Fingerprint) {
			kept, can[s.ID] = append(kept, s), true
		}
	}
	if len(kept) > 0 && m.lookAtLibrary(func() {
		for _, s := range kept {
			if m.canRetryDelivery(s) {
				sure[s.ID] = true
			}
		}
	}) {
		return sure
	}
	return can
}

func (m *Manager) canRetryDelivery(s Job) bool {
	if _, err := m.redeliverable(s); err != nil {
		return false
	}
	return !m.finishingDisc(s.Fingerprint)
}

// RetryDelivery finishes a failed job from its workspace in the background;
// copying can take hours. The outcome arrives like any job's.
func (m *Manager) RetryDelivery(id string) (Job, error) {
	m.mu.Lock()
	running := m.runCtx != nil
	m.mu.Unlock()
	if !running {
		return Job{}, errors.New("Media Ripper is not running")
	}
	ctx, end, err := m.startImport()
	if err != nil {
		return Job{}, err
	}
	job, rs, snap, err := m.claimRedelivery(id)
	if err != nil {
		end()
		return Job{}, err
	}
	go func() {
		defer end()
		m.completeOffline(ctx, job, rs, snap, "delivering again from the kept rip; the disc is not needed", func() {})
	}()
	return job.Snapshot(), nil
}

// claimRedelivery checks a job and marks its disc as being finished, so a
// second press or the same disc put back in waits for this attempt.
func (m *Manager) claimRedelivery(id string) (*Job, *resume, Job, error) {
	s, ok := m.Record(id)
	if !ok {
		return nil, nil, Job{}, errors.New("disc not found")
	}
	dir, err := m.redeliverable(s)
	if err != nil {
		return nil, nil, Job{}, err
	}
	rt := m.rt.Load()
	st, saved := readResumeState(dir)
	job := m.recentJob(id)
	known := job != nil
	if !known {
		job = new(Job)
		*job = s
		job.mu, job.rt = &sync.Mutex{}, rt
		if saved {
			job.titleChange = st.TitleChange
		}
	}
	if !st.TitleCard && needsOCR(rt, job.Snapshot()) {
		return nil, nil, Job{}, errors.New("title card OCR needs the disc, reinsert it")
	}
	m.mu.Lock()
	if m.clearing[id] {
		m.mu.Unlock()
		return nil, nil, Job{}, errCleared
	}
	for _, j := range m.finishing {
		if j.Fingerprint == s.Fingerprint {
			m.mu.Unlock()
			return nil, nil, Job{}, errors.New("already copying")
		}
	}
	for _, r := range m.runners {
		if j := r.current(); j != nil && j != job && j.Fingerprint == s.Fingerprint && !j.Snapshot().Stage.Terminal() {
			m.mu.Unlock()
			return nil, nil, Job{}, errors.New("disc is being read, try again when it finishes")
		}
	}
	m.finishing = append(m.finishing, job)
	m.mu.Unlock()
	if !known {
		m.remember(job)
	}
	job.set(func(j *Job) { // only now: an earlier attempt has used it until here
		j.rt, j.Ejected = rt, true
		j.Outputs, j.Activities, j.Error = nil, nil, ""
		j.Stage = StageDelivering
	})
	return job, openResume(dir, job, true), job.Snapshot(), nil
}

// retryFailedDeliveries finishes, one at a time, the failed jobs whose rip
// is complete. It runs when the library storage becomes usable, which is
// when a copy that could not reach it can succeed.
func (m *Manager) retryFailedDeliveries(ctx context.Context) {
	if !m.redelivering.CompareAndSwap(false, true) {
		return
	}
	defer m.redelivering.Store(false)
	entries, err := os.ReadDir(m.Config().RipDir())
	if err != nil {
		return
	}
	later := map[string]bool{}
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if ctx.Err() != nil {
			return
		}
		st, ok := readResumeState(filepath.Join(m.Config().RipDir(), e.Name()))
		if !ok || st.JobID == "" || st.Interrupted {
			continue // an interrupted job is the restart's to carry on
		}
		if !later[e.Name()] && !m.fitsToRewrite(st) { // the others make room first
			later[e.Name()] = true
			entries = append(entries, e)
			continue
		}
		job, rs, snap, err := m.claimRedelivery(st.JobID)
		if err != nil {
			continue
		}
		m.log.Info("library storage is usable; delivering a kept rip again", "job", snap.ID, "title", displayTitleSnap(snap))
		job.set(func(j *Job) { j.retried = true })
		m.completeOffline(ctx, job, rs, snap, "the library is reachable again; delivering the kept rip", func() {})
		job.set(func(j *Job) { j.retried = false })
	}
}

// fitsToRewrite reports whether the workspace has room for the second files
// that post-processing makes of a kept rip.
func (m *Manager) fitsToRewrite(st resumeState) bool {
	cfg := m.Config()
	if !postprocess.Rewrites(postOptions(cfg)) {
		return true
	}
	free, _, err := m.space(cfg.RipDir())
	if err != nil {
		return true
	}
	for _, t := range st.Titles {
		if file, processed := t.file(); file != "" && !processed {
			if f, err := os.Stat(file); err == nil && f.Size() > free {
				return false
			}
		}
	}
	return true
}

// deliverKept makes up for a copy that had to wait because the disc was in a
// drive again, when the job there ended before it ripped anything.
func (m *Manager) deliverKept(job *Job) {
	st, ok := readResumeState(workDir(m.Config(), job))
	if !ok || st.Interrupted || !undelivered(st) || st.JobID == "" || st.JobID == job.currentID() || m.storage.get().State != "ok" {
		return
	}
	m.redeliverAll()
}

// redeliverAll starts retryFailedDeliveries. A stop waits for it.
func (m *Manager) redeliverAll() {
	ctx, end, err := m.startImport()
	if err != nil {
		return
	}
	go func() {
		defer end()
		m.retryFailedDeliveries(ctx)
	}()
}

func readResumeState(dir string) (resumeState, bool) {
	var st resumeState
	data, err := os.ReadFile(filepath.Join(dir, resumeFile))
	if err != nil || json.Unmarshal(data, &st) != nil {
		return st, false
	}
	return st, true
}

// undelivered reports whether a resume record holds a rip that never
// reached the library.
func undelivered(st resumeState) bool {
	for _, t := range st.Titles {
		if t != nil && t.Ripped != "" {
			return true
		}
	}
	return false
}

// watchKeptRips warns before a rip that never reached the library expires.
func (m *Manager) watchKeptRips(ctx context.Context) {
	warned := map[string]bool{}
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		m.warnExpiringRips(ctx, warned, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (m *Manager) warnExpiringRips(ctx context.Context, warned map[string]bool, now time.Time) {
	cfg := m.Config()
	if !cfg.Output.Resume {
		return
	}
	entries, err := os.ReadDir(cfg.RipDir())
	if err != nil {
		return
	}
	for _, e := range entries {
		st, ok := readResumeState(filepath.Join(cfg.RipDir(), e.Name()))
		if !ok || warned[e.Name()] || !undelivered(st) {
			continue
		}
		left := st.Updated.Add(cfg.Output.ResumeMaxAge.D()).Sub(now)
		if left > expiryWarning {
			continue
		}
		warned[e.Name()] = true
		m.log.Warn("kept rip expires soon", "label", st.Label, "job", st.JobID, "expires", st.Updated.Add(cfg.Output.ResumeMaxAge.D()).Format(time.RFC3339))
		ev := notify.Event{Type: "expiring", JobID: st.JobID, Label: st.Label,
			Summary: fmt.Sprintf("Not copied to the library. Will be deleted after %s.", st.Updated.Add(cfg.Output.ResumeMaxAge.D()).Format("Jan 2 15:04 MST"))}
		if s, ok := m.Record(st.JobID); ok {
			ev.Title, ev.RetryDelivery = displayTitleSnap(s), m.canRetryDelivery(s)
		}
		m.rt.Load().notifier.Send(context.WithoutCancel(ctx), ev)
	}
}
