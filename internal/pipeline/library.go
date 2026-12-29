package pipeline

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/sourcequality/media-ripper/internal/arr"
	"github.com/sourcequality/media-ripper/internal/mkv"
)

// Radarr and Sonarr take a file of the same quality for the one they have and
// delete that one. A rip that is no better than what the library has is
// therefore held back in the staging folder until a person says which of the
// two stays.

// AppFile is a file in the library of Radarr or Sonarr.
type AppFile struct {
	ID      int    `json:"id"`
	Path    string `json:"path"` // as the app sees it
	Size    int64  `json:"size"`
	Quality string `json:"quality,omitempty"`
	Edition string `json:"edition,omitempty"`
	// CutOff says that the file is not whole, Unread that it could not be
	// checked for that, and Why: this machine does not see it, or the share
	// hangs.
	CutOff bool   `json:"cut_off,omitempty"`
	Unread bool   `json:"unread,omitempty"`
	Why    string `json:"unread_why,omitempty"`
	// OnDisk is a cut-off file's size on the disk. The app's record may
	// still give another.
	OnDisk int64 `json:"on_disk,omitempty"`
}

// libraryKept marks a file that was given up for the library's.
const libraryKept = "library file kept"

// contested reports whether the library has a file in this one's place, and a
// person can choose between the two.
func (o Output) contested() bool {
	return o.Extra == "" && strings.HasPrefix(o.Import, "not imported") && len(o.Library) > 0
}

// held reports whether a file waits for that choice.
func (o Output) held() bool { return o.contested() && !o.Replace }

// keepable reports whether a contested file can be given up for the library's.
func (o Output) keepable() bool {
	return len(o.Lacks) == 0 && !o.libraryCutOff() && !o.unsure()
}

// libraryCutOff reports whether the library has only a part of the file.
func (o Output) libraryCutOff() bool { return slices.ContainsFunc(o.Library, cutOffFile) }

// unsure reports whether the library may have only a part of a file: it could
// not be checked. A size says nothing, a larger file can be cut off as well.
func (o Output) unsure() bool { return slices.ContainsFunc(o.Library, unreadFile) }

// sameChoice reports whether a disc still waits for a choice between the
// library files that a person was shown. Others may have come since.
func sameChoice(s Job, shown []AppFile) bool {
	var now []AppFile
	for _, o := range s.Outputs {
		if o.contested() {
			now = append(now, o.Library...)
		}
	}
	return slices.EqualFunc(now, shown, func(a, b AppFile) bool {
		return a.ID == b.ID && a.Size == b.Size && a.CutOff == b.CutOff && a.Unread == b.Unread
	})
}

// shown reports whether these are the library's files that a person was shown.
func (o Output) shown(files []arr.File) bool {
	return len(files) == len(o.Library) && !slices.ContainsFunc(files, func(f arr.File) bool {
		return !slices.ContainsFunc(o.Library, func(w AppFile) bool { return w.ID == f.ID && w.Size == f.Size })
	})
}

// alreadyInLibrary begins the warning about files that wait for a choice. The
// page has one name for each of the two: the new rip and the library file.
const alreadyInLibrary = "already in library"

// hold has a file wait for a person to choose between it and the library's.
func (o *Output) hold(library []AppFile, lacks []string) {
	for i, f := range library { // one found cut off stays so while it can't be read
		if n := slices.IndexFunc(o.Library, func(w AppFile) bool { return w.CutOff && w.ID == f.ID && w.Size == f.Size }); f.Unread && n >= 0 {
			library[i] = o.Library[n]
		}
	}
	o.Library, o.Lacks, o.Replace = library, lacks, false
	o.Import = "not imported: " + alreadyInLibrary + " as " + describeLibrary(library)
	if len(lacks) > 0 {
		o.Import += ", but not " + strings.Join(lacks, ", ")
	}
}

// settled reports whether nothing is left to do for a file: the library has
// it, or another file was kept instead.
func (o Output) settled() bool { return o.Import == "imported" || o.givenUp() }

func heldOutputs(s Job) []Output {
	return slices.DeleteFunc(slices.Clone(s.Outputs), func(o Output) bool { return !o.held() })
}

