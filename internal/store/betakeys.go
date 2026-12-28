package store

import "maps"

// BetaKeys is what is known about MakeMKV's beta keys. The forum only shows
// the current one, so the last day of the one before is remembered here.
// Keys are named by a hash.
type BetaKeys struct {
	Latest string            `json:"latest,omitempty"` // the one the forum shows
	Until  map[string]string `json:"until,omitempty"`  // each key's last day, "2027-01-31"
	// Old are keys the forum had already replaced when it was first read, so
	// that their last day is not known.
	Old  map[string]bool   `json:"old,omitempty"`
	Told map[string]string `json:"told,omitempty"` // the last notice sent about each key
}

// BetaKeys returns what is known about MakeMKV's beta keys.
func (s *Store) BetaKeys() BetaKeys {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.beta.clone()
}

// SaveBetaKeys replaces it.
func (s *Store) SaveBetaKeys(b BetaKeys) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.beta = b.clone()
	return s.saveJSON("beta-keys.json", s.beta)
}

func (b BetaKeys) clone() BetaKeys {
	b.Until, b.Old, b.Told = maps.Clone(b.Until), maps.Clone(b.Old), maps.Clone(b.Told)
	if b.Until == nil {
		b.Until = map[string]string{}
	}
	if b.Old == nil {
		b.Old = map[string]bool{}
	}
	if b.Told == nil {
		b.Told = map[string]string{}
	}
	return b
}
