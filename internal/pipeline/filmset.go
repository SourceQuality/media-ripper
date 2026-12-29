package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/naming"
	"github.com/sourcequality/media-ripper/internal/notify"
	"github.com/sourcequality/media-ripper/internal/postprocess"
	"github.com/sourcequality/media-ripper/internal/selector"
	"github.com/sourcequality/media-ripper/internal/store"
)

// A film on several discs: each disc is ripped by its own job, and what it
// gives waits in staging (…/_incoming/_parts/<film>/) until every disc is
// there. The job of the last one puts them together, into one file or as
// "- part1", "- part2", and carries on as if one disc had held the film.
//
// A disc is taken for part of a film when its feature is clearly shorter
// than the film and its label or TheDiscDB numbers it; otherwise a person
// says so where a title is corrected.

// partsSubdir, under the staging folder, holds the discs that wait.
const partsSubdir = "_parts"

// States of a DiscPart.
const (
	partWaiting = "waiting" // kept until the other discs are there
	partJoined  = "joined"  // the film is whole
)

// maxDiscs bounds the disc number a person can give.
const maxDiscs = 20

// DiscPart says a job's disc holds one part of a film. It is replaced, never
// changed in place: snapshots share it.
type DiscPart struct {
	Number int `json:"number"`
	Total  int `json:"total"`
	// Auto: recognised by media-ripper, not said by a person.
	Auto  bool   `json:"auto,omitempty"`
	State string `json:"state,omitempty"`
	// Set is the film's record while its discs are being collected.
	Set string `json:"set,omitempty"`
	// Marked: a person said that the film is done, and Radarr has no file
	// of it that shows so.
	Marked bool `json:"marked,omitempty"`
}

// open reports whether the job's file is only a part of the film.
func (p *DiscPart) open() bool { return p != nil && p.State != partJoined }

func (p *DiscPart) waiting() bool { return p != nil && p.State == partWaiting }

// filmSetID names a film's record and staging folder.
func filmSetID(id *metadata.Identity) string {
	if id.TMDBID > 0 {
		return fmt.Sprintf("tmdb-%d", id.TMDBID)
	}
	name := strings.ToLower(id.Title)
	if id.Year > 0 {
		name += fmt.Sprintf(" %d", id.Year)
	}
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r > 127:
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	return "film-" + strings.Trim(b.String(), "-")
}

func filmName(title string, year int) string {
	if year > 0 {
		return fmt.Sprintf("%s (%d)", title, year)
	}
	return title
}

func partsDir(cfg *config.Config, setID string) string {
	return filepath.Join(cfg.Output.Path, cfg.Arr.StagingSubdir, partsSubdir, setID)
}

// partPath is where a disc's part of a film waits.
func partPath(cfg *config.Config, id *metadata.Identity, number int, ext string) string {
	name := naming.Sanitize(fmt.Sprintf("%s - part%d", filmName(id.Title, id.Year), number))
	return filepath.Join(partsDir(cfg, filmSetID(id)), name+ext)
}

// mainPicks are the picks that are not extras.
func mainPicks(sel *selector.Selection) []selector.Pick {
	if sel == nil {
		return nil
	}
	var out []selector.Pick
	for _, p := range sel.Picks {
		if p.Extra == "" {
			out = append(out, p)
		}
	}
	return out
}

