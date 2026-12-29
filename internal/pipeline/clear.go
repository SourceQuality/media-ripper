package pipeline

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sourcequality/media-ripper/internal/metadata"
)

// clearable reports whether a finished job's record can go: nothing of the
// disc reached the library.
func clearable(s Job) bool {
	switch s.Stage {
	case StageFailed, StageCancelled, StageSkipped, StageDiscarded, StageReview: // the store keeps a review still open
		return true
	}
	return importFailed(s) && !partlyIn(s)
}

// partlyIn reports whether some of a disc's files were imported though others
// were not. Extras count only on a disc of nothing else: they are placed after
// the import, and until then say nothing.
func partlyIn(s Job) bool {
	outs := mainOutputs(s.Outputs)
	if len(outs) == 0 {
		outs = s.Outputs
	}
	return slices.ContainsFunc(outs, func(o Output) bool { return !strings.HasPrefix(o.Import, "not ") })
}

// ClearRecords removes jobs from the history. It returns how many went, and
// how many stay: those being worked on, those something still needs and those
// that went in. Only the records go, with what was kept to show and contribute
// the disc: ripped files stay where they are. A cleared disc can be put in
// again: a failed copy is then finished from the titles kept for it.
func (m *Manager) ClearRecords(ids []string) (cleared, kept int, err error) {
	claimed := m.claimRecords(ids)
	defer m.releaseRecords(claimed)
	var gone []Job
	if _, err := m.deps.Store.RemoveHistory(func(id string, raw json.RawMessage) bool {
		var j Job
		if !claimed[id] || json.Unmarshal(raw, &j) != nil || !clearable(j) {
			return false
		}
		gone = append(gone, j)
		return true
	}); err != nil {
		return 0, 0, err
	}
	left, err := m.deps.Store.History(0)
	if err != nil {
		return len(gone), 0, err
	}
	ripped := map[string]bool{} // discs that another record still lists
	for _, raw := range left {
		var j Job
		if json.Unmarshal(raw, &j) != nil {
			continue
		}
		if slices.Contains(ids, j.ID) {
			kept++
		}
		if j.Stage == StageDone && !j.Contribute {
			ripped[j.Fingerprint] = true
		}
	}
	var again []string
	shows := map[string]string{}
	for _, j := range gone {
		if job := m.recentJob(j.ID); job != nil {
			m.forget(job)
		}
		m.CancelDiscFolder(j.ID)
		m.removeJobFiles(j.ID)
		// A disc counts as ripped once its files are in staging. Its page had
		// the button to rip it again, and a kept rip is only picked up when
		// the disc is not turned away.
		_, noRip := m.keptRip(j, (*resume).recorded)
		if noRip == nil || (j.Stage == StageDone || j.Stage == StageDiscarded || j.Stage == StageReview) && !ripped[j.Fingerprint] {
			again = append(again, j.Fingerprint)
		}
		if j.Identity != nil && j.Identity.Kind == metadata.KindTV {
			shows[seriesKey(j.Identity)] = j.Identity.Title
		}
	}
	if len(again) > 0 {
		if err := m.deps.Store.ForgetDisc(again...); err != nil {
			m.log.Warn("allow cleared discs to be ripped again", "err", err)
		}
	}
	if len(shows) > 0 {
		if err := m.deps.Store.NameSeries(shows); err != nil {
			m.log.Warn("keep the names of cleared shows", "err", err)
		}
	}
	if len(gone) > 0 {
		m.log.Info("history records cleared", "count", len(gone))
	}
	return len(gone), kept, nil
}

var errCleared = errors.New("disc not found")

// work marks a job as being worked on from its record until done is called.
// The record is not cleared meanwhile: the work would write it anew.
func (m *Manager) work(id string) (done func(), err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.clearing[id] {
		return nil, errCleared
	}
	if m.working == nil {
		m.working = map[string]int{}
	}
	m.working[id]++
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.working[id]--; m.working[id] <= 0 {
			delete(m.working, id)
		}
	}, nil
}

// claimRecords marks the jobs nothing is being done for as being cleared, so
// that no work on them begins, and returns them.
func (m *Manager) claimRecords(ids []string) map[string]bool {
	busy := map[string]bool{}
	m.mu.Lock()
	runners := append([]*runner(nil), m.runners...)
	m.mu.Unlock()
	for _, r := range runners {
		r.mu.Lock()
		job, running := r.job, r.busy
		r.mu.Unlock()
		if job != nil && (running || !job.Snapshot().Stage.Terminal()) {
			busy[job.currentID()] = true
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.finishing { // to the very end: the new record comes last
		busy[j.currentID()] = true
	}
	for _, j := range m.recent {
		if s := j.Snapshot(); !s.Stage.Terminal() {
			busy[s.ID] = true
		}
	}
	claimed := map[string]bool{}
	for _, id := range ids {
		if !busy[id] && !m.claimed[id] && !m.folderReading[id] && m.working[id] == 0 && !m.clearing[id] {
			claimed[id] = true
		}
	}
	if m.clearing == nil {
		m.clearing = map[string]bool{}
	}
	for id := range claimed {
		m.clearing[id] = true
	}
	return claimed
}

func (m *Manager) releaseRecords(claimed map[string]bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id := range claimed {
		delete(m.clearing, id)
	}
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
