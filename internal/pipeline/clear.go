package pipeline

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sourcequality/media-ripper/internal/arr"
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
// the import, and until then say nothing. Nor does the version of an episode
// that was set aside for another.
func partlyIn(s Job) bool {
	outs := mainOutputs(s.Outputs)
	if len(outs) == 0 {
		outs = s.Outputs
	}
	return slices.ContainsFunc(outs, func(o Output) bool { return !strings.HasPrefix(o.Import, "not ") && o.Import != otherKept })
}

// ClearResult says what ClearRecords did.
type ClearResult struct {
	Cleared int    `json:"cleared"`
	Kept    int    `json:"kept"` // records that stay
	Files   int    `json:"files"`
	Bytes   int64  `json:"bytes"`
	Error   string `json:"error,omitempty"` // why the first record with files stays
}

// ClearRecords removes jobs from the history, with their files in the staging
// folder and what was kept to show and contribute the disc. Those being worked
// on, those something still needs and those that went in stay. shown are the
// files that the person agreed to delete: a record with any other stays, and
// so does one whose files could not be deleted. A cleared disc can be put in
// again: a failed copy is then finished from the titles kept for it.
func (m *Manager) ClearRecords(ctx context.Context, ids []string, shown []StagedFile) (ClearResult, error) {
	var res ClearResult
	claimed := m.claimRecords(ids)
	defer m.releaseRecords(claimed)
	going, staged, err := m.stagedOf(claimed)
	if err != nil {
		return res, err
	}
	agreed := map[string]int64{}
	for _, f := range shown {
		agreed[f.Path] = f.Size
	}
	lib, ready := newAppFiles(), map[string]bool{}
	for _, j := range going {
		if ctx.Err() != nil {
			break
		}
		files := staged[j.ID]
		n, bytes, err := m.deleteCleared(ctx, lib, j, files, agreed)
		res.Files += n
		res.Bytes += bytes
		if err != nil {
			m.log.Warn("history record kept", "job", j.ID, "title", displayTitleSnap(j), "err", err)
			res.Error = cmp.Or(res.Error, err.Error())
			continue
		}
		ready[j.ID] = true
	}
	var gone []Job
	if _, err := m.deps.Store.RemoveHistory(func(id string, raw json.RawMessage) bool {
		var j Job
		if !ready[id] || json.Unmarshal(raw, &j) != nil || !clearable(j) {
			return false
		}
		gone = append(gone, j)
		return true
	}); err != nil {
		return res, err
	}
	res.Cleared = len(gone)
	left, err := m.deps.Store.History(0)
	if err != nil {
		return res, err
	}
	ripped := map[string]bool{} // discs that another record still lists
	for _, raw := range left {
		var j Job
		if json.Unmarshal(raw, &j) != nil {
			continue
		}
		if slices.Contains(ids, j.ID) {
			res.Kept++
		}
		if j.Stage == StageDone && !j.Contribute {
			ripped[j.Fingerprint] = true
		}
	}
	var again []string
	shows := map[string]string{}
	for _, j := range gone {
		m.log.Info("history record cleared", "job", j.ID, "title", displayTitleSnap(j))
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
	return res, nil
}

// StagedFile is a file in the staging folder that goes with a record.
type StagedFile struct {
	Job  string `json:"id"`
	Path string `json:"path"`
	Size int64  `json:"size"`
	// Library is what the library has in its place, as last seen: "none",
	// "incomplete" or "other".
	Library string `json:"library"`
	Extra   bool   `json:"extra,omitempty"`
	out     Output
}

// StagedFiles are the files that clearing these records would delete.
func (m *Manager) StagedFiles(ids []string) ([]StagedFile, error) {
	ask := map[string]bool{}
	for _, id := range ids {
		ask[id] = true
	}
	going, staged, err := m.stagedOf(ask)
	out := []StagedFile{}
	for _, j := range going {
		out = append(out, staged[j.ID]...)
	}
	return out, err
}

var (
	errStagingAway = errors.New("staging folder is not responding")
	errNoStaging   = errors.New("staging folder not found")
)

// stagedOf returns those of the records that can be cleared, newest first, and
// the files each has in the staging folder. A file that another record, a
// review or an unfinished film still needs is left out, and so is one that is
// not the size it was: it is another rip.
func (m *Manager) stagedOf(ids map[string]bool) ([]Job, map[string][]StagedFile, error) {
	recs, err := m.records()
	if err != nil {
		return nil, nil, err
	}
	var going []Job
	unfinished, clears := m.deps.Store.Unfinished(), map[string]bool{}
	for _, s := range recs {
		if ids[s.ID] && !unfinished[s.ID] && clearable(s) {
			going, clears[s.ID] = append(going, s), true
		}
	}
	needed := m.unfinishedPaths()
	settled := map[string]time.Time{} // imported from this path, last
	for _, s := range recs {
		if clears[s.ID] {
			continue
		}
		for _, o := range s.Outputs {
			if !o.settled() {
				needed[o.Path] = true
			} else if s.FinishedAt.After(settled[o.Path]) {
				settled[o.Path] = s.FinishedAt
			}
		}
	}
	root, staged := filepath.Clean(m.stagingRoot())+string(filepath.Separator), map[string][]StagedFile{}
	if !m.lookWithin(libraryCheckWait, func() {
		found, gone := map[string][]StagedFile{}, false
		for _, s := range going {
			for _, o := range s.Outputs {
				path := filepath.Clean(o.Path)
				if needed[o.Path] || !strings.HasPrefix(path, root) || settled[o.Path].After(s.FinishedAt) {
					continue
				}
				info, lerr := os.Lstat(path)
				if errors.Is(lerr, os.ErrNotExist) {
					gone = true
				} else if lerr != nil {
					err = lerr
				}
				if lerr != nil || !info.Mode().IsRegular() || info.Size() != o.Size {
					continue
				}
				needed[o.Path] = true // once
				f := StagedFile{Job: s.ID, Path: o.Path, Size: o.Size, Library: "none", Extra: o.Extra != "", out: o}
				if o.libraryCutOff() {
					f.Library = "incomplete"
				} else if len(o.Library) > 0 {
					f.Library = "other"
				}
				found[s.ID] = append(found[s.ID], f)
			}
		}
		staged = found
		// Files are not gone because a share is not mounted.
		if _, rerr := os.Stat(root); gone && rerr != nil {
			if list, _ := os.ReadDir(m.Config().Output.Path); len(list) == 0 {
				err = errNoStaging
			}
		}
	}) {
		return nil, nil, errStagingAway
	}
	return going, staged, err
}

// deleteCleared deletes a record's staged files, unless Radarr or Sonarr is
// reading them or has one of them as its library file.
func (m *Manager) deleteCleared(ctx context.Context, lib *appFiles, s Job, files []StagedFile, agreed map[string]int64) (n int, bytes int64, err error) {
	for _, f := range files {
		if size, ok := agreed[f.Path]; !ok || size != f.Size {
			return 0, 0, errors.New("staged files have changed, try again")
		}
	}
	if len(files) == 0 {
		return 0, 0, nil
	}
	if client := m.rt.Load().arrFor(s.Identity); client != nil {
		app := appName(client.Kind)
		if working, err := lib.importing(ctx, client, s); err != nil {
			return 0, 0, fmt.Errorf("could not check %s: %w", app, err)
		} else if working {
			return 0, 0, fmt.Errorf("%s is importing %s", app, displayTitleSnap(s))
		}
		t, err := lib.title(ctx, client, s)
		if err != nil {
			return 0, 0, fmt.Errorf("could not check %s: %w", app, err)
		}
		for _, f := range files {
			if slices.ContainsFunc(t.files, func(x arr.File) bool { return samePath(client, x.Path, f.Path) }) {
				return 0, 0, fmt.Errorf("%s uses the staged file of %s", app, displayTitleSnap(s))
			}
		}
	}
	defer m.holdFiles(s.ID)()
	for _, f := range files {
		if err := removeStaged(f.out); err != nil {
			return n, bytes, fmt.Errorf("%s: %w", filepath.Base(f.Path), err)
		}
		n++
		bytes += f.Size
		removeEmptyUpTo(filepath.Dir(f.Path), m.stagingRoot())
		m.log.Info("staged file deleted", "job", s.ID, "file", f.Path, "bytes", f.Size)
	}
	return n, bytes, nil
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
