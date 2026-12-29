// Package store persists job history and per-season episode progress as
// plain JSON files, so the state survives restarts and is easy to inspect or
// fix by hand.
package store

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Store is a small file-backed state store.
type Store struct {
	dir string
	mu  sync.Mutex

	series  map[string]SeriesProgress
	discs   map[string]DiscRecord
	reviews map[string]json.RawMessage
	matches map[string]DiscMatch
	sets    map[string]BoxSet
	pending map[string]time.Time // jobs whose import must run again
	films   map[string]FilmSet   // films spanning several discs, still incomplete
	picks   map[string]SheetPick // what a person said rows of their list are
	beta    BetaKeys
}

// BoxSet tracks which discs of one catalogued release have been ripped.
type BoxSet struct {
	Kind    string `json:"kind"` // movie | series
	Title   string `json:"title"`
	Year    int    `json:"year,omitempty"`
	Release string `json:"release"` // catalogue release slug
	// Ripped maps a disc's catalogue slug ("S01D03") to when it was done.
	Ripped    map[string]RippedDisc `json:"ripped"`
	UpdatedAt time.Time             `json:"updated_at"`
}

// RippedDisc is one disc of a box set that went through.
type RippedDisc struct {
	Index int       `json:"index"`
	Name  string    `json:"name"`
	JobID string    `json:"job_id"`
	At    time.Time `json:"at"`
}

// DiscMatch is what a person confirmed a disc to be. It is used instead of
// the label lookup the next time the same disc (by fingerprint) goes in.
type DiscMatch struct {
	Kind   string `json:"kind"` // movie | tv
	Title  string `json:"title"`
	Year   int    `json:"year,omitempty"`
	TMDBID int    `json:"tmdb_id,omitempty"`
	TVDBID int    `json:"tvdb_id,omitempty"`
	Season int    `json:"season,omitempty"`
	Disc   int    `json:"disc,omitempty"`
	// Episodes maps MakeMKV title ids to the episode each holds; titles
	// not listed were left out.
	Episodes map[int]int `json:"episodes,omitempty"`
	// Part and Parts: disc Part of a film on Parts discs.
	Part  int `json:"part,omitempty"`
	Parts int `json:"parts,omitempty"`
	// Labels is what a person labelled every title of the disc (extras,
	// trailers, cuts), kept as given.
	Labels json.RawMessage `json:"labels,omitempty"`
	// Editions are the cuts of a movie's titles, by title id, "" for one
	// without a name. nil: from before they were kept.
	Editions map[int]string `json:"editions,omitempty"`
	// Rerip: the correction needs titles that were not ripped, so the disc
	// is ripped again when it goes back in, though it was ripped before.
	Rerip       bool      `json:"rerip,omitempty"`
	ConfirmedAt time.Time `json:"confirmed_at"`
}

