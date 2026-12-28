package store

import (
	"maps"
	"time"
)

// SheetPick is which film or show a person said a row of their list is. It
// is kept here because the list itself is never written to.
type SheetPick struct {
	Kind  string `json:"kind"`         // movie | tv
	ID    int    `json:"id,omitempty"` // TMDB for a movie, TVDB for a show; 0: none in the library
	Title string `json:"title,omitempty"`
	Year  int    `json:"year,omitempty"`

	PickedAt time.Time `json:"picked_at"`
}

// SheetPicks returns every pick by row key.
func (s *Store) SheetPicks() map[string]SheetPick {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.picks)
}

// SetSheetPick remembers a pick; nil forgets it.
func (s *Store) SetSheetPick(key string, p *SheetPick) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p == nil {
		delete(s.picks, key)
	} else {
		s.picks[key] = *p
	}
	return s.saveJSON("sheet-picks.json", s.picks)
}
