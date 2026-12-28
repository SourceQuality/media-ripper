package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/sourcequality/media-ripper/internal/arr"
)

// importFailed reports whether a finished job left files that Radarr or
// Sonarr did not import, which a retry may still get in.
func importFailed(s Job) bool {
	if s.Stage != StageDone {
		return false
	}
	for _, o := range s.Outputs {
		if strings.HasPrefix(o.Import, "not imported") || strings.HasPrefix(o.Import, "not placed") {
			return true
		}
	}
	return false
}

var errNotFailed = errors.New("nothing to import for this disc")

// RetryImport runs the Radarr/Sonarr import of a finished job again, for
// files that a failed or interrupted import left in staging.
func (m *Manager) RetryImport(ctx context.Context, id string) (Job, error) {
	return m.retryImport(ctx, id, true, nil)
}

// retryImport runs a finished disc's import again. A failure is announced
// only when announce is set: background retries stay quiet until they work.
// prepare changes the disc before the import.
func (m *Manager) retryImport(ctx context.Context, id string, announce bool, prepare func(*Job) error) (Job, error) {
	release, err := m.claim(id)
	if err != nil {
		return Job{}, err
	}
	defer release()
	rt := m.rt.Load()
	job, err := m.finishedJob(id)
	if err != nil {
		return Job{}, err
	}
	s := job.Snapshot()
	if !importFailed(s) {
		return Job{}, errNotFailed
	}
	client := rt.arrFor(s.Identity)
	if client == nil {
		return Job{}, errors.New("Radarr/Sonarr is not configured")
	}
	for _, o := range s.Outputs {
		if !o.settled() {
			if _, err := os.Stat(o.Path); err != nil {
				return Job{}, fmt.Errorf("%s is no longer in staging", o.Path)
			}
		}
	}
	if prepare != nil {
		if err := prepare(job); err != nil {
			return Job{}, err
		}
	}
	job.set(func(j *Job) {
		j.rt = rt
		if j.DiscType == "" && hasBlurayTitles(*j) {
			j.DiscType = "Blu-ray disc" // records from before v0.13 did not keep it
		}
		// The outcome of this attempt replaces the last one's.
		j.Warnings = withoutApp(j.Warnings, client.Kind)
	})
	job.logf("import retried")
	defer m.importing(job)()
	m.arrHandoff(ctx, job)
	job.setStage(StageDone, "done")
	job.set(func(j *Job) { j.Elapsed = s.Elapsed }) // the disc's own time, not the days since

	s = job.Snapshot()
	if err := m.deps.Store.AppendHistory(historyRecord(s)); err != nil {
		m.log.Warn("write history", "err", err)
	}
	if !announce && importFailed(s) {
		return s, nil
	}
	ev := m.event(job, "done")
	ev.Elapsed, ev.Error, ev.ImportFailed, ev.InLibrary = s.Elapsed, strings.Join(s.Warnings, "; "), importFailed(s), onlyHeld(s)
	for _, o := range s.Outputs {
		ev.Outputs = append(ev.Outputs, o.Path)
	}
	rt.notifier.Send(context.WithoutCancel(ctx), ev)
	return s, nil
}

// An import that failed because the app did not answer is tried again in
// the background, a few times, further apart each time; nobody has to press
// Retry import for an app that was only busy.
var (
	importRetryAfter = []time.Duration{10 * time.Minute, time.Hour, 6 * time.Hour}
	importRetryEvery = 5 * time.Minute
)

// watchFailedImports looks after one app's imports. Each app takes one at a
// time, which can take hours, but the other one need not wait for it.
func (m *Manager) watchFailedImports(ctx context.Context, kind arr.Kind) {
	tried := map[string]int{}
	t := time.NewTicker(importRetryEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		m.retryFailedImports(ctx, kind, tried, time.Now())
	}
}

// importer is the app that imports a disc, "" for none.
func (m *Manager) importer(s Job) arr.Kind {
	if client := m.rt.Load().arrFor(s.Identity); client != nil {
		return client.Kind
	}
	return ""
}