// onlyHeld reports whether all that keeps a disc's files from the library is
// a person's choice, so that trying again changes nothing.
func onlyHeld(s Job) bool {
	return importFailed(s) && !slices.ContainsFunc(s.Outputs, func(o Output) bool { return strings.HasPrefix(o.Import, "not ") && !o.held() })
}

// libraryFiles are an app's files for a record.
func libraryFiles(list []arr.File) []AppFile {
	out := make([]AppFile, 0, len(list))
	for _, f := range list {
		out = append(out, AppFile{ID: f.ID, Path: f.Path, Size: f.Size, Quality: f.Quality, Edition: f.Edition})
	}
	return out
}

// libraryLooks reads files in the library. Once it does not answer it is not
// asked again: many files would each wait for it.
type libraryLooks struct {
	m    *Manager
	away error
}

// at are libraryFiles of an item that are still in the library. An import that was
// interrupted while the app copied can leave the first part of a file there.
// The app lists that by the quality in its name, as if it was whole. It only
// shows where this machine sees the library. The error is errLibraryAway when
// the library did not answer in time; nothing is said of its files then.
func (l *libraryLooks) at(client *arr.Client, item arr.Item, list []arr.File) ([]AppFile, error) {
	out := libraryFiles(list)
	for i, f := range out {
		var cut bool
		var size int64
		var unread error
		if l.away == nil && !l.m.lookWithin(libraryCheckWait, func() {
			if cut, size, unread = mkv.CutOff(client.LocalPath(f.Path)); unread != nil {
				unread = whyUnread(client, cmp.Or(item.Root(), arr.ParentOf(arr.ParentOf(f.Path))), f.Path, unread)
			}
		}) {
			l.away = errLibraryAway
		}
		switch {
		case l.away != nil:
			out[i].Unread, out[i].Why = true, l.away.Error()
		case unread != nil:
			out[i].Unread, out[i].Why = true, unread.Error()
		case cut:
			out[i].CutOff, out[i].OnDisk = true, size
		}
	}
	return out, l.away
}

func cutOffFile(f AppFile) bool { return f.CutOff }

func unreadFile(f AppFile) bool { return f.Unread }

// replaceIDs are the library's files that go for the job's: ids and sizes.
func replaceIDs(outs []Output) map[int]int64 {
	ids := map[int]int64{}
	for _, o := range outs {
		if o.Replace {
			for _, f := range o.Library {
				ids[f.ID] = f.Size
			}
		}
	}
	return ids
}

// describeLibrary names files for people: "Remux-2160p, 61.2 GB".
func describeLibrary(list []AppFile) string {
	if len(list) == 0 {
		return "a file"
	}
	var parts []string
	for _, f := range list {
		what := gb(cmp.Or(f.OnDisk, f.Size))
		if f.Quality != "" {
			what = f.Quality + ", " + what
		}
		if f.Edition != "" {
			what = f.Edition + ", " + what
		}
		if f.CutOff {
			what += ", incomplete"
		}
		parts = append(parts, what)
	}
	return strings.Join(parts, " and ")
}

func appName(kind arr.Kind) string {
	if kind == arr.Sonarr {
		return "Sonarr"
	}
	return "Radarr"
}

// warnHeld adds a warning for the files held back.
func warnHeld(job *Job) {
	s := job.Snapshot()
	held := heldOutputs(s)
	if len(held) == 0 {
		return
	}
	what := " as " + describeLibrary(held[0].Library)
	var episodes []string
	for _, o := range held {
		if season, n := episodeOf(s, o); n > 0 {
			episodes = append(episodes, fmt.Sprintf("S%02dE%02d", season, n))
		}
	}
	if len(episodes) > 0 {
		what = ": " + strings.Join(episodes, ", ")
	}
	job.warn(alreadyInLibrary + what)
}

// heldWarnings brings the warnings about files that are held back up to date.
// Those about files that failed for another reason stay.
func heldWarnings(job *Job, kind arr.Kind) {
	job.set(func(j *Job) {
		if onlyHeld(*j) {
			j.Warnings = withoutApp(j.Warnings, kind)
		}
		j.Warnings = slices.DeleteFunc(slices.Clone(j.Warnings), func(w string) bool { return isHeldWarning(w, kind) })
	})
	warnHeld(job)
}