// detectPart recognises a disc that holds part of a film: numbered by its
// label or TheDiscDB, its feature between a quarter and four fifths of the
// film's length. A bonus disc of a film already ripped whole is not one.
func (m *Manager) detectPart(job *Job, id *metadata.Identity, sel *selector.Selection, confirmed *store.DiscMatch) *DiscPart {
	if !id.Identified() || id.Kind != metadata.KindMovie {
		return nil
	}
	main := mainPicks(sel)
	if len(main) != 1 {
		return nil
	}
	if confirmed != nil {
		if confirmed.Part > 0 {
			return &DiscPart{Number: confirmed.Part, Total: max(confirmed.Parts, confirmed.Part, 2)}
		}
		return nil // a person said it is the whole film
	}
	if id.Runtime <= 0 {
		return nil
	}
	length := main[0].Title.Duration
	share := float64(length) / float64(id.Runtime)
	s := job.Snapshot()
	number := id.Disc
	if number == 0 && s.CatalogDisc != nil {
		number = s.CatalogDisc.Index
	}
	if total := m.awaitedPart(id, number, s.Fingerprint); total > 0 {
		return &DiscPart{Number: number, Total: total, Auto: true}
	}
	if share < 0.25 || share > 0.8 || absDur(length-id.Runtime) <= job.rt.cfg.Selection.MovieRuntimeTolerance.D() {
		return nil
	}
	if number <= 0 || number > maxDiscs || m.hasWholeFilm(id) {
		return nil
	}
	return &DiscPart{Number: number, Total: max(2, number, int(math.Round(1/share))), Auto: true}
}

// awaitedPart returns how many discs a film has when it waits for this disc
// number and the listed length says nothing: a person has put a disc as long
// as the whole listed film down as one part, so the listing is a shorter cut.
func (m *Manager) awaitedPart(id *metadata.Identity, number int, fp string) int {
	set, _, _ := m.filmDiscs(filmSetID(id), fp)
	awaited, longCut := false, false
	for _, n := range set.Missing() {
		awaited = awaited || n == number
	}
	for _, p := range set.Parts {
		longCut = longCut || float64(p.Duration) > 0.8*float64(id.Runtime)
	}
	if !awaited || !longCut {
		return 0
	}
	return set.Total
}

// discNumber finds a disc number in a label: "FILM_DISC_2", "FILM_D2". A
// volume or part number is not one: it is usually in the film's own title.
var discNumber = regexp.MustCompile(`(?i)(?:^|[ _.-])(?:DISC|DISK|DVD|BD|D)[ _.-]*0*[1-9]\d?(?:$|[ _.-])`)

// numberedDisc reports whether a movie's disc is labelled as one of several.
func numberedDisc(s Job) bool {
	return s.Identity != nil && s.Identity.Kind == metadata.KindMovie && discNumber.MatchString(s.Label)
}

// maybeHalf reports whether a movie that would be filed as a whole film may be
// only a part of one: its disc is labelled as one of several (half of a long
// cut can be as long as the listed, shorter one), or it is much shorter than
// the film. Such a disc stays in staging for a person, with or without Radarr,
// unless TheDiscDB verified it or everything is to be imported.
func maybeHalf(s Job, cfg *config.Config) bool {
	id := s.Identity
	if cfg.Arr.ImportPolicy == PolicyAlways || !id.Identified() || id.Kind != metadata.KindMovie || id.Source == sourceManual || s.Part != nil {
		return false
	}
	if s.HashMatched || s.CatalogMatched > 0 && s.CatalogMatched == s.CatalogCompared {
		return false
	}
	main := mainPicks(s.Selection)
	if len(main) != 1 {
		return false
	}
	return numberedDisc(s) || float64(main[0].Title.Duration) < 0.8*float64(id.Runtime)
}

// hasWholeFilm reports whether another disc already gave the whole film. It
// may still be on its way into the library.
func (m *Manager) hasWholeFilm(id *metadata.Identity) bool {
	long := func(d time.Duration) bool { return float64(d) > 0.8*float64(id.Runtime) }
	same := func(j Job) bool {
		return j.Part == nil && j.Identity != nil && j.Identity.Kind == metadata.KindMovie && filmSetID(j.Identity) == filmSetID(id)
	}
	whole := func(j Job) bool {
		return same(j) && slices.ContainsFunc(mainOutputs(j.Outputs), func(o Output) bool { return long(o.Duration) })
	}
	m.mu.Lock()
	working := slices.Clone(m.finishing)
	m.mu.Unlock()
	for _, job := range working {
		j := m.asCorrected(job.Snapshot())
		if whole(j) || same(j) && !j.Stage.Terminal() && !maybeHalf(j, job.rt.cfg) && slices.ContainsFunc(mainPicks(j.Selection), func(p selector.Pick) bool { return long(p.Title.Duration) }) {
			return true
		}
	}
	hist, err := m.deps.Store.History(0)
	if err != nil {
		return false
	}
	for _, raw := range hist {
		var j Job
		if json.Unmarshal(raw, &j) == nil && j.Stage == StageDone && whole(j) {
			return true
		}
	}
	return false
}