// SeriesProgress remembers where the next disc of a season starts.
type SeriesProgress struct {
	Series      string    `json:"series"`
	Title       string    `json:"title,omitempty"` // once no disc in the history has it
	Season      int       `json:"season"`
	NextEpisode int       `json:"next_episode"`
	LastDisc    int       `json:"last_disc,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
	// Ahead are the discs, by fingerprint, that NextEpisode already counts
	// though their files are not in the library yet. It is replaced, never
	// changed in place: copies share it.
	Ahead map[string]DiscAhead `json:"ahead,omitempty"`
}

// DiscAhead is what such a disc holds of its season.
type DiscAhead struct {
	From   int `json:"from"`   // its first episode
	Next   int `json:"next"`   // the one after its last
	Before int `json:"before"` // where the season went on without the disc
}

// DiscRecord notes that a fingerprint was already ripped.
type DiscRecord struct {
	Fingerprint string    `json:"fingerprint"`
	Label       string    `json:"label"`
	Title       string    `json:"title,omitempty"`
	RippedAt    time.Time `json:"ripped_at"`
	Outputs     []string  `json:"outputs,omitempty"`
}

// Open loads (or creates) the store in dir.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o775); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, series: map[string]SeriesProgress{}, discs: map[string]DiscRecord{}, reviews: map[string]json.RawMessage{}, matches: map[string]DiscMatch{}, sets: map[string]BoxSet{}, pending: map[string]time.Time{}, films: map[string]FilmSet{}, picks: map[string]SheetPick{}}
	if err := s.loadJSON("series.json", &s.series); err != nil {
		return nil, err
	}
	if err := s.loadJSON("discs.json", &s.discs); err != nil {
		return nil, err
	}
	if err := s.loadJSON("reviews.json", &s.reviews); err != nil {
		return nil, err
	}
	if err := s.loadJSON("matches.json", &s.matches); err != nil {
		return nil, err
	}
	if err := s.loadJSON("boxsets.json", &s.sets); err != nil {
		return nil, err
	}
	if err := s.loadJSON("pending-imports.json", &s.pending); err != nil {
		return nil, err
	}
	if err := s.loadJSON("filmsets.json", &s.films); err != nil {
		return nil, err
	}
	if err := s.loadJSON("sheet-picks.json", &s.picks); err != nil {
		return nil, err
	}
	if err := s.loadJSON("beta-keys.json", &s.beta); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) loadJSON(name string, dst any) error {
	data, err := os.ReadFile(filepath.Join(s.dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return fmt.Errorf("%s is corrupt: %w (move it aside to reset)", name, err)
	}
	return nil
}

func (s *Store) saveJSON(name string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(s.dir, name), data)
}

func atomicWrite(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// atomicWriteSynced also survives a power cut right after it: without the
// sync, some filesystems can then be left with an empty file.
func atomicWriteSynced(path string, data []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func seriesKey(series string, season int) string {
	return fmt.Sprintf("%s|s%02d", strings.ToLower(strings.TrimSpace(series)), season)
}

// NextEpisode returns the episode number the next disc should start from.
func (s *Store) NextEpisode(series string, season int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.series[seriesKey(series, season)]; ok && p.NextEpisode > 0 {
		return p.NextEpisode
	}
	return 1
}

// SetNextEpisode records where a season goes on, whatever was known before.
func (s *Store) SetNextEpisode(series string, season, next, disc int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.series[seriesKey(series, season)] = SeriesProgress{Series: series, Season: season, NextEpisode: next, LastDisc: disc, UpdatedAt: time.Now()}
	return s.saveJSON("series.json", s.series)
}

// Advance records where a season goes on, unless that is behind what is known.
func (s *Store) Advance(series string, season, next, disc int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := seriesKey(series, season)
	p := s.series[key]
	if next <= max(p.NextEpisode, 1) {
		return nil
	}
	p.Series, p.Season, p.NextEpisode, p.LastDisc, p.UpdatedAt = series, season, next, disc, time.Now()
	s.series[key] = p
	return s.saveJSON("series.json", s.series)
}

// Rewind has a season go on from an earlier episode, if it goes on from next
// now and counts no disc ahead.
func (s *Store) Rewind(series string, season, next, to, disc int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := seriesKey(series, season)
	p, ok := s.series[key]
	if !ok || p.NextEpisode != next || len(p.Ahead) > 0 {
		return nil
	}
	p.NextEpisode, p.LastDisc, p.UpdatedAt = to, disc, time.Now()
	s.series[key] = p
	return s.saveJSON("series.json", s.series)
}

// StartEpisode returns the episode number a disc starts from: its own when
// the season counts the disc ahead, else where the season goes on.
func (s *Store) StartEpisode(fp, series string, season int) int {
	s.mu.Lock()
	a := s.series[seriesKey(series, season)].Ahead[fp]
	s.mu.Unlock()
	if a.From > 0 {
		return a.From
	}
	return s.NextEpisode(series, season)
}

// CountAhead has the next disc of a season go on after this one, which holds
// the episodes from up to next, while its files are still being copied. If the
// disc was counted for another season, that one is put back. With onlyLater the
// season does not go back to where this disc ends.
func (s *Store) CountAhead(fp, series string, season, from, next, disc int, onlyLater bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := seriesKey(series, season)
	s.uncount(fp, key)
	p := s.series[key]
	a, again := p.Ahead[fp]
	if !again {
		a.Before = p.NextEpisode
	}
	if next > p.NextEpisode || again && p.NextEpisode == a.Next || !again && !onlyLater {
		p.NextEpisode, p.LastDisc = next, disc
	}
	ahead := without(p.Ahead, fp)
	if again {
		goesOnFrom(ahead, a.Next, next)
	}
	a.From, a.Next = from, next
	ahead[fp] = a
	p.Series, p.Season, p.Ahead, p.UpdatedAt = series, season, ahead, time.Now()
	s.series[key] = p
	return s.saveJSON("series.json", s.series)
}

// UncountAhead undoes CountAhead: the disc holds no episodes after all.
func (s *Store) UncountAhead(fp string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.uncount(fp, "") {
		return nil
	}
	return s.saveJSON("series.json", s.series)
}

// UncountLast is UncountAhead for a disc that no other was counted after. If
// one was, it keeps the numbers it has, and so does this disc.
func (s *Store) UncountLast(fp string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.series {
		if a, ok := p.Ahead[fp]; ok && p.NextEpisode != a.Next {
			return nil
		}
	}
	if !s.uncount(fp, "") {
		return nil
	}
	return s.saveJSON("series.json", s.series)
}

// CountedAhead reports whether a season counts a disc ahead.
func (s *Store) CountedAhead(fp string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.series {
		if _, ok := p.Ahead[fp]; ok {
			return true
		}
	}
	return false
}

// SettleAhead makes the count of a disc final: its files are in the library.
// It reports whether the disc was counted.
func (s *Store) SettleAhead(fp string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	found := false
	for k, p := range s.series {
		if _, ok := p.Ahead[fp]; ok {
			found, p.Ahead = true, without(p.Ahead, fp)
			s.series[k] = p
		}
	}
	if !found {
		return false, nil
	}
	return true, s.saveJSON("series.json", s.series)
}

// uncount takes a disc out of every season but keep, and has a season that
// went on after that disc go on where it did before. The caller holds s.mu.
func (s *Store) uncount(fp, keep string) bool {
	found := false
	for k, p := range s.series {
		a, ok := p.Ahead[fp]
		if !ok || k == keep {
			continue
		}
		found, p.Ahead = true, without(p.Ahead, fp)
		goesOnFrom(p.Ahead, a.Next, a.Before)
		if p.NextEpisode == a.Next {
			p.NextEpisode = max(a.Before, 1)
			for _, b := range p.Ahead { // another drive's disc can hold them too
				p.NextEpisode = max(p.NextEpisode, b.Next)
			}
			if a.Before == 0 && len(p.Ahead) == 0 { // known by this disc only
				delete(s.series, k)
				continue
			}
		}
		s.series[k] = p
	}
	return found
}

// goesOnFrom has the discs that were counted from the episode old on be
// counted from now on: the one before them ends elsewhere, or is not of the
// season.
func goesOnFrom(ahead map[string]DiscAhead, old, now int) {
	for k, b := range ahead {
		if b.Before == old {
			b.Before = now
			ahead[k] = b
		}
	}
}

func without(ahead map[string]DiscAhead, fp string) map[string]DiscAhead {
	out := map[string]DiscAhead{}
	for k, v := range ahead {
		if k != fp {
			out[k] = v
		}
	}
	return out
}

// NameSeries keeps the titles of shows, by series, with their progress.
func (s *Store) NameSeries(titles map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, p := range s.series {
		if title := titles[p.Series]; title != "" {
			p.Title = title
			s.series[k] = p
		}
	}
	return s.saveJSON("series.json", s.series)
}

// ResetSeries forgets progress for a season (or all seasons when season is 0).
func (s *Store) ResetSeries(series string, season int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, p := range s.series {
		if strings.EqualFold(p.Series, series) && (season == 0 || p.Season == season) {
			delete(s.series, k)
		}
	}
	return s.saveJSON("series.json", s.series)
}

// Series lists progress entries.
func (s *Store) Series() []SeriesProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SeriesProgress, 0, len(s.series))
	for _, p := range s.series {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out
}

// Disc returns the record for a fingerprint, if it was ripped before.
func (s *Store) Disc(fp string) (DiscRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.discs[fp]
	return r, ok
}

// MarkDisc records a successful rip.
func (s *Store) MarkDisc(r DiscRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.RippedAt.IsZero() {
		r.RippedAt = time.Now()
	}
	s.discs[r.Fingerprint] = r
	return s.saveJSON("discs.json", s.discs)
}

// ForgetDisc allows discs to be ripped again.
func (s *Store) ForgetDisc(fps ...string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, fp := range fps {
		delete(s.discs, fp)
	}
	return s.saveJSON("discs.json", s.discs)
}

// AppendHistory appends one record to history.jsonl.
func (s *Store) AppendHistory(v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(s.dir, "history.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(data, '\n'))
	return err
}

// History returns up to limit most recent raw history records, newest first.
func (s *Store) History(limit int) ([]json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.Open(filepath.Join(s.dir, "history.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var all []json.RawMessage
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || !json.Valid([]byte(line)) {
			continue
		}
		all = append(all, json.RawMessage(line))
	}
	for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
		all[i], all[j] = all[j], all[i]
	}
	// A job is recorded again when its import is retried; the newest
	// record is the one that counts.
	seen := map[string]bool{}
	out := all[:0]
	for _, raw := range all {
		var rec struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &rec) == nil && rec.ID != "" {
			if seen[rec.ID] {
				continue
			}
			seen[rec.ID] = true
		}
		out = append(out, raw)
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// UpdateHistory rewrites the newest record of each job for which change
// returns a new one (nil leaves it), and returns their ids. The record keeps
// its place in the history, and one that was removed does not come back.
// change must not use the store.
func (s *Store) UpdateHistory(change func(id string, newest json.RawMessage) any) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := filepath.Join(s.dir, "history.jsonl")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	lines := strings.SplitAfter(string(data), "\n")
	newest := map[string]int{}
	for i, line := range lines {
		var rec struct {
			ID string `json:"id"`
		}
		if json.Unmarshal([]byte(line), &rec) == nil && rec.ID != "" {
			newest[rec.ID] = i
		}
	}
	var changed []string
	for id, i := range newest {
		v := change(id, json.RawMessage(strings.TrimSpace(lines[i])))
		if v == nil {
			continue
		}
		rec, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		lines[i] = string(rec) + "\n"
		changed = append(changed, id)
	}
	if len(changed) == 0 {
		return nil, nil
	}
	if err := atomicWriteSynced(path, []byte(strings.Join(lines, ""))); err != nil {
		return nil, err
	}
	sort.Strings(changed)
	return changed, nil
}

// HistoryStamp changes whenever the history does, so a page can tell that it
// has to read it again.
func (s *Store) HistoryStamp() string {
	st, err := os.Stat(filepath.Join(s.dir, "history.jsonl"))
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d-%d", st.Size(), st.ModTime().UnixNano())
}

// RemoveHistory deletes every record of the jobs drop says yes to, going by
// each job's newest one, and returns their ids. A job that is being imported,
// waits for a review or holds a disc of an unfinished film is not offered: it
// is finished from its record.
func (s *Store) RemoveHistory(drop func(id string, newest json.RawMessage) bool) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := filepath.Join(s.dir, "history.jsonl")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	needed := s.unfinished()
	lines := bytes.SplitAfter(data, []byte("\n"))
	ids := make([]string, len(lines)) // "" for a line that is no record, which stays
	newest := map[string]json.RawMessage{}
	for i, line := range lines {
		var rec struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(line, &rec) == nil && rec.ID != "" {
			ids[i], newest[rec.ID] = rec.ID, json.RawMessage(bytes.TrimSpace(line))
		}
	}
	var gone []string
	for id, raw := range newest {
		if needed[id] || !drop(id, raw) {
			delete(newest, id)
			continue
		}
		gone = append(gone, id)
	}
	if len(gone) == 0 {
		return nil, nil
	}
	keep := make([]byte, 0, len(data))
	for i, line := range lines {
		if _, going := newest[ids[i]]; !going {
			keep = append(keep, line...)
		}
	}
	if err := atomicWriteSynced(path, keep); err != nil {
		return nil, err
	}
	s.unlinkBoxSets(newest)
	sort.Strings(gone)
	return gone, nil
}

// Unfinished are the jobs that RemoveHistory does not offer.
func (s *Store) Unfinished() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.unfinished()
}

func (s *Store) unfinished() map[string]bool {
	needed := map[string]bool{}
	for id := range s.pending {
		needed[id] = true
	}
	for id := range s.reviews {
		needed[id] = true
	}
	for _, f := range s.films {
		for _, p := range f.Parts {
			needed[p.JobID] = true
		}
	}
	return needed
}

// unlinkBoxSets keeps the discs of removed jobs in their box sets, without a
// link to a page that is gone.
func (s *Store) unlinkBoxSets(gone map[string]json.RawMessage) {
	changed := false
	for key, set := range s.sets {
		ripped := maps.Clone(set.Ripped) // BoxSets hands out the map itself
		cut := false
		for slug, d := range ripped {
			if _, ok := gone[d.JobID]; ok {
				d.JobID, cut = "", true
				ripped[slug] = d
			}
		}
		if cut {
			set.Ripped, changed = ripped, true
			s.sets[key] = set
		}
	}
	if changed {
		_ = s.saveJSON("boxsets.json", s.sets)
	}
}

// SetImportPending marks (or clears) a job whose Radarr/Sonarr import has
// to run again, because it was cut short by a restart.
func (s *Store) SetImportPending(id string, pending bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if pending {
		s.pending[id] = time.Now()
	} else if _, ok := s.pending[id]; ok {
		delete(s.pending, id)
	} else {
		return nil
	}
	return s.saveJSON("pending-imports.json", s.pending)
}

// PendingImports lists the jobs whose import has to run again, oldest
// first.
func (s *Store) PendingImports() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.pending))
	for id := range s.pending {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// SaveReview keeps a job that waits for a person to confirm its titles.
func (s *Store) SaveReview(id string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reviews[id] = data
	return s.saveJSON("reviews.json", s.reviews)
}

// Reviews returns the waiting jobs, oldest first.
func (s *Store) Reviews() []json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.reviews))
	for id := range s.reviews {
		ids = append(ids, id)
	}
	sort.Strings(ids) // job ids start with their timestamp
	out := make([]json.RawMessage, 0, len(ids))
	for _, id := range ids {
		out = append(out, s.reviews[id])
	}
	return out
}

// Review returns one waiting job.
func (s *Store) Review(id string) (json.RawMessage, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.reviews[id]
	return r, ok
}

// DeleteReview removes a job once it has been dealt with.
func (s *Store) DeleteReview(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.reviews, id)
	return s.saveJSON("reviews.json", s.reviews)
}

// SetDiscMatch remembers what a person confirmed a disc to be.
func (s *Store) SetDiscMatch(fp string, m DiscMatch) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m.ConfirmedAt.IsZero() {
		m.ConfirmedAt = time.Now()
	}
	s.matches[fp] = m
	return s.saveJSON("matches.json", s.matches)
}

// DiscMatch returns the confirmed match for a disc, if any.
func (s *Store) DiscMatch(fp string) (DiscMatch, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.matches[fp]
	return m, ok
}

// MarkBoxSetDisc records that a disc of a catalogued release was ripped.
func (s *Store) MarkBoxSetDisc(set BoxSet, slug string, d RippedDisc) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := strings.ToLower(set.Kind + "|" + set.Title + "|" + fmt.Sprint(set.Year) + "|" + set.Release)
	cur, ok := s.sets[key]
	if !ok {
		cur = set
		cur.Ripped = map[string]RippedDisc{}
	}
	cur.Ripped[slug] = d
	cur.UpdatedAt = time.Now()
	s.sets[key] = cur
	return s.saveJSON("boxsets.json", s.sets)
}

// BoxSets lists releases with ripped discs, most recently touched first.
func (s *Store) BoxSets() []BoxSet {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]BoxSet, 0, len(s.sets))
	for _, b := range s.sets {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out
}

// DiscInventory is what was read from a disc's filesystem, kept per job for
// the disc manifest (TheDiscDB contributions).
type DiscInventory struct {
	ContentHash string      `json:"content_hash"`
	Files       []FileEntry `json:"files"`
}

// FileEntry is one file on a disc.
type FileEntry struct {
	Path     string    `json:"path"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified,omitempty"`
}