// isHeldWarning knows those of v0.26 and v0.27 too, such as "radarr already has
// Remux-1080p, 31.2 GB".
func isHeldWarning(w string, kind arr.Kind) bool {
	return strings.HasPrefix(w, alreadyInLibrary) || strings.HasPrefix(w, string(kind)+" already has ")
}

var (
	errNothingHeld   = errors.New("no library file to choose")
	errChoiceChanged = errors.New("library files have changed, choose again")
)

// ReplaceLibrary imports a disc's files that were held back, in the place of
// those that Radarr or Sonarr has. They delete theirs. shown are the library
// files that the person chose to have replaced, in the order of the outputs.
func (m *Manager) ReplaceLibrary(ctx context.Context, id string, shown []AppFile) (Job, error) {
	if s, ok := m.Record(id); ok && hasVersions(s) {
		return Job{}, errVersions
	}
	return m.replaceLibrary(ctx, id, shown, nil)
}

// replaceLibrary is ReplaceLibrary for some titles, nil for all.
func (m *Manager) replaceLibrary(ctx context.Context, id string, shown []AppFile, titles []int) (Job, error) {
	return m.retryImport(ctx, id, true, func(job *Job) error {
		s := job.Snapshot()
		if !slices.ContainsFunc(s.Outputs, Output.contested) {
			return errNothingHeld
		}
		if !sameChoice(s, shown) {
			return errChoiceChanged
		}
		job.set(func(j *Job) {
			for i, o := range j.Outputs {
				j.Outputs[i].Replace = o.contested() && (titles == nil || slices.Contains(titles, o.TitleID))
			}
		})
		// Recorded first: a restart carries on with the choice.
		_, err := m.deps.Store.UpdateHistory(m.only(job))
		return err
	})
}

// only rewrites a job's record.
func (m *Manager) only(job *Job) func(id string, raw json.RawMessage) any {
	s := job.Snapshot()
	return func(id string, _ json.RawMessage) any {
		if id != s.ID {
			return nil
		}
		return historyRecord(s)
	}
}

// KeepLibrary gives up a disc's files for the ones that Radarr or Sonarr has
// in their place, and deletes them from the staging folder. The app's files
// are looked up again first: nothing is deleted unless they are those that
// the person was shown, and on the app's disk.
func (m *Manager) KeepLibrary(ctx context.Context, id string, shown []AppFile) (Job, error) {
	if s, ok := m.Record(id); ok && hasVersions(s) {
		return Job{}, errVersions
	}
	return m.keepLibrary(ctx, id, shown, nil)
}