// applyPart carries a correction's word on the disc's place in the film over
// to the job. The caller holds the job's lock.
func applyPart(j *Job, e ReviewEdit) {
	switch {
	case e.Kind != metadata.KindMovie:
		j.Part = nil
	case e.Part < 0:
		if j.Part.open() {
			j.Part = nil
		}
	case e.Part > 0:
		j.Part = &DiscPart{Number: e.Part, Total: max(e.Parts, e.Part, 2)}
	}
}

func validPart(e *ReviewEdit) error {
	if e.Part <= 0 {
		return nil
	}
	if e.Kind != metadata.KindMovie {
		return errors.New("only movies can span multiple discs")
	}
	if e.Part > maxDiscs || e.Parts > maxDiscs {
		return fmt.Errorf("a movie can have at most %d discs", maxDiscs)
	}
	return nil
}

// partConflict says why a job's part cannot be kept with the film's others.
func (m *Manager) partConflict(s Job) error {
	if !s.Part.open() || !s.Identity.Identified() || s.Identity.Kind != metadata.KindMovie {
		return nil
	}
	if n := len(mainOutputs(s.Outputs)); n > 1 {
		return fmt.Errorf("%d versions of the movie selected, select one to join with the other discs", n)
	}
	set, ok := m.deps.Store.FilmSet(filmSetID(s.Identity))
	if !ok {
		return nil
	}
	return takenBy(set, s)
}

func takenBy(set store.FilmSet, s Job) error {
	p, ok := set.Parts[s.Part.Number]
	if !ok || p.JobID == s.ID || (p.Fingerprint != "" && p.Fingerprint == s.Fingerprint) {
		return nil
	}
	from := ""
	if p.Label != "" {
		from = " (" + p.Label + ")"
	}
	return fmt.Errorf("disc %d of %s is already ripped%s, enter a different disc number", s.Part.Number, filmName(set.Title, set.Year), from)
}

// settle ends a job whose files are delivered: a film's part waits for the
// other discs, an unverified disc for a person, the rest is imported.
func (m *Manager) settle(ctx context.Context, job *Job) {
	s := job.Snapshot()
	if s.Part.open() && len(mainOutputs(s.Outputs)) > 0 && s.Identity.Identified() && s.Identity.Kind == metadata.KindMovie {
		whole, err := m.keepPart(ctx, job)
		if err != nil {
			job.warn(err.Error())
			m.holdForReview(job, err.Error())
			return
		}
		if !whole {
			job.setStage(StageDone, "done")
			return
		}
	} else if err := m.deps.Store.DropFilmPart(s.ID, ""); err != nil {
		m.log.Warn("film discs", "job", s.ID, "err", err)
	}
	m.importOrHold(ctx, job)
}

// importOrHold imports a job's files, or holds them for a person.
func (m *Manager) importOrHold(ctx context.Context, job *Job) {
	if needsReview(job.Snapshot(), job.rt) {
		m.holdForReview(job, "titles not verified (arr.import_policy "+job.rt.cfg.Arr.ImportPolicy+")")
		return
	}
	m.keepImport(job)
	m.arrHandoff(ctx, job)
	job.setStage(StageDone, "done")
}

