package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/sourcequality/media-ripper/internal/arr"
	"github.com/sourcequality/media-ripper/internal/metadata"
)

// An import can fail here and still succeed in Radarr or Sonarr: they go on
// copying when nobody waits for them any more. The failed imports are
// therefore compared with what the apps hold, and the ones that made it are
// marked imported. A title in the library proves nothing (it may be another
// release), so it is the file that counts: the same size to the byte, in the
// app's list and on its disk.
//
// Nothing is copied or deleted for it. The staged copies of those files stay
// until a person has them deleted.

// ImportCheck is what comparing the failed imports with the apps found, in
// discs.
type ImportCheck struct {
	Imported int `json:"imported"` // there after all, and marked so
	Missing  int `json:"missing"`  // not there, or not all of it
	Unknown  int `json:"unknown"`  // not checked: Error says why
	// Error is why the first of the unknown ones was not checked.
	Error string `json:"error,omitempty"`
}

// stillImporting reports whether an import was given up while the app was at
// work on it, so that it may be done any moment.
func stillImporting(s Job) bool {
	for _, o := range s.Outputs {
		if strings.HasPrefix(o.Import, "not imported") && strings.Contains(o.Import, arr.ErrStillRunning.Error()) {
			return true
		}
	}
	return false
}

// appFiles reads what the apps hold, each title once.
type appFiles struct {
	titles  map[string]*heldTitle
	folders map[string]map[arr.File]bool
	// down is why an app is not asked again.
	down map[arr.Kind]error
}

type heldTitle struct {
	item  arr.Item
	files []arr.File
}

func newAppFiles() *appFiles {
	return &appFiles{titles: map[string]*heldTitle{}, folders: map[string]map[arr.File]bool{}, down: map[arr.Kind]error{}}
}

// title returns a movie or series with the files the app lists for it. One
// that is not in the library has none.
func (l *appFiles) title(ctx context.Context, client *arr.Client, id *metadata.Identity) (*heldTitle, error) {
	key := fmt.Sprintf("%s|%d|%d|%s|%d", client.Kind, id.TMDBID, id.TVDBID, id.Title, id.Year)
	if t, ok := l.titles[key]; ok {
		return t, nil
	}
	if err := l.down[client.Kind]; err != nil {
		return nil, err
	}
	t := &heldTitle{}
	item, ok, err := inLibrary(ctx, client, id)
	if err == nil && ok {
		t.item = item
		t.files, err = client.Files(ctx, item.ID)
	}
	if err != nil {
		l.gone(client.Kind, err)
		return nil, err
	}
	l.titles[key] = t
	return t, nil
}

// gone stops asking an app that does not answer: with a hundred discs to
// check, each would wait for it.
func (l *appFiles) gone(kind arr.Kind, err error) {
	if transientImport(err.Error()) || strings.Contains(err.Error(), "invalid api key") {
		l.down[kind] = err
	}
}