// keepLibrary is KeepLibrary without the files of some titles, which are to be
// imported.
func (m *Manager) keepLibrary(ctx context.Context, id string, shown []AppFile, without []int) (Job, error) {
	release, err := m.claim(id)
	if err != nil {
		return Job{}, err
	}
	defer release()
	job, err := m.finishedJob(id)
	if err != nil {
		return Job{}, err
	}
	s := job.Snapshot()
	if s.Stage != StageDone || !slices.ContainsFunc(s.Outputs, Output.contested) {
		return Job{}, errNothingHeld
	}
	if !sameChoice(s, shown) {
		return Job{}, errChoiceChanged
	}
	client := m.rt.Load().arrFor(s.Identity)
	if client == nil {
		return Job{}, errors.New("Radarr/Sonarr is not configured")
	}
	defer m.holdFiles(id)()
	lib := newAppFiles()
	if working, err := lib.importing(ctx, client, s); err != nil {
		return Job{}, err
	} else if working { // from an earlier try
		return Job{}, fmt.Errorf("%s is importing the rip, nothing deleted", appName(client.Kind))
	}
	t, err := lib.title(ctx, client, s)
	if err == nil {
		err = t.loadEpisodes(ctx, client)
	}
	if err != nil {
		return Job{}, err
	}
	job.set(func(j *Job) { j.rt = m.rt.Load() })
	record := func() Job {
		s := job.Snapshot()
		if err := m.deps.Store.AppendHistory(historyRecord(s)); err != nil {
			m.log.Warn("write history", "err", err)
		}
		return s
	}
	give := map[int]bool{}
	update := func() {
		heldWarnings(job, client.Kind)
		record()
	}
	changed, refused := false, false
	var kept error // why a file is not given up
	for i, o := range s.Outputs {
		if !o.contested() || slices.Contains(without, o.TitleID) {
			continue
		}
		if stays, err := staysInstead(s, o, without); err != nil {
			return Job{}, err
		} else if stays {
			give[i] = true
			continue
		}
		now := o
		why, err := m.whyNotGiveUp(ctx, lib, client, t, s, &now)
		if err != nil {
			if changed {
				update()
			}
			return Job{}, err
		}
		if give[i] = why == ""; !give[i] {
			kept = fmt.Errorf("%s, nothing deleted", why)
		}
		if !reflect.DeepEqual(now, o) {
			job.set(func(j *Job) { j.Outputs[i] = now })
			changed = true
		}
		refused = refused || !give[i] && o.keepable()
	}
	if changed { // the choice is another one than was shown
		update()
		return Job{}, cmp.Or(kept, errChoiceChanged)
	}
	if refused || !slices.Contains(slices.Collect(maps.Values(give)), true) {
		return Job{}, kept
	}
	for i, o := range s.Outputs {
		if !give[i] {
			continue
		}
		if err = removeStaged(o); err != nil {
			err = fmt.Errorf("%s: %w", filepath.Base(o.Path), err)
			break
		}
		removeEmptyUpTo(filepath.Dir(o.Path), m.stagingRoot())
		what := keptFor(s, o, without)
		if job.logf("%s deleted, %s", filepath.Base(o.Path), what); what == libraryKept {
			job.logf("library file: %s", describeLibrary(o.Library))
		}
		job.set(func(j *Job) { j.Outputs[i].Import, j.Outputs[i].Replace = what, false })
	}
	job.set(func(j *Job) { j.Warnings = importWarnings(*j, client.Kind) })
	heldWarnings(job, client.Kind)
	if now := job.Snapshot(); !slices.ContainsFunc(mainOutputs(now.Outputs), func(o Output) bool { return !o.settled() }) {
		m.placeExtras(job, client, t.item)
	}
	s = record()
	m.log.Info("library file kept", "job", id, "title", displayTitleSnap(s), "app", client.Kind)
	return s, err
}

// whyNotGiveUp says why a file must not be deleted for the library's, "" when
// it can be: the app has to list the files that the person was shown and have
// them on its disk, whole, for every episode of this one. o is brought up to
// date with what the app has now.
func (m *Manager) whyNotGiveUp(ctx context.Context, lib *appFiles, client *arr.Client, t *heldTitle, s Job, o *Output) (string, error) {
	gone := "library no longer has " + describeLibrary(o.Library)
	looks := &libraryLooks{m: m}
	files, lacks := t.inPlaceOf(s, *o)
	switch {
	case len(files) == 0:
		o.Library, o.Lacks, o.Quality, o.Replace, o.Import = nil, nil, "", false, "not imported: "+gone
		return gone, nil
	case !o.shown(files):
		library, _ := looks.at(client, t.item, files)
		o.hold(library, lacks)
		return "library has another file now", nil
	}
	for _, f := range files {
		if ok, err := lib.onDisk(ctx, client, f); err != nil {
			return "", err
		} else if !ok {
			return gone, nil
		}
		if m.inStaging(client, f, *o) {
			return "library file is in the staging folder", nil
		}
	}
	now, err := looks.at(client, t.item, files)
	if err != nil {
		return "", fmt.Errorf("%w, nothing deleted", err)
	}
	is := *o
	is.hold(now, lacks)
	if !slices.Equal(lacks, o.Lacks) || is.libraryCutOff() != o.libraryCutOff() || is.unsure() != o.unsure() {
		*o = is
	}
	switch {
	case len(is.Lacks) > 0:
		return "library has no " + strings.Join(is.Lacks, ", "), nil
	case is.libraryCutOff():
		return "library file is incomplete", nil
	case is.unsure():
		return "library file not checked: " + is.Library[slices.IndexFunc(is.Library, unreadFile)].Why, nil
	}
	return "", nil
}