// keepPart records a job's disc with its film and, when it was the last one
// missing, makes the film whole. It reports whether the job now holds the
// whole film; an error means the disc does not fit with the others.
func (m *Manager) keepPart(ctx context.Context, job *Job) (whole bool, err error) {
	s := job.Snapshot()
	if err := m.partConflict(s); err != nil {
		return false, err
	}
	out, id, part := mainOutputs(s.Outputs)[0], s.Identity, *s.Part
	setID := filmSetID(id)
	if err := m.deps.Store.DropFilmPart(s.ID, setID); err != nil {
		m.log.Warn("film discs", "job", s.ID, "err", err)
	}
	var replaced []string
	set, err := m.deps.Store.UpdateFilmSet(setID, func(f *store.FilmSet) error {
		if err := takenBy(*f, s); err != nil {
			return err
		}
		f.Title, f.Year, f.TMDBID = id.Title, id.Year, id.TMDBID
		if id.Runtime > 0 {
			f.Runtime = id.Runtime
		}
		if part.Auto {
			f.Total = max(f.Total, part.Total)
		} else {
			f.Total = part.Total
		}
		for n, p := range f.Parts { // the same disc again, or numbered anew
			if p.JobID == s.ID || (p.Fingerprint != "" && p.Fingerprint == s.Fingerprint) {
				if p.Path != out.Path {
					replaced = append(replaced, p.Path)
				}
				delete(f.Parts, n)
			}
		}
		f.Parts[part.Number] = store.FilmPart{JobID: s.ID, Fingerprint: s.Fingerprint, Label: s.Label, Path: out.Path, Size: out.Size, Duration: out.Duration, At: time.Now()}
		var length time.Duration
		for _, p := range f.Parts {
			length += p.Duration
		}
		// The lengths add up to the film: no other disc is missing, whatever
		// was expected from the first one's.
		if part.Auto && len(f.Parts) > 1 && f.Runtime > 0 && absDur(length-f.Runtime) <= job.rt.cfg.Selection.MovieRuntimeTolerance.D() {
			f.Total = len(f.Parts)
		}
		f.Error = ""
		return nil
	})
	if err != nil {
		return false, err
	}
	for _, p := range replaced {
		_ = os.Remove(p) // an earlier rip of this same disc
	}
	job.set(func(j *Job) {
		j.Part = &DiscPart{Number: part.Number, Total: set.Total, Auto: part.Auto, State: partWaiting, Set: setID}
	})
	if !set.Complete() {
		job.logf("saved as disc %d of %d of %s, waiting for %s", part.Number, set.Total, filmName(set.Title, set.Year), discList(set.Missing()))
		return false, nil
	}
	return m.completeFilm(ctx, job, set), nil
}

func discList(nums []int) string {
	s := make([]string, len(nums))
	for i, n := range nums {
		s[i] = fmt.Sprint(n)
	}
	switch len(s) {
	case 0:
		return "no other disc"
	case 1:
		return "disc " + s[0]
	}
	return "discs " + strings.Join(s[:len(s)-1], ", ") + " and " + s[len(s)-1]
}

// claimJoin marks a film as being put together, so it happens once.
func (m *Manager) claimJoin(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.joining[id] {
		return false
	}
	if m.joining == nil {
		m.joining = map[string]bool{}
	}
	m.joining[id] = true
	return true
}

func (m *Manager) releaseJoin(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.joining, id)
}

// completeFilm puts a film's discs together under job and reports whether
// it did. A failure leaves every disc where it is, for another try; one cut
// short by a stop is tried again at the next start.
func (m *Manager) completeFilm(ctx context.Context, job *Job, set store.FilmSet) bool {
	if !m.claimJoin(set.ID) {
		return false
	}
	defer m.releaseJoin(set.ID)
	err := m.joinFilm(ctx, job, set)
	if err == nil {
		return true
	}
	if ctx.Err() != nil {
		job.logf("joining interrupted, will retry on restart")
		return false
	}
	var failed *postprocess.MkvmergeError
	if errors.As(err, &failed) {
		m.log.Warn("mkvmerge failed", "film", set.ID, "err", errors.Unwrap(failed), "output", failed.Output)
	}
	why := fmt.Sprintf("%s%s failed: %v", joiningWarning, filmName(set.Title, set.Year), err)
	job.logf("%s", why)
	job.warn(why)
	if _, serr := m.deps.Store.UpdateFilmSet(set.ID, func(f *store.FilmSet) error { f.Error = err.Error(); return nil }); serr != nil {
		m.log.Warn("film discs", "film", set.ID, "err", serr)
	}
	return false
}

