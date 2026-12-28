package store

import (
	"sort"
	"time"
)

// FilmSet is a film that spans several discs. Each disc's half is kept in
// staging until every disc is there; then they become one film.
type FilmSet struct {
	ID     string `json:"id"` // "tmdb-120", or made from the title and year
	Title  string `json:"title"`
	Year   int    `json:"year,omitempty"`
	TMDBID int    `json:"tmdb_id,omitempty"`
	// Runtime is the whole film's, when known.
	Runtime time.Duration `json:"runtime,omitempty"`
	// Total is how many discs the film is expected to have.
	Total     int              `json:"total"`
	Parts     map[int]FilmPart `json:"parts"` // by disc number
	CreatedAt time.Time        `json:"created_at"`
	UpdatedAt time.Time        `json:"updated_at"`
	// Error is why the discs could not be put together, when that failed.
	Error string `json:"error,omitempty"`
}

// FilmPart is one disc's share of the film.
type FilmPart struct {
	JobID       string        `json:"job_id"`
	Fingerprint string        `json:"fingerprint,omitempty"`
	Label       string        `json:"label,omitempty"`
	Path        string        `json:"path"`
	Size        int64         `json:"size"`
	Duration    time.Duration `json:"duration"`
	At          time.Time     `json:"at"`
}

// Complete reports whether every expected disc is there.
func (f FilmSet) Complete() bool { return len(f.Parts) >= f.Total }

// Numbers lists the disc numbers that are there, in order.
func (f FilmSet) Numbers() []int {
	out := make([]int, 0, len(f.Parts))
	for n := range f.Parts {
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}

// Missing lists the disc numbers still to come.
func (f FilmSet) Missing() []int {
	var out []int
	for n := 1; len(out)+len(f.Parts) < f.Total; n++ {
		if _, ok := f.Parts[n]; !ok {
			out = append(out, n)
		}
	}
	return out
}

func (f FilmSet) clone() FilmSet {
	parts := make(map[int]FilmPart, len(f.Parts))
	for n, p := range f.Parts {
		parts[n] = p
	}
	f.Parts = parts
	return f
}

// FilmSet returns one film's discs.
func (s *Store) FilmSet(id string) (FilmSet, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.films[id]
	return f.clone(), ok
}

// FilmSets lists the films still waiting for discs, most recent first.
func (s *Store) FilmSets() []FilmSet {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]FilmSet, 0, len(s.films))
	for _, f := range s.films {
		out = append(out, f.clone())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out
}

// UpdateFilmSet changes a film's record in one step and returns the result.
// fn gets a zero FilmSet (with its ID) when there is none yet; an error from
// fn changes nothing.
func (s *Store) UpdateFilmSet(id string, fn func(f *FilmSet) error) (FilmSet, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.films[id]
	f = f.clone()
	if !ok {
		f.ID, f.CreatedAt = id, time.Now()
	}
	if err := fn(&f); err != nil {
		return FilmSet{}, err
	}
	f.UpdatedAt = time.Now()
	s.films[id] = f
	return f.clone(), s.saveJSON("filmsets.json", s.films)
}

// DeleteFilmSet forgets a film's discs; the files are not touched.
func (s *Store) DeleteFilmSet(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.films[id]; !ok {
		return nil
	}
	delete(s.films, id)
	return s.saveJSON("filmsets.json", s.films)
}

// DropFilmPart takes a job's disc out of every film but keep; a film left
// with no discs goes too.
func (s *Store) DropFilmPart(jobID, keep string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for id, f := range s.films {
		if id == keep {
			continue
		}
		f = f.clone()
		for n, p := range f.Parts {
			if p.JobID == jobID {
				delete(f.Parts, n)
				changed = true
			}
		}
		if len(f.Parts) == 0 {
			delete(s.films, id)
		} else {
			s.films[id] = f
		}
	}
	if !changed {
		return nil
	}
	return s.saveJSON("filmsets.json", s.films)
}
