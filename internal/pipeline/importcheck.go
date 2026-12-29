package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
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
	Imported   int `json:"imported"`   // there after all, and marked so
	InLibrary  int `json:"in_library"` // the app has another file in their place
	Incomplete int `json:"incomplete"` // the app has only a part of a file
	Missing    int `json:"missing"`    // not there
	Unread     int `json:"unread"`     // the app has a file that can't be read here
	Unknown    int `json:"unknown"`    // an app or the library did not answer
	// Error is why the first of the last two was not checked.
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

// unexplained reports whether an app took a file and then did not have it, as
// when the rest of an interrupted import is in its way.
func unexplained(s Job) bool {
	return slices.ContainsFunc(s.Outputs, func(o Output) bool {
		return strings.HasPrefix(o.Import, "not imported") && strings.Contains(o.Import, " files, rejected: ")
	})
}

// appFiles reads what the apps hold, each title once.
type appFiles struct {
	titles  map[string]*heldTitle
	folders map[string]map[arr.File]bool
	// working are the files each app is importing.
	working map[arr.Kind]map[string]bool
	// down is why an app is not asked again.
	down map[arr.Kind]error
}

func newAppFiles() *appFiles {
	return &appFiles{titles: map[string]*heldTitle{}, folders: map[string]map[arr.File]bool{}, working: map[arr.Kind]map[string]bool{}, down: map[arr.Kind]error{}}
}

// title returns a job's movie or series with the files the app lists for it.
// One that is not in the library has none.
func (l *appFiles) title(ctx context.Context, client *arr.Client, s Job) (*heldTitle, error) {
	id := s.Identity
	key := fmt.Sprintf("%s|%d|%d|%s|%d", client.Kind, id.TMDBID, id.TVDBID, id.Title, id.Year)
	if err := l.down[client.Kind]; err != nil {
		return nil, err
	}
	t := l.titles[key]
	var err error
	if t == nil {
		var ok bool
		t = &heldTitle{}
		if t.item, ok, err = inLibrary(ctx, client, id); err == nil && ok {
			t.files, err = client.Files(ctx, t.item.ID)
		}
	}
	if err == nil {
		err = t.readEpisodes(ctx, client, s)
	}
	if err != nil {
		l.gone(client.Kind, err)
		return nil, err
	}
	l.titles[key] = t
	return t, nil
}

// importing reports whether the app is importing any of a job's files.
func (l *appFiles) importing(ctx context.Context, client *arr.Client, s Job) (bool, error) {
	if err := l.down[client.Kind]; err != nil {
		return false, err
	}
	if l.working[client.Kind] == nil {
		files, err := client.Importing(ctx)
		if err != nil {
			l.gone(client.Kind, err)
			return false, err
		}
		l.working[client.Kind] = files
	}
	return slices.ContainsFunc(mainOutputs(s.Outputs), func(o Output) bool {
		return l.working[client.Kind][client.RemotePath(filepath.ToSlash(o.Path))]
	}), nil
}

// gone stops asking an app that does not answer: with a hundred discs to
// check, each would wait for it.
func (l *appFiles) gone(kind arr.Kind, err error) {
	if transientImport(err.Error()) || strings.Contains(err.Error(), "invalid api key") {
		l.down[kind] = err
	}
}

// find returns the title's file that is this output of the job, if it is
// really on the app's disk: its list can be older than a deleted file.
func (l *appFiles) find(ctx context.Context, client *arr.Client, t *heldTitle, s Job, o Output) (arr.File, bool, error) {
	for _, f := range t.of(s, o) {
		if ok, err := l.onDisk(ctx, client, f); ok || err != nil {
			return f, ok, err
		}
	}
	return arr.File{}, false, nil
}