func (m *Manager) joinFilm(ctx context.Context, job *Job, set store.FilmSet) error {
	cfg, s := job.rt.cfg, job.Snapshot()
	numbers := set.Numbers()
	job.setStage(StagePostProcess, fmt.Sprintf("joining %d discs", len(numbers)))
	select {
	case m.deliverSlot <- struct{}{}: // it moves as much as a copy does
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-m.deliverSlot }()
	for _, n := range numbers {
		defer m.holdFiles(set.Parts[n].JobID)()
	}

	var inputs []string
	var size int64
	var length time.Duration
	for _, n := range numbers {
		p := set.Parts[n]
		if _, err := os.Stat(p.Path); err != nil {
			return fmt.Errorf("file of disc %d missing (%s), rip that disc again", n, p.Path)
		}
		inputs = append(inputs, p.Path)
		size += p.Size
		length += p.Duration
	}
	main := mainPicks(s.Selection)
	if len(main) == 0 {
		return errors.New("last disc has no movie title")
	}
	// Where the whole film goes: the place one disc's film would have.
	whole := s
	whole.Part = &DiscPart{Number: s.Part.Number, Total: len(numbers), Auto: s.Part.Auto, State: partJoined}
	dest, err := destPath(cfg, job.rt, whole, main[0], filepath.Ext(inputs[0]), strings.Contains(strings.ToLower(s.DiscType), "blu"))
	if err != nil {
		return err
	}
	client := job.rt.arrFor(s.Identity)
	asParts := client == nil && len(inputs) > 1 && (cfg.Output.SplitFilms == "parts" || !postprocess.CanJoin())
	if asParts && cfg.Output.SplitFilms != "parts" {
		job.logf("mkvmerge not installed, keeping separate parts")
	}
	if err := mkdirAll(filepath.Dir(dest), os.FileMode(cfg.Output.DirMode)); err != nil {
		return err
	}
	var outs []Output
	if asParts {
		outs, err = m.placeParts(ctx, job, set, dest)
	} else {
		src := inputs[0]
		if len(inputs) > 1 {
			if src, err = m.joinFiles(ctx, job, set, inputs, size); err != nil {
				return err
			}
		}
		if dest, size, err = moveFree(ctx, src, dest, os.FileMode(cfg.Output.FileMode), cfg.Output.Overwrite); err == nil {
			outs = []Output{{Path: dest, Size: size, TitleID: main[0].Title.ID, Duration: length}}
		}
	}
	if err != nil {
		return err
	}
	job.logf("%s joined: %s", filmName(set.Title, set.Year), dest)

	// From here the film is there; what is left is tidying.
	for _, o := range s.Outputs {
		if o.Extra != "" {
			outs = append(outs, o)
		}
	}
	for _, n := range numbers {
		if p := set.Parts[n]; p.JobID != s.ID {
			outs = append(outs, m.partDone(p.JobID, whole.Part, client != nil)...)
		}
	}
	job.set(func(j *Job) { j.Outputs, j.Part = outs, whole.Part })
	if err := m.deps.Store.DeleteFilmSet(set.ID); err != nil {
		m.log.Warn("film discs", "film", set.ID, "err", err)
	}
	if !asParts {
		for _, in := range inputs {
			_ = os.Remove(in)
		}
	}
	removeEmptyTree(partsDir(cfg, set.ID))
	return nil
}

