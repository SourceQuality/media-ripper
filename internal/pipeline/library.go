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
	// CutOff says that the file is not whole, Unread that it could not be
	// checked for that: this machine does not see it, or the share hangs.
	CutOff bool `json:"cut_off,omitempty"`
	Unread bool `json:"unread,omitempty"`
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
	return len(o.Lacks) == 0 && !slices.ContainsFunc(o.Library, cutOffFile)
}

// shown reports whether these are the library's files that a person was shown.
func (o Output) shown(files []arr.File) bool {
	return len(files) == len(o.Library) && !slices.ContainsFunc(files, func(f arr.File) bool {
		return !slices.ContainsFunc(o.Library, func(w AppFile) bool { return w.ID == f.ID && w.Size == f.Size })
	})
}

// hold has a file wait for a person to choose between it and the library's.
func (o *Output) hold(kind arr.Kind, library []AppFile, lacks []string) {
	o.Library, o.Lacks, o.Replace = library, lacks, false
	o.Import = fmt.Sprintf("not imported: %s already has %s", appName(kind), describeLibrary(library))
	if len(lacks) > 0 {
		o.Import += ", but not " + strings.Join(lacks, ", ")
	}
}

// settled reports whether nothing is left to do for a file: the library has
// it, or a person kept the library's.
func (o Output) settled() bool { return o.Import == "imported" || o.Import == libraryKept }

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
		out = append(out, AppFile{ID: f.ID, Path: f.Path, Size: f.Size, Quality: f.Quality})
	}
	return out
}

// lookedAt are libraryFiles that are still in the library. An import that was
// interrupted while the app copied can leave the first part of a file there.
// The app lists that by the quality in its name, as if it was whole. It only
// shows where this machine sees the library. err is errLibraryAway when the
// library did not answer in time; nothing is said of its files then.
func (m *Manager) lookedAt(client *arr.Client, list []arr.File) (out []AppFile, err error) {
	out = libraryFiles(list)
	for i, f := range out {
		var cut bool
		var size int64
		var unread error
		if err == nil && !m.lookWithin(libraryCheckWait, func() { cut, size, unread = mkv.CutOff(client.LocalPath(f.Path)) }) {
			err = errLibraryAway
		}
		switch {
		case err != nil || unread != nil:
			out[i].Unread = true
		case cut:
			out[i].CutOff, out[i].OnDisk = true, size
		}
	}
	return out, err
}

var errLibraryAway = errors.New("library folder is not responding")

func cutOffFile(f AppFile) bool { return f.CutOff }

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

// warnHeld adds a warning for the files held back. It starts with the app's
// name, so that it goes with the next try.
func warnHeld(job *Job, kind arr.Kind) {
	s := job.Snapshot()
	held := heldOutputs(s)
	if len(held) == 0 {
		return
	}
	what := describeLibrary(held[0].Library)
	var episodes []string
	for _, o := range held {
		if season, n := episodeOf(s, o); n > 0 {
			episodes = append(episodes, fmt.Sprintf("S%02dE%02d", season, n))
		}
	}
	if len(episodes) > 0 {
		what = strings.Join(episodes, ", ")
	}
	job.warn(fmt.Sprintf("%s already has %s", kind, what))
}

var errNothingHeld = errors.New("no library file to choose")

// ReplaceLibrary imports a disc's files that were held back, in the place of
// those that Radarr or Sonarr has. They delete theirs.
func (m *Manager) ReplaceLibrary(ctx context.Context, id string) (Job, error) {
	return m.retryImport(ctx, id, true, func(job *Job) error {
		if !slices.ContainsFunc(job.Snapshot().Outputs, Output.contested) {
			return errNothingHeld
		}
		job.set(func(j *Job) {
			for i, o := range j.Outputs {
				j.Outputs[i].Replace = o.contested()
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
func (m *Manager) KeepLibrary(ctx context.Context, id string) (Job, error) {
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
	var kept error // why a file is not given up
	for i, o := range s.Outputs {
		if !o.contested() {
			continue
		}
		now := o
		why, err := m.whyNotGiveUp(ctx, lib, client, t, s, &now)
		if err != nil {
			return Job{}, err
		}
		if give[i] = why == ""; !give[i] {
			kept = fmt.Errorf("%s, nothing deleted", why)
		}
		if !reflect.DeepEqual(now, o) { // the choice is another one than was shown
			job.set(func(j *Job) { j.Outputs[i] = now })
			record()
			return Job{}, kept
		}
		if !give[i] && o.keepable() {
			return Job{}, kept
		}
	}
	if !slices.Contains(slices.Collect(maps.Values(give)), true) {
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
		job.logf("%s deleted, %s keeps %s", filepath.Base(o.Path), client.Kind, describeLibrary(o.Library))
		job.set(func(j *Job) { j.Outputs[i].Import, j.Outputs[i].Replace = libraryKept, false })
	}
	job.set(func(j *Job) { j.Warnings = importWarnings(*j, client.Kind) })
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
	app, was := appName(client.Kind), describeLibrary(o.Library)
	files, lacks := t.inPlaceOf(s, *o)
	switch {
	case len(files) == 0:
		why := fmt.Sprintf("%s no longer has %s", app, was)
		o.Library, o.Lacks, o.Quality, o.Replace, o.Import = nil, nil, "", false, "not imported: "+why
		return why, nil
	case !o.shown(files):
		library, _ := m.lookedAt(client, files)
		o.hold(client.Kind, library, lacks)
		return app + " has another file now", nil
	}
	for _, f := range files {
		if ok, err := lib.onDisk(ctx, client, f); err != nil {
			return "", err
		} else if !ok {
			return fmt.Sprintf("%s no longer has %s", app, was), nil
		}
		if m.inStaging(client, f, *o) {
			return fmt.Sprintf("%s uses the staged file of %s", app, filepath.Base(o.Path)), nil
		}
	}
	now, err := m.lookedAt(client, files)
	if err != nil {
		return "", fmt.Errorf("%w, nothing deleted", err)
	}
	if !slices.Equal(lacks, o.Lacks) || !slices.ContainsFunc(o.Library, cutOffFile) && slices.ContainsFunc(now, cutOffFile) {
		o.hold(client.Kind, now, lacks)
	}
	switch {
	case len(o.Lacks) > 0:
		return fmt.Sprintf("%s has no %s", app, strings.Join(o.Lacks, ", ")), nil
	case slices.ContainsFunc(o.Library, cutOffFile):
		return app + "'s file is incomplete", nil
	}
	return "", nil
}
