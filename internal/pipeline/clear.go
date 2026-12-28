package pipeline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// clearable reports whether a finished job's record can go: the disc came to
// nothing, or its import failed. A disc that went in keeps its record.
func clearable(s Job) bool {
	switch s.Stage {
	case StageFailed, StageCancelled, StageSkipped, StageReview: // the store keeps a review still open
		return true
	}
	return importFailed(s)
}

// ClearRecords removes jobs from the history and returns how many went. Jobs
// that run, that are still needed or that went in stay. Only the records go,
// with what was kept to show and contribute the disc: ripped files stay where
// they are, and a disc put back in still finds the titles kept for it.
func (m *Manager) ClearRecords(ids []string) (int, error) {
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	for _, id := range m.busyJobs() {
		delete(want, id)
	}
	gone, err := m.deps.Store.RemoveHistory(func(id string, raw json.RawMessage) bool {
		var j Job
		return want[id] && json.Unmarshal(raw, &j) == nil && clearable(j)
	})
	if err != nil {
		return 0, err
	}
	for _, id := range gone {
		if job := m.recentJob(id); job != nil && job.Snapshot().Stage.Terminal() {
			m.forget(job)
		}
		m.CancelDiscFolder(id)
		m.removeJobFiles(id)
	}
	if len(gone) > 0 {
		m.log.Info("history records cleared", "count", len(gone))
	}
	return len(gone), nil
}

// busyJobs lists the jobs being worked on, and those whose disc folder is
// being read.
func (m *Manager) busyJobs() []string {
	m.mu.Lock()
	jobs := append(append([]*Job(nil), m.recent...), m.finishing...)
	runners := append([]*runner(nil), m.runners...)
	var ids []string
	for id := range m.folderReading {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, r := range runners {
		if j := r.current(); j != nil {
			jobs = append(jobs, j)
		}
	}
	for _, j := range jobs {
		if s := j.Snapshot(); !s.Stage.Terminal() {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

// removeJobFiles deletes what the state folder keeps for a job's page: the
// scan, the file list, the folder and log for TheDiscDB, and the stills.
func (m *Manager) removeJobFiles(id string) {
	if id != filepath.Base(id) || strings.Trim(id, ".") == "" {
		return // no folder of its own
	}
	m.deps.Store.RemoveScan(id)
	_ = os.RemoveAll(m.folderDir(id))
	_ = os.Remove(m.logFile(id))
	m.forgetStills(id)
}