// joinFiles writes the discs' files as one, next to them.
func (m *Manager) joinFiles(ctx context.Context, job *Job, set store.FilmSet, inputs []string, size int64) (string, error) {
	dir := partsDir(job.rt.cfg, set.ID)
	need := int64(float64(size) * 1.02)
	if free, _, err := diskSpace(dir); err == nil && free < need {
		return "", fmt.Errorf("joining needs %s free in the library folder, %s available", gb(need), gb(free))
	}
	out := filepath.Join(dir, "joined.mkv")
	var rate meter
	defer job.untrack("join")
	notes, err := postprocess.Join(ctx, inputs, out, filmName(set.Title, set.Year), job.rt.cfg.PostProcess.Timeout.D(), func(done, total int64) {
		job.track(&rate, "join", "film", done, total)
	})
	if err != nil {
		return "", err
	}
	for _, n := range notes {
		job.logf("joining: %s", n)
	}
	if len(notes) > 0 {
		job.warn("some tracks are incomplete after joining: " + strings.Join(notes, "; "))
	}
	return out, nil
}

// placeParts puts the discs' files next to each other under the names Plex
// and Jellyfin play as one film: "Film (2001) - part1.mkv". On a failure the
// ones moved go back.
func (m *Manager) placeParts(ctx context.Context, job *Job, set store.FilmSet, dest string) ([]Output, error) {
	cfg := job.rt.cfg
	ext := filepath.Ext(dest)
	base := strings.TrimSuffix(dest, ext)
	var outs []Output
	var moved [][2]string
	for i, n := range set.Numbers() {
		p := set.Parts[n]
		dst := fmt.Sprintf("%s - part%d%s", base, i+1, ext)
		_, err := os.Stat(dst)
		if err == nil && !cfg.Output.Overwrite {
			err = fmt.Errorf("%s already exists", dst)
		} else {
			_, err = moveFile(ctx, p.Path, dst, os.FileMode(cfg.Output.FileMode), nil)
		}
		if err != nil {
			for _, mv := range moved {
				_, _ = moveFile(context.WithoutCancel(ctx), mv[1], mv[0], os.FileMode(cfg.Output.FileMode), nil)
			}
			return nil, err
		}
		moved = append(moved, [2]string{p.Path, dst})
		outs = append(outs, Output{Path: dst, Size: p.Size, TitleID: mainPicks(job.Snapshot().Selection)[0].Title.ID, Duration: p.Duration})
	}
	return outs, nil
}

// partDone closes the record of an earlier disc once its film is whole: the
// film's file belongs to the last disc's job. Extras it left in staging are
// handed over (takeExtras) to be placed with the film.
func (m *Manager) partDone(jobID string, part *DiscPart, takeExtras bool) []Output {
	s, ok := m.Record(jobID)
	if !ok {
		return nil
	}
	var keep, extras []Output
	for _, o := range s.Outputs {
		switch {
		case o.Extra == "":
		case takeExtras:
			extras = append(extras, o)
		default:
			keep = append(keep, o)
		}
	}
	number := part.Number
	if s.Part != nil {
		number = s.Part.Number
	}
	s.Outputs, s.Warnings = keep, nil
	s.Part = &DiscPart{Number: number, Total: part.Total, State: partJoined}
	if err := m.deps.Store.AppendHistory(historyRecord(s)); err != nil {
		m.log.Warn("write history", "err", err)
	}
	m.refreshRecent(s)
	return extras
}

// FilmSetView is a film still waiting for discs, for the UI.
type FilmSetView struct {
	store.FilmSet
	Discs   []FilmDisc `json:"discs"`
	Missing []int      `json:"missing"`
	// Coming are the missing discs that are being ripped or copied.
	Coming  []int  `json:"coming,omitempty"`
	Joining bool   `json:"joining,omitempty"`
	Folder  string `json:"folder"`
	// InRadarr is Radarr's file of a film that could not be joined here.
	InRadarr *AppFile `json:"in_radarr,omitempty"`
}

// FilmDisc is one disc of a film: there (JobID set) or still to come.
type FilmDisc struct {
	Number int             `json:"number"`
	Part   *store.FilmPart `json:"part,omitempty"`
}