// retryFailedImports retries an app's imports that are due; tried counts the
// attempts per job.
func (m *Manager) retryFailedImports(ctx context.Context, kind arr.Kind, tried map[string]int, now time.Time) {
	h, err := m.deps.Store.History(0)
	if err != nil {
		return
	}
	latest := map[string]Job{}
	var order []string
	for _, raw := range h {
		var j Job
		if json.Unmarshal(raw, &j) != nil {
			continue
		}
		if _, seen := latest[j.ID]; !seen {
			order = append(order, j.ID)
		}
		latest[j.ID] = j
	}
	for _, id := range order {
		j := latest[id]
		n := tried[id]
		if ctx.Err() != nil || !importFailed(j) || m.importer(j) != kind || !worthRetrying(j) || n >= len(importRetryAfter) || now.Sub(j.FinishedAt) < importRetryAfter[n] {
			continue
		}
		if live := m.liveJob(id); live != nil && !live.Snapshot().Stage.Terminal() {
			continue
		}
		tried[id] = n + 1
		r, err := m.retryImport(ctx, id, false, nil)
		switch {
		case errors.Is(err, errImporting), errors.Is(err, errNotFailed): // someone was quicker
		case err != nil:
			m.log.Warn("retry import", "job", id, "try", n+1, "err", err)
		case importFailed(r):
			m.log.Info("import still failing; trying again later", "job", id, "try", n+1)
		default:
			m.log.Info("import retried in the background", "job", id, "title", displayTitleSnap(r))
		}
	}
}

// misjudged reports whether an import failed as Radarr and Sonarr judged the
// file by a quality guessed from its name (v0.25 and earlier). Tried again it
// goes in, or is held with the library's file to choose from.
func misjudged(o Output) bool {
	return strings.Contains(o.Import, "upgrade for existing") && len(o.Library) == 0
}

// worthRetrying reports whether a job's failed imports, less those that wait
// for a person, all failed for a reason that is over or passes.
func worthRetrying(j Job) bool {
	any := false
	for _, o := range j.Outputs {
		if strings.HasPrefix(o.Import, "not imported") && !o.held() {
			if !transientImport(o.Import) && !misjudged(o) {
				return false
			}
			any = true
		}
	}
	return any
}

func hasBlurayTitles(j Job) bool {
	for _, t := range j.Titles {
		if strings.HasSuffix(t.Source, ".mpls") || strings.HasSuffix(t.Source, ".m2ts") {
			return true
		}
	}
	return false
}

// resumeImports finishes the imports that a restart cut short, each app's one
// after another.
func (m *Manager) resumeImports(ctx context.Context) {
	pending := map[arr.Kind][]string{}
	for _, id := range m.deps.Store.PendingImports() {
		s, ok := m.Record(id)
		if !ok {
			// Stopped before the job was recorded (a crash mid-import):
			// nothing to go on; the files stay in staging.
			_ = m.deps.Store.SetImportPending(id, false)
			continue
		}
		pending[m.importer(s)] = append(pending[m.importer(s)], id)
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	for _, ids := range pending {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, id := range ids {
				if ctx.Err() != nil {
					return
				}
				m.log.Info("resuming interrupted import", "job", id)
				if _, err := m.RetryImport(ctx, id); err != nil {
					if errors.Is(err, errImporting) {
						continue // someone was quicker
					}
					m.log.Warn("resume import", "job", id, "err", err)
					_ = m.deps.Store.SetImportPending(id, false)
				}
			}
		}()
	}
}

// jobOf makes a job of a record, to work on its files again.
func (m *Manager) jobOf(s Job) *Job {
	job := new(Job)
	*job = s
	job.mu, job.rt = &sync.Mutex{}, m.rt.Load()
	return job
}

// finishedJob is a finished disc to work on again: the one still in memory, or
// else one made of its record.
func (m *Manager) finishedJob(id string) (*Job, error) {
	if job := m.recentJob(id); job != nil {
		return job, nil
	}
	s, ok := m.Record(id)
	if !ok {
		return nil, errors.New("disc not found")
	}
	return m.jobOf(s), nil
}

// recentJob is the live job with this id, if it is still in memory.
func (m *Manager) recentJob(id string) *Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.recent {
		if j.currentID() == id {
			return j
		}
	}
	return nil
}