// onDisk reports whether a file that the app lists is in its folder.
func (l *appFiles) onDisk(ctx context.Context, client *arr.Client, f arr.File) (bool, error) {
	dir := f.Path[:max(strings.LastIndexAny(f.Path, `/\`), 0)]
	key := string(client.Kind) + "|" + dir
	if l.folders[key] == nil {
		if err := l.down[client.Kind]; err != nil {
			return false, err
		}
		list, err := client.ListFolder(ctx, dir)
		if err != nil {
			l.gone(client.Kind, err)
			return false, err
		}
		l.folders[key] = map[arr.File]bool{}
		for _, x := range list.Files {
			l.folders[key][x] = true
		}
	}
	for x := range l.folders[key] { // Windows does not mind the case, and spells it its own way
		if x.Size == f.Size && strings.EqualFold(x.Path, f.Path) {
			return true, nil
		}
	}
	return false, nil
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
// the ones that made it, and the files that the library has only a part of.
func (m *Manager) CheckImports(ctx context.Context) (ImportCheck, error) {
	defer m.findStaged()
	defer m.findFilms(ctx)
	return m.checkImports(ctx, true)
}

// unread reports whether a library file in the place of one of a disc's could
// not be checked for being complete.
func unread(s Job) bool {
	return slices.ContainsFunc(s.Outputs, func(o Output) bool {
		return o.held() && o.unsure()
	})
}

// checkImports looks at the imports that an app was still working on or gave
// no reason for and at library files that could not be read before, or at all
// failed imports.
func (m *Manager) checkImports(ctx context.Context, all bool) (ImportCheck, error) {
	m.checkMu.Lock()
	defer m.checkMu.Unlock()
	var res ImportCheck
	recs, err := m.records()
	if err != nil {
		return res, err
	}
	rt, lib := m.rt.Load(), newAppFiles()
	unknown := func(err error) {
		if isNotChecked(err) {
			res.Unread++
		} else {
			res.Unknown++
		}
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
	lost := map[string]arr.Kind{} // the app is no longer at work on them
	cut := &cutOffFiles{looks: libraryLooks{m: m}, rips: map[string]map[string]cutOffRip{}}
	defer func() {
		m.importsCutOff(ctx, cut.rips)
		m.importsLost(ctx, lost)
	}()
	for _, s := range recs {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		if !importFailed(s) || !all && !stillImporting(s) && !unexplained(s) && !unread(s) || m.beingWorkedOn(s.ID) {
			continue // one that is being imported now will tell by itself
		}
		if !slices.ContainsFunc(mainOutputs(s.Outputs), func(o Output) bool { return !o.settled() }) {
			continue // only its extras are not in place
		}
		client := rt.arrFor(s.Identity)
		if client == nil {
			unknown(errors.New("Radarr or Sonarr is not configured"))
			continue
		}
		h := hit{client: client, found: map[string]int64{}}
		t, err := lib.title(ctx, client, s)
		if err != nil {
			unknown(err)
			continue
		}
		h.item = t.item
		left, other, part := 0, 0, 0 // not there; of these, another file or a part of it is
		var unsure error
		for _, o := range mainOutputs(s.Outputs) {
			if o.settled() {
				continue
			}
			var ok bool
			if _, ok, err = lib.find(ctx, client, t, s, o); err != nil {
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
		if left > 0 {
			if busy, err := lib.importing(ctx, client, s); err == nil && !busy {
				if len(h.found) == 0 && stillImporting(s) {
					lost[s.ID] = client.Kind
				}
				for _, o := range mainOutputs(s.Outputs) {
					if _, ok := h.found[o.Path]; ok || o.settled() {
						continue
					}
					have, err := cut.look(ctx, client, t, s, o)
					if err != nil && (unsure == nil || isNotChecked(unsure)) {
						unsure = err
					}
					switch have {
					case haveOther:
						other++
					case havePart:
						part++
					}
				}
			}
		}
		switch {
		case part > 0 && (unsure == nil || isNotChecked(unsure)):
			res.Incomplete++
		case unsure != nil:
			unknown(unsure)
		case left > 0 && other == left:
			res.InLibrary++
		case left > 0:
			res.Missing++
		}
		if len(h.found) == 0 {
			continue
		}
		release, err := m.claim(s.ID)
		if err != nil {
			continue // work on it has just begun
		}
		defer release()
		if left == 0 {
			res.Imported++
		}
		hits[s.ID] = h
	}
	if all {
		staged, err := m.stagedCopies()
		if err != nil {
			return res, err
		}
		counted := map[string]bool{}
		for _, c := range staged {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			part, err := m.stagedForPart(ctx, lib, cut, c)
			if err == nil && !part || counted[c.job.ID] {
				continue
			}
			counted[c.job.ID] = true
			if err != nil {
				unknown(err)
			} else {
				res.Incomplete++
			}
		}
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

// stagedForPart reports whether the app has only a part of a file that is on
// record as imported.
func (m *Manager) stagedForPart(ctx context.Context, lib *appFiles, cut *cutOffFiles, c stagedCopy) (bool, error) {
	if busy, err := lib.importing(ctx, c.client, c.job); err != nil || busy {
		return false, err
	}
	t, err := lib.title(ctx, c.client, c.job)
	if err != nil {
		return false, err
	}
	if _, ok, err := lib.find(ctx, c.client, t, c.job, c.out); err != nil || ok {
		return false, err
	}
	have, err := cut.look(ctx, c.client, t, c.job, c.out)
	return have == havePart, err
}

// cutOffFiles are discs' files that the library has only the first part of, or
// that wait for a choice between other files than are on record, by disc and
// path.
type cutOffFiles struct {
	looks libraryLooks
	rips  map[string]map[string]cutOffRip
}

type cutOffRip struct {
	was  string // its Import before
	held Output // held for a person to choose
}

// What the library has in a file's place.
type have int

const (
	haveNone have = iota
	haveOther
	havePart // a cut-off one
)

// look reports what the app has in a file's place, and adds the file if that
// is a cut-off one. One that waits for a choice is brought up to date with
// what the library has now.
func (c *cutOffFiles) look(ctx context.Context, client *arr.Client, t *heldTitle, s Job, o Output) (have, error) {
	if len(t.files) == 0 {
		return haveNone, nil
	}
	if err := t.loadEpisodes(ctx, client); err != nil {
		return haveNone, err
	}
	files, lacks := t.inPlaceOf(s, o)
	switch {
	case len(files) == 0:
		return haveNone, nil
	case o.Replace && o.libraryCutOff(): // the choice is made
		return havePart, nil
	case o.Replace:
		return haveOther, nil
	}
	library, away := c.looks.at(client, t.item, files)
	if s.DiscType == "" && hasBlurayTitles(s) {
		s.DiscType = "Blu-ray disc"
	}
	now := o
	now.hold(library, lacks)
	now.Quality = importQuality(client.Kind, s, o)
	is := haveOther
	if now.libraryCutOff() {
		is = havePart
	} else if !o.held() {
		is = haveNone // the import failed for something else
	}
	n := slices.IndexFunc(library, func(f AppFile) bool { return f.Unread && f.Size < o.Size })
	if n < 0 {
		n = slices.IndexFunc(library, unreadFile)
	}
	if away == nil && (is == havePart || o.held() && (n < 0 || o.unsure() || !o.shown(files))) && !reflect.DeepEqual(now, o) {
		if c.rips[s.ID] == nil {
			c.rips[s.ID] = map[string]cutOffRip{}
		}
		c.rips[s.ID][o.Path] = cutOffRip{was: o.Import, held: now}
	}
	// One that is no smaller is not the first part of this file, which is all
	// that matters for one that does not wait for a choice.
	if away == nil && is != havePart && now.unsure() && (o.held() || library[n].Size < o.Size) {
		return is, notChecked(library[n].Why)
	}
	return is, away
}

// importsCutOff records them.
func (m *Manager) importsCutOff(ctx context.Context, cut map[string]map[string]cutOffRip) {
	for id, rips := range cut {
		if ctx.Err() != nil {
			return
		}
		release, err := m.claim(id)
		if err != nil {
			continue // work on it has just begun
		}
		if s, ok := m.Record(id); ok && s.Stage == StageDone {
			m.holdCutOff(s, rips)
		}
		release()
	}
}

func (m *Manager) holdCutOff(s Job, rips map[string]cutOffRip) {
	s.Outputs = slices.Clone(s.Outputs)
	found, part := false, false
	for i, o := range s.Outputs {
		if rip, ok := rips[o.Path]; ok && o.Extra == "" && o.Import == rip.was {
			s.Outputs[i], found = rip.held, true
			part = part || rip.held.libraryCutOff()
		}
	}
	if !found {
		return // tried again meanwhile
	}
	job := m.jobOf(s)
	heldWarnings(job, m.importer(s))
	if _, err := m.deps.Store.UpdateHistory(m.only(job)); err != nil {
		m.log.Warn("write history", "err", err)
	}
	m.refreshRecent(job.Snapshot())
	if part {
		m.log.Info("library file is incomplete", "job", s.ID, "title", displayTitleSnap(s))
	}
}

// importsLost records that an app gave up imports which it was said to be
// working on. They are then tried again in the background.
func (m *Manager) importsLost(ctx context.Context, lost map[string]arr.Kind) {
	for id, kind := range lost {
		if ctx.Err() != nil {
			return
		}
		release, err := m.claim(id)
		if err != nil {
			continue
		}
		s, ok := m.Record(id)
		if ok && stillImporting(s) {
			why := fmt.Sprintf("%s: restarted during the import", kind)
			outs := slices.Clone(s.Outputs)
			for i, o := range outs {
				if strings.HasPrefix(o.Import, "not imported") && !o.held() {
					outs[i].Import = "not imported: " + why
				}
			}
			s.Outputs, s.Warnings = outs, append(withoutApp(s.Warnings, kind), fmt.Sprintf("%s import failed: %s", kind, why))
			job := m.jobOf(s)
			heldWarnings(job, kind)
			s = job.Snapshot()
			if err := m.deps.Store.AppendHistory(historyRecord(s)); err != nil {
				m.log.Warn("write history", "err", err)
			}
			m.refreshRecent(s)
			m.log.Info("import was given up by the app", "job", id, "app", kind)
		}
		release()
	}
}

// markFound marks the outputs an app turned out to have, in a history record
// or nil when there is nothing to mark. Everything else in it stays.
func markFound(raw json.RawMessage, kind arr.Kind, found map[string]int64) any {
	var rec map[string]json.RawMessage
	var s Job
	if json.Unmarshal(raw, &rec) != nil || json.Unmarshal(raw, &s) != nil || !importFailed(s) {
		return nil
	}
	var marked []string
	for i, o := range s.Outputs {
		if size, ok := found[o.Path]; ok && o.Extra == "" && o.Size == size && !o.settled() {
			s.Outputs[i].Import, s.Outputs[i].Replace, marked = "imported", false, append(marked, o.Path)
		}
	}
	if len(marked) == 0 {
		return nil
	}
	replacedBy(s, marked)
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
		if !o.settled() {
			return s.Warnings
		}
	}
	return withoutApp(s.Warnings, kind)
}

// withoutApp drops the warnings about one app, which start with its name, and
// those about files that wait for a choice.
func withoutApp(warnings []string, kind arr.Kind) []string {
	var keep []string
	for _, w := range warnings {
		if !strings.HasPrefix(w, string(kind)+" ") && !strings.HasPrefix(w, string(kind)+":") && !isHeldWarning(w, kind) {
			keep = append(keep, w)
		}
	}
	return keep
}

// afterFound carries on where the import that turned out to be complete was
// given up: the copy in memory follows, and the disc's extras go next to the
// movie. The caller has claimed the disc; was is its record before, s now.
func (m *Manager) afterFound(ctx context.Context, client *arr.Client, item arr.Item, was, s Job) {
	s = m.placeStagedExtras(client, item, s)
	job := m.jobOf(s)
	m.storeEditions(ctx, job, client, item.ID, slices.DeleteFunc(mainOutputs(s.Outputs), func(o Output) bool {
		return o.Import != "imported" || slices.ContainsFunc(was.Outputs, func(b Output) bool { return b.Path == o.Path && b.settled() })
	}))
	if now := job.Snapshot(); len(now.Warnings) > len(s.Warnings) {
		s = now
		if _, err := m.deps.Store.UpdateHistory(func(id string, _ json.RawMessage) any {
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

// placeStagedExtras puts a disc's extras that are still in staging next to its
// movie, once all of the disc's titles are in the library, and records it.
func (m *Manager) placeStagedExtras(client *arr.Client, item arr.Item, s Job) Job {
	extras := false
	for _, o := range s.Outputs {
		if o.Extra != "" && strings.HasPrefix(o.Path, m.stagingRoot()+string(filepath.Separator)) {
			_, err := os.Stat(o.Path)
			extras = extras || err == nil
		}
	}
	if extras && !slices.ContainsFunc(mainOutputs(s.Outputs), func(o Output) bool { return !o.settled() }) {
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
	return s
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
// after that the ones that may have changed by themselves. A person can have
// them all checked at any time.
func (m *Manager) watchImportChecks(ctx context.Context) {
	all := true
	t := time.NewTimer(importCheckFirst)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		res, err := m.checkImports(ctx, all)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			m.log.Warn("check failed imports", "err", err)
		case res != ImportCheck{}:
			m.log.Info("failed imports checked", "imported", res.Imported, "in library", res.InLibrary, "incomplete", res.Incomplete, "missing", res.Missing, "unread", res.Unread, "unknown", res.Unknown, "why", res.Error)
		}
		if err == nil && res.Unknown == 0 { // else something was away: all of them again
			all = false
		}
		m.findFilms(ctx)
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
	needed := m.unfinishedPaths()
	for _, s := range recs {
		for _, o := range s.Outputs {
			if !o.settled() {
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

// unfinishedPaths are the files of discs in progress, held for review or
// waiting for the other discs of their film.
func (m *Manager) unfinishedPaths() map[string]bool {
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
	return needed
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

// inStaging reports whether a library file is a job's staged file or next to
// it: a library inside the staging folder has no other copy.
func (m *Manager) inStaging(client *arr.Client, f arr.File, o Output) bool {
	remote := strings.TrimRight(client.RemotePath(filepath.ToSlash(m.stagingRoot())), `/\`)
	n := len(remote)
	return samePath(client, f.Path, o.Path) || len(f.Path) > n && strings.EqualFold(f.Path[:n], remote) && (f.Path[n] == '/' || f.Path[n] == '\\')
}

func (m *Manager) deleteStaged(ctx context.Context, lib *appFiles, c stagedCopy) error {
	release, err := m.claim(c.job.ID)
	if err != nil {
		return err
	}
	defer release()
	defer m.holdFiles(c.job.ID)()
	t, err := lib.title(ctx, c.client, c.job)
	if err != nil {
		return err
	}
	f, ok, err := lib.find(ctx, c.client, t, c.job, c.out)
	if err != nil {
		return err
	}
	app := appName(c.client.Kind)
	if !ok {
		return fmt.Errorf("%s is not in %s", filepath.Base(c.out.Path), app)
	}
	if m.inStaging(c.client, f, c.out) {
		return fmt.Errorf("%s uses the staged file of %s", app, filepath.Base(c.out.Path))
	}
	if err := removeStaged(c.out); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(c.out.Path), err)
	}
	removeEmptyUpTo(filepath.Dir(c.out.Path), m.stagingRoot())
	return nil
}