// find returns the title's file of this size, if it is really on the app's
// disk: its list can be older than a deleted file.
func (l *appFiles) find(ctx context.Context, client *arr.Client, t *heldTitle, size int64) (arr.File, bool, error) {
	for _, f := range t.files {
		if f.Size != size || size == 0 {
			continue
		}
		dir := f.Path[:max(strings.LastIndexAny(f.Path, `/\`), 0)]
		key := string(client.Kind) + "|" + dir
		if l.folders[key] == nil {
			if err := l.down[client.Kind]; err != nil {
				return arr.File{}, false, err
			}
			list, err := client.ListFolder(ctx, dir)
			if err != nil {
				l.gone(client.Kind, err)
				return arr.File{}, false, err
			}
			l.folders[key] = map[arr.File]bool{}
			for _, x := range list.Files {
				l.folders[key][x] = true
			}
		}
		if l.folders[key][arr.File{Path: f.Path, Size: f.Size}] {
			return f, true, nil
		}
	}
	return arr.File{}, false, nil
}

// inLibrary finds a title in the app's library. Unlike ensureInLibrary it
// never adds one.
func inLibrary(ctx context.Context, client *arr.Client, id *metadata.Identity) (arr.Item, bool, error) {
	if client.Kind == arr.Radarr && id.TMDBID > 0 || client.Kind == arr.Sonarr && id.TVDBID > 0 {
		return client.InLibrary(ctx, arr.Item{TMDBID: id.TMDBID, TVDBID: id.TVDBID})
	}
	if client.Kind == arr.Sonarr && id.TMDBID > 0 {
		if it, ok, err := client.SeriesByTMDB(ctx, id.TMDBID); ok || err != nil {
			return it, ok, err
		}
	}
	pick, err := findTitle(ctx, client, id)
	if errors.Is(err, errNotFound) {
		return arr.Item{}, false, nil
	}
	if err != nil {
		return arr.Item{}, false, err
	}
	return client.InLibrary(ctx, *pick)
}

// records are the finished discs as last recorded, newest first.
func (m *Manager) records() ([]Job, error) {
	hist, err := m.deps.Store.History(0)
	if err != nil {
		return nil, err
	}
	out := make([]Job, 0, len(hist))
	for _, raw := range hist {
		var j Job
		if json.Unmarshal(raw, &j) == nil && j.ID != "" {
			out = append(out, j)
		}
	}
	return out, nil
}

// CheckImports compares every failed import with Radarr and Sonarr and marks
// the ones that made it.
func (m *Manager) CheckImports(ctx context.Context) (ImportCheck, error) {
	defer m.findStaged()
	return m.checkImports(ctx, importFailed)
}

func (m *Manager) checkImports(ctx context.Context, which func(Job) bool) (ImportCheck, error) {
	m.checkMu.Lock()
	defer m.checkMu.Unlock()
	var res ImportCheck
	recs, err := m.records()
	if err != nil {
		return res, err
	}
	rt, lib := m.rt.Load(), newAppFiles()
	unknown := func(err error) {
		res.Unknown++
		if res.Error == "" {
			res.Error = err.Error()
		}
	}
	type hit struct {
		client *arr.Client
		item   arr.Item
		found  map[string]int64 // the outputs the app has: path and size
	}
	hits := map[string]hit{}
	for _, s := range recs {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		if !importFailed(s) || !which(s) {
			continue
		}
		client := rt.arrFor(s.Identity)
		if client == nil {
			unknown(errors.New("Radarr or Sonarr is not configured"))
			continue
		}
		h := hit{client: client, found: map[string]int64{}}
		t, err := lib.title(ctx, client, s.Identity)
		if err != nil {
			unknown(err)
			continue
		}
		h.item = t.item
		left := 0
		for _, o := range mainOutputs(s.Outputs) {
			if o.Import == "imported" {
				continue
			}
			var ok bool
			if _, ok, err = lib.find(ctx, client, t, o.Size); err != nil {
				break
			}
			if ok {
				h.found[o.Path] = o.Size
			} else {
				left++
			}
		}
		if err != nil {
			unknown(err)
			continue
		}
		if len(h.found) == 0 {
			res.Missing++
			continue
		}
		release, err := m.claim(s.ID)
		if err != nil {
			continue // it is being imported right now, which will tell
		}
		defer release()
		if left > 0 {
			res.Missing++
		} else {
			res.Imported++
		}
		hits[s.ID] = h
	}
	if len(hits) == 0 {
		return res, nil
	}
	changed, err := m.deps.Store.UpdateHistory(func(id string, raw json.RawMessage) any {
		h, ok := hits[id]
		if !ok {
			return nil
		}
		return markFound(raw, h.client.Kind, h.found)
	})
	if err != nil {
		return ImportCheck{}, err
	}
	was := map[string]Job{}
	for _, s := range recs {
		was[s.ID] = s
	}
	done := map[string]bool{}
	for _, id := range changed {
		done[id] = true
	}
	if recs, err = m.records(); err != nil {
		return res, err
	}
	for _, s := range recs {
		if done[s.ID] {
			m.afterFound(ctx, hits[s.ID].client, hits[s.ID].item, was[s.ID], s)
		}
	}
	return res, nil
}

// markFound marks the outputs an app turned out to have, in a history record
// or nil when there is nothing to mark. Everything else in it stays.
func markFound(raw json.RawMessage, kind arr.Kind, found map[string]int64) any {
	var rec map[string]json.RawMessage
	var s Job
	if json.Unmarshal(raw, &rec) != nil || json.Unmarshal(raw, &s) != nil || !importFailed(s) {
		return nil
	}
	marked := false
	for i, o := range s.Outputs {
		if size, ok := found[o.Path]; ok && o.Extra == "" && o.Size == size && o.Import != "imported" {
			s.Outputs[i].Import, marked = "imported", true
		}
	}
	if !marked {
		return nil
	}
	set := func(key string, v any) bool {
		data, err := json.Marshal(v)
		rec[key] = data
		return err == nil
	}
	if !set("outputs", s.Outputs) {
		return nil
	}
	delete(rec, "warnings")
	if keep := importWarnings(s, kind); len(keep) > 0 && !set("warnings", keep) {
		return nil
	}
	return rec
}

// importWarnings are a job's warnings without those on an import that is
// complete by now.
func importWarnings(s Job, kind arr.Kind) []string {
	for _, o := range mainOutputs(s.Outputs) {
		if o.Import != "imported" {
			return s.Warnings
		}
	}
	return withoutApp(s.Warnings, kind)
}

// withoutApp drops the warnings about one app, which start with its name.
func withoutApp(warnings []string, kind arr.Kind) []string {
	var keep []string
	for _, w := range warnings {
		if !strings.HasPrefix(w, string(kind)+" ") && !strings.HasPrefix(w, string(kind)+":") {
			keep = append(keep, w)
		}
	}
	return keep
}

// afterFound carries on where the import that turned out to be complete was
// given up: the copy in memory follows, and the disc's extras go next to the
// movie. The caller has claimed the disc; was is its record before, s now.
func (m *Manager) afterFound(ctx context.Context, client *arr.Client, item arr.Item, was, s Job) {
	extras := false
	for _, o := range s.Outputs {
		if o.Extra != "" && strings.HasPrefix(o.Path, m.stagingRoot()+string(filepath.Separator)) {
			_, err := os.Stat(o.Path)
			extras = extras || err == nil
		}
	}
	if extras && len(importedOutputs(s)) == len(mainOutputs(s.Outputs)) {
		job := m.jobOf(s)
		job.set(func(j *Job) { j.Warnings = withoutApp(j.Warnings, client.Kind) })
		m.placeExtras(job, client, item)
		s = job.Snapshot()
		if _, err := m.deps.Store.UpdateHistory(func(id string, raw json.RawMessage) any {
			if id != s.ID {
				return nil
			}
			return historyRecord(s)
		}); err != nil {
			m.log.Warn("write history", "err", err)
		}
	}
	m.refreshRecent(s)
	m.log.Info("import had finished after all", "job", s.ID, "title", displayTitleSnap(s), "app", client.Kind)
	if stillImporting(was) && !importFailed(s) {
		// People were told that it was still importing.
		ev := m.doneEvent(m.jobOf(s))
		m.rt.Load().notifier.Send(context.WithoutCancel(ctx), ev)
	}
}

func (m *Manager) stagingRoot() string {
	cfg := m.Config()
	return filepath.Join(cfg.Output.Path, cfg.Arr.StagingSubdir)
}

var (
	importCheckFirst = time.Minute // the apps may be starting too
	importCheckEvery = 15 * time.Minute
)

// watchImportChecks checks all failed imports once, after the start, and
// after that the ones an app was still working on. A person can have them all
// checked at any time.
func (m *Manager) watchImportChecks(ctx context.Context) {
	which := importFailed
	t := time.NewTimer(importCheckFirst)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		res, err := m.checkImports(ctx, which)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			m.log.Warn("check failed imports", "err", err)
		case res != ImportCheck{}:
			m.log.Info("failed imports checked", "imported", res.Imported, "missing", res.Missing, "unknown", res.Unknown, "why", res.Error)
		}
		if err == nil && res.Unknown == 0 { // else an app was away: all of them again
			which = stillImporting
		}
		m.findStaged()
		t.Reset(importCheckEvery)
	}
}

// StagedCopies are the files left in the staging folder although Radarr or
// Sonarr has them. A move import deletes the staged copy when it is done, so
// they are left over from imports that were given up too early.
type StagedCopies struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

type stagedCopy struct {
	job    Job
	client *arr.Client
	out    Output
	bytes  int64 // what deleting it frees: 0 when the library shares the file
}

// stagedCopies lists them, going by the history. A path that anything still
// needs is not a leftover.
func (m *Manager) stagedCopies() ([]stagedCopy, error) {
	recs, err := m.records()
	if err != nil {
		return nil, err
	}
	rt, root := m.rt.Load(), m.stagingRoot()
	needed := map[string]bool{}
	m.mu.Lock()
	live := append(append([]*Job(nil), m.finishing...), m.recent...)
	m.mu.Unlock()
	open := m.reviewRecords()
	for _, j := range live {
		if s := j.Snapshot(); !s.Stage.Terminal() {
			open = append(open, s)
		}
	}
	for _, s := range open {
		for _, o := range s.Outputs {
			needed[o.Path] = true
		}
	}
	for _, f := range m.deps.Store.FilmSets() {
		for _, p := range f.Parts {
			needed[p.Path] = true
		}
	}
	for _, s := range recs {
		for _, o := range s.Outputs {
			if o.Import != "imported" {
				needed[o.Path] = true
			}
		}
	}
	var out []stagedCopy
	for _, s := range recs {
		client := rt.arrFor(s.Identity)
		if s.Stage != StageDone || client == nil || !strings.EqualFold(client.Cfg.ImportMode, "move") {
			continue
		}
		for _, o := range importedOutputs(s) {
			if needed[o.Path] || !strings.HasPrefix(o.Path, root+string(filepath.Separator)) {
				continue
			}
			// A file changed since is a later rip under the same name.
			info, err := os.Lstat(o.Path)
			if err != nil || !info.Mode().IsRegular() || info.Size() != o.Size || info.ModTime().After(s.FinishedAt) {
				continue
			}
			needed[o.Path] = true // once
			c := stagedCopy{job: s, client: client, out: o, bytes: o.Size}
			if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
				c.bytes = 0
			}
			out = append(out, c)
		}
	}
	return out, nil
}

// reviewRecords are the discs held for review, also those being imported.
func (m *Manager) reviewRecords() []Job {
	var out []Job
	for _, raw := range m.deps.Store.Reviews() {
		var j Job
		if json.Unmarshal(raw, &j) == nil {
			out = append(out, j)
		}
	}
	return out
}

// findStaged counts the staged copies, for the status page.
func (m *Manager) findStaged() {
	list, err := m.stagedCopies()
	if err != nil {
		m.log.Warn("look for staged copies", "err", err)
		return
	}
	var n StagedCopies
	for _, c := range list {
		n.Files++
		n.Bytes += c.bytes
	}
	m.mu.Lock()
	m.staged = n
	m.mu.Unlock()
}

// DeleteResult says what DeleteStaged did.
type DeleteResult struct {
	StagedCopies
	Kept  int    `json:"kept"`            // files left alone
	Error string `json:"error,omitempty"` // why the first of them was
}

// DeleteStaged deletes the staged copies, on a person's word. Each file is
// looked up in Radarr or Sonarr again first and stays when it is not there.
func (m *Manager) DeleteStaged(ctx context.Context) (DeleteResult, error) {
	m.checkMu.Lock()
	defer m.checkMu.Unlock()
	defer m.findStaged()
	var res DeleteResult
	list, err := m.stagedCopies()
	if err != nil {
		return res, err
	}
	lib := newAppFiles()
	for _, c := range list {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		if err := m.deleteStaged(ctx, lib, c); err != nil {
			m.log.Warn("staged copy kept", "file", c.out.Path, "err", err)
			res.Kept++
			if res.Error == "" {
				res.Error = err.Error()
			}
			continue
		}
		res.Files++
		res.Bytes += c.bytes
	}
	m.log.Info("staged copies deleted", "files", res.Files, "bytes", res.Bytes, "kept", res.Kept)
	return res, nil
}

func (m *Manager) deleteStaged(ctx context.Context, lib *appFiles, c stagedCopy) error {
	release, err := m.claim(c.job.ID)
	if err != nil {
		return err
	}
	defer release()
	defer m.holdFiles(c.job.ID)()
	t, err := lib.title(ctx, c.client, c.job.Identity)
	if err != nil {
		return err
	}
	f, ok, err := lib.find(ctx, c.client, t, c.out.Size)
	if err != nil {
		return err
	}
	app := "Radarr"
	if c.client.Kind == arr.Sonarr {
		app = "Sonarr"
	}
	if !ok {
		return fmt.Errorf("%s is not in %s", filepath.Base(c.out.Path), app)
	}
	// A library inside the staging folder has no other copy.
	remote := strings.TrimRight(c.client.RemotePath(filepath.ToSlash(m.stagingRoot())), `/\`)
	if samePath(c.client, f.Path, c.out.Path) || strings.HasPrefix(f.Path, remote+"/") || strings.HasPrefix(f.Path, remote+`\`) {
		return fmt.Errorf("%s uses the staged file of %s", app, filepath.Base(c.out.Path))
	}
	if err := os.Remove(c.out.Path); err != nil {
		return err
	}
	removeEmptyUpTo(filepath.Dir(c.out.Path), m.stagingRoot())
	return nil
}
