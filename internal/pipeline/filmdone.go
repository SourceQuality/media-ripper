package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/sourcequality/media-ripper/internal/arr"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/postprocess"
	"github.com/sourcequality/media-ripper/internal/store"
)

// A film's discs can also be joined outside Media Ripper, say next to a
// library that is slow to reach from here, and the film put into Radarr by
// hand. Radarr is therefore asked for the films that could not be joined here,
// and a person can mark any of them as done.

// joiningWarning begins the warning of a job whose film could not be joined.
const joiningWarning = "joining "

// filmLookWait is how long marking a film as done waits for Radarr.
var filmLookWait = 20 * time.Second

// radarrFilm is a film as Radarr has it.
type radarrFilm struct {
	client *arr.Client
	item   arr.Item
	file   AppFile
}

// aboutAsLarge reports whether a file can be all of a film's discs in one:
// joining changes their size by much less than a tenth. A smaller one is
// another release, or half of the film.
func aboutAsLarge(file, discs int64) bool {
	return discs > 0 && file > discs-discs/10 && file < discs+discs/10
}

// inRadarr looks for a whole film in Radarr, going by its discs' size. It is
// nil when Radarr has none, or only a part of the file.
func (m *Manager) inRadarr(ctx context.Context, lib *appFiles, id *metadata.Identity, discs int64) (*radarrFilm, error) {
	client := m.rt.Load().arrFor(id)
	if client == nil {
		return nil, nil
	}
	t, err := lib.title(ctx, client, Job{Identity: id})
	if err != nil {
		return nil, err
	}
	looks := libraryLooks{m: m}
	for _, f := range t.files {
		if !aboutAsLarge(f.Size, discs) {
			continue
		}
		if ok, err := lib.onDisk(ctx, client, f); err != nil {
			return nil, err
		} else if !ok {
			continue
		}
		if files, _ := looks.at(client, t.item, []arr.File{f}); !files[0].CutOff {
			return &radarrFilm{client: client, item: t.item, file: files[0]}, nil
		}
	}
	return nil, nil
}

func filmIdentity(f store.FilmSet) *metadata.Identity {
	return &metadata.Identity{Kind: metadata.KindMovie, Title: f.Title, Year: f.Year, TMDBID: f.TMDBID}
}