// FilmSets lists the films waiting for discs.
func (m *Manager) FilmSets() []FilmSetView {
	out := []FilmSetView{}
	for _, f := range m.deps.Store.FilmSets() {
		v := FilmSetView{FilmSet: f, Missing: f.Missing(), Folder: partsDir(m.Config(), f.ID)}
		if v.Missing == nil {
			v.Missing = []int{}
		}
		_, v.Coming, _ = m.filmDiscs(f.ID, "")
		m.mu.Lock()
		v.Joining = m.joining[f.ID]
		if file, ok := m.filmFiles[f.ID]; ok && f.Error != "" {
			v.InRadarr = &file
		}
		m.mu.Unlock()
		last := 0
		for _, list := range [][]int{f.Numbers(), v.Missing} {
			for _, n := range list {
				last = max(last, n)
			}
		}
		missing := map[int]bool{}
		for _, n := range v.Missing {
			missing[n] = true
		}
		for n := 1; n <= last; n++ {
			if p, ok := f.Parts[n]; ok {
				v.Discs = append(v.Discs, FilmDisc{Number: n, Part: &p})
			} else if missing[n] {
				v.Discs = append(v.Discs, FilmDisc{Number: n})
			}
		}
		out = append(out, v)
	}
	return out
}

// SetFilmDiscs says how many discs a film has. When they are all there, the
// film is put together.
func (m *Manager) SetFilmDiscs(id string, total int) error {
	set, ok := m.deps.Store.FilmSet(id)
	if !ok {
		return errors.New("set not found")
	}
	if total < 1 || total > maxDiscs {
		return fmt.Errorf("a movie can have 1 to %d discs", maxDiscs)
	}
	if total <= len(set.Parts) {
		return m.FinishFilmSet(id)
	}
	_, err := m.deps.Store.UpdateFilmSet(id, func(f *store.FilmSet) error { f.Total = total; return nil })
	return err
}

// ForgetFilmSet stops waiting for a film's discs. The files stay in staging.
func (m *Manager) ForgetFilmSet(id string) (string, error) {
	if _, ok := m.deps.Store.FilmSet(id); !ok {
		return "", errors.New("set not found")
	}
	if !m.claimJoin(id) {
		return "", errors.New("discs are being joined")
	}
	defer m.releaseJoin(id)
	return partsDir(m.Config(), id), m.deps.Store.DeleteFilmSet(id)
}

// FinishFilmSet makes a film of the discs that are there, in the background:
// joining can take a while. The outcome arrives like any job's.
func (m *Manager) FinishFilmSet(id string) error {
	set, ok := m.deps.Store.FilmSet(id)
	if !ok || len(set.Parts) == 0 {
		return errors.New("set not found")
	}
	m.mu.Lock()
	running, busy := m.runCtx != nil, m.joining[id]
	m.mu.Unlock()
	if !running {
		return errors.New("Media Ripper is not running")
	}
	if busy {
		return errors.New("discs are already being joined")
	}
	var last store.FilmPart
	for _, p := range set.Parts {
		if last.JobID == "" || p.At.After(last.At) {
			last = p
		}
	}
	job := m.recentJob(last.JobID)
	if job != nil && !job.Snapshot().Stage.Terminal() {
		return errors.New("last disc is still in progress")
	}
	if job == nil {
		s, ok := m.Record(last.JobID)
		if !ok {
			return errors.New("history of the last disc is missing, files are in " + partsDir(m.Config(), id))
		}
		job = new(Job)
		*job = s
		job.mu = &sync.Mutex{}
		m.remember(job)
	}
	set, err := m.deps.Store.UpdateFilmSet(id, func(f *store.FilmSet) error { f.Total, f.Error = len(f.Parts), ""; return nil })
	if err != nil {
		return err
	}
	before := job.Snapshot()
	if before.Part == nil {
		return errors.New("last disc is no longer part of this movie")
	}
	ctx, end, err := m.startImport()
	if err != nil {
		return err
	}
	job.set(func(j *Job) {
		j.rt, j.Ejected, j.Error, j.Warnings = m.rt.Load(), true, "", nil
		j.Stage, j.Message = StagePostProcess, "joining discs"
	})
	r := m.runnerOf(job) // it needs no drive, nor the one that shows it as its last disc
	if r != nil && !r.letGo(job) {
		r = nil
	}
	m.setFinishing(job, true)
	go func() {
		defer end()
		defer func() {
			m.setFinishing(job, false)
			if r != nil {
				r.keepLast(job)
			}
		}()
		if m.completeFilm(ctx, job, set) {
			m.recordJoined(job)
			m.importOrHold(ctx, job)
		} else {
			job.setStage(StageDone, "done")
		}
		// The time in between was spent waiting for a disc, not working.
		job.set(func(j *Job) { j.Elapsed = before.Elapsed })
		if err := m.deps.Store.AppendHistory(historyRecord(job.Snapshot())); err != nil {
			m.log.Warn("write history", "err", err)
		}
		if ctx.Err() == nil {
			job.rt.notifier.Send(context.WithoutCancel(ctx), m.doneEvent(job))
		}
	}()
	return nil
}