// SaveInventory writes a job's disc inventory to manifests/<job>.json.
func (s *Store) SaveInventory(jobID string, inv DiscInventory) error {
	dir := filepath.Join(s.dir, "manifests")
	if err := os.MkdirAll(dir, 0o775); err != nil {
		return err
	}
	data, err := json.Marshal(inv)
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(dir, filepath.Base(jobID)+".json"), data)
}

// SaveScan keeps a job's disc scan (MakeMKV's titles, as JSON) in
// scans/<job>.json, so its titles can be chosen again after the disc is out.
func (s *Store) SaveScan(jobID string, data []byte) error {
	dir := filepath.Join(s.dir, "scans")
	if err := os.MkdirAll(dir, 0o775); err != nil {
		return err
	}
	return atomicWrite(filepath.Join(dir, filepath.Base(jobID)+".json"), data)
}

// Scan reads a job's disc scan.
func (s *Store) Scan(jobID string) ([]byte, error) {
	return os.ReadFile(filepath.Join(s.dir, "scans", filepath.Base(jobID)+".json"))
}

// Inventory reads a job's disc inventory.
func (s *Store) Inventory(jobID string) (DiscInventory, error) {
	var inv DiscInventory
	data, err := os.ReadFile(filepath.Join(s.dir, "manifests", filepath.Base(jobID)+".json"))
	if err != nil {
		return inv, err
	}
	return inv, json.Unmarshal(data, &inv)
}

// RemoveScan deletes a job's disc scan and disc inventory.
func (s *Store) RemoveScan(jobID string) {
	for _, dir := range []string{"scans", "manifests"} {
		_ = os.Remove(filepath.Join(s.dir, dir, filepath.Base(jobID)+".json"))
	}
}

// Secret returns a random key kept in the state folder, creating it on
// first use (mode 0600), e.g. the key that signs session cookies.
func (s *Store) Secret(name string, size int) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := filepath.Join(s.dir, filepath.Base(name))
	if data, err := os.ReadFile(path); err == nil && len(data) >= size {
		return data[:size], nil
	}
	key := make([]byte, size)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, key, 0o600); err != nil {
		return nil, err
	}
	return key, os.Rename(tmp, path)
}