// findFilms looks in Radarr for the films whose discs could not be joined.
func (m *Manager) findFilms(ctx context.Context) {
	m.mu.Lock()
	before := m.filmFiles
	m.mu.Unlock()
	lib, found := newAppFiles(), map[string]AppFile{}
	for _, f := range m.deps.Store.FilmSets() {
		if f.Error == "" {
			continue
		}
		var size int64
		for _, p := range f.Parts {
			size += p.Size
		}
		film, err := m.inRadarr(ctx, lib, filmIdentity(f), size)
		if file, ok := before[f.ID]; err != nil && ok {
			found[f.ID] = file // nothing says that it is gone
		}
		if film != nil {
			found[f.ID] = film.file
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.filmFiles = found
}

// FilmDone says what MarkFilmDone found.
type FilmDone struct {
	InRadarr *AppFile `json:"in_radarr,omitempty"`
	// Folder has ripped discs that are still there.
	Folder string `json:"folder,omitempty"`
}

// MarkFilmDone closes a film on a person's word that it was finished outside
// Media Ripper, also one whose set was removed. With the film in Radarr the
// records read as if it had been joined here. No ripped disc is deleted.
func (m *Manager) MarkFilmDone(ctx context.Context, id string) (FilmDone, error) {
	set, known, discs, err := m.waitingDiscs(id)
	if err != nil {
		return FilmDone{}, err
	}
	var done FilmDone
	var film *radarrFilm
	if ident, size := discsOf(set, known, discs); ident != nil {
		look, cancel := context.WithTimeout(ctx, filmLookWait)
		film, err = m.inRadarr(look, newAppFiles(), ident, size)
		cancel()
		if ctx.Err() != nil {
			return FilmDone{}, ctx.Err()
		}
		if err != nil { // the person's word is enough
			m.log.Warn("look for the film in Radarr", "film", id, "err", err)
		}
	}
	if !m.claimJoin(id) {
		return FilmDone{}, errors.New("discs are being joined")
	}
	defer m.releaseJoin(id)
	if _, coming, _ := m.filmDiscs(id, ""); len(coming) > 0 { // it would open the film again
		return FilmDone{}, errors.New("a disc of this movie is still being ripped or copied")
	}
	if _, _, discs, err = m.waitingDiscs(id); err != nil { // Radarr took a while to answer
		return FilmDone{}, err
	}
	for _, s := range discs {
		release, err := m.claim(s.ID)
		if err != nil {
			return FilmDone{}, err
		}
		defer release()
	}
	closed := closeDiscs(discs, film)
	if _, err := m.deps.Store.UpdateHistory(func(id string, _ json.RawMessage) any {
		if i := slices.IndexFunc(closed, func(s Job) bool { return s.ID == id }); i >= 0 {
			return historyRecord(closed[i])
		}
		return nil
	}); err != nil {
		return FilmDone{}, err
	}
	if err := m.deps.Store.DeleteFilmSet(id); err != nil {
		return FilmDone{}, err
	}
	for i, s := range closed {
		if film != nil && i == 0 {
			s = m.placeStagedExtras(film.client, film.item, s)
		}
		m.refreshRecent(s)
	}
	if film != nil {
		done.InRadarr = &film.file
	}
	m.log.Info("film marked as done", "film", id, "in radarr", film != nil)
	dir, left := partsDir(m.Config(), id), false
	if !m.lookWithin(libraryCheckWait, func() {
		removeEmptyTree(dir)
		_, err := os.Stat(dir)
		left = err == nil
	}) || left {
		done.Folder = dir
	}
	return done, nil
}

// waitingDiscs returns a film's set, if there still is one, and the records of
// the discs that wait for it, the last one first.
func (m *Manager) waitingDiscs(id string) (set store.FilmSet, known bool, discs []Job, err error) {
	set, known = m.deps.Store.FilmSet(id)
	recs, err := m.records()
	if err != nil {
		return set, known, nil, err
	}
	for _, s := range recs {
		if s.Part.waiting() && s.Part.Set == id && s.Identity.Identified() {
			discs = append(discs, s)
		}
	}
	if !known && len(discs) == 0 {
		return set, false, nil, errors.New("set not found")
	}
	slices.SortStableFunc(discs, func(a, b Job) int { return b.FinishedAt.Compare(a.FinishedAt) })
	return set, known, discs, nil
}

// discsOf is what a film is and how large its discs are together.
func discsOf(set store.FilmSet, known bool, discs []Job) (id *metadata.Identity, size int64) {
	if known {
		for _, p := range set.Parts {
			size += p.Size
		}
		return filmIdentity(set), size
	}
	for _, s := range newestOfEach(discs) {
		size += mainSize(s)
	}
	return discs[0].Identity, size
}

func mainSize(s Job) (size int64) {
	for _, o := range mainOutputs(s.Outputs) {
		size += o.Size
	}
	return size
}

// newestOfEach leaves out the records of discs that were ripped again.
func newestOfEach(discs []Job) []Job {
	seen := map[int]bool{}
	var out []Job
	for _, s := range discs {
		if !seen[s.Part.Number] {
			seen[s.Part.Number] = true
			out = append(out, s)
		}
	}
	return out
}

// closeDiscs are the discs' records once their film is done. As after a join,
// the film's file belongs to the last disc, the first in the list; without one
// they only say that the film is done.
func closeDiscs(discs []Job, film *radarrFilm) []Job {
	var length time.Duration
	for _, s := range newestOfEach(discs) {
		for _, o := range mainOutputs(s.Outputs) {
			length += o.Duration
		}
	}
	var extras []Output
	out := slices.Clone(discs)
	for i, s := range out {
		main := mainOutputs(s.Outputs)
		s.Part = &DiscPart{Number: s.Part.Number, Total: s.Part.Total, Auto: s.Part.Auto, State: partJoined, Marked: film == nil}
		s.Outputs = slices.DeleteFunc(slices.Clone(s.Outputs), func(o Output) bool { return o.Extra == "" })
		s.Warnings = slices.DeleteFunc(slices.Clone(s.Warnings), func(w string) bool { return strings.HasPrefix(w, joiningWarning) })
		switch {
		case film == nil:
		case i > 0: // to be placed with the film
			extras = append(extras, s.Outputs...)
			s.Outputs = nil
		case len(main) > 0:
			whole := Output{Path: film.client.LocalPath(film.file.Path), Size: film.file.Size, TitleID: main[0].TitleID, Duration: length, Import: "imported"}
			s.Outputs = append([]Output{whole}, s.Outputs...)
		}
		out[i] = s
	}
	if len(out) > 0 {
		out[0].Outputs = append(out[0].Outputs, extras...)
	}
	return out
}

// shortenOldErrors takes mkvmerge's output out of the errors that versions up
// to 0.27 saved with it.
func (m *Manager) shortenOldErrors() {
	for _, f := range m.deps.Store.FilmSets() {
		short := postprocess.ShortError(f.Error)
		if short == f.Error {
			continue
		}
		if _, err := m.deps.Store.UpdateFilmSet(f.ID, func(f *store.FilmSet) error { f.Error = short; return nil }); err != nil {
			m.log.Warn("film discs", "film", f.ID, "err", err)
		}
	}
	if _, err := m.deps.Store.UpdateHistory(func(_ string, raw json.RawMessage) any {
		if !bytes.Contains(raw, []byte("mkvmerge: ")) {
			return nil
		}
		var rec map[string]json.RawMessage
		var warnings []string
		if json.Unmarshal(raw, &rec) != nil || json.Unmarshal(rec["warnings"], &warnings) != nil {
			return nil
		}
		short := make([]string, len(warnings))
		for i, w := range warnings {
			short[i] = postprocess.ShortError(w)
		}
		data, err := json.Marshal(short)
		if err != nil || slices.Equal(short, warnings) {
			return nil
		}
		rec["warnings"] = data
		return rec
	}); err != nil {
		m.log.Warn("write history", "err", err)
	}
}