// recordJoined records a film joined without a drive before its import: after
// a crash in the middle, the next start finds the whole film to import.
func (m *Manager) recordJoined(job *Job) {
	s := job.Snapshot()
	if job.rt.arrFor(s.Identity) == nil || needsReview(s, job.rt) {
		return
	}
	s.Stage = StageDone
	for i := range s.Outputs {
		if s.Outputs[i].Extra == "" {
			s.Outputs[i].Import = importInterrupted
		}
	}
	if err := m.deps.Store.AppendHistory(historyRecord(s)); err != nil {
		m.log.Warn("write history", "err", err)
	}
}

// resumeFilmSets puts together the films whose discs were all there when the
// service stopped.
func (m *Manager) resumeFilmSets() {
	m.shortenOldErrors()
	for _, f := range m.deps.Store.FilmSets() {
		if f.Complete() && f.Error == "" {
			if err := m.FinishFilmSet(f.ID); err != nil {
				m.log.Warn("film discs", "film", f.ID, "err", err)
			}
		}
	}
}

// doneEvent announces a finished job, or a disc kept until the rest of its
// film is there.
func (m *Manager) doneEvent(job *Job) notify.Event {
	s := job.Snapshot()
	if m.importCutShort(s) {
		ev := m.event(job, "interrupted")
		ev.Summary = "⏸ Media Ripper is restarting. The import resumes automatically."
		return ev
	}
	typ := "done"
	switch {
	case s.Stage == StageReview:
		typ = "review"
	case s.Part.waiting():
		typ = "part"
	}
	ev := m.event(job, typ)
	ev.Elapsed, ev.Error, ev.ImportFailed, ev.InLibrary = s.Elapsed, strings.Join(s.Warnings, "; "), importFailed(s), onlyHeld(s)
	for _, o := range s.Outputs {
		ev.Outputs = append(ev.Outputs, o.Path)
	}
	if typ == "part" {
		var missing bool
		ev.Summary, missing = m.partLine(s)
		ev.NoneMissing = !missing
	}
	return ev
}

// partLine tells people what a film's disc is and which to put in next, if
// any is missing.
func (m *Manager) partLine(s Job) (line string, missing bool) {
	if !s.Part.open() || s.Identity == nil {
		return "", false
	}
	set, _, reading := m.filmDiscs(filmSetID(s.Identity), s.Fingerprint)
	set.Total = max(set.Total, s.Part.Total)
	set.Parts[s.Part.Number] = store.FilmPart{JobID: s.ID}
	line = fmt.Sprintf("Disc %d of %d.", s.Part.Number, set.Total)
	if next := set.Missing(); len(next) > 0 {
		return line + fmt.Sprintf(" Insert %s next.", discList(next)), true
	}
	if len(reading) > 0 {
		return line + fmt.Sprintf(" Ripping %s.", discList(reading)), false
	}
	return line + " All discs ripped.", false
}
