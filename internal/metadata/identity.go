package metadata

import (
	"context"
	"time"
)

// Episode is one TV episode of a season.
type Episode struct {
	Number  int           `json:"number"`
	Title   string        `json:"title"`
	Runtime time.Duration `json:"runtime,omitempty"`
	// Picture is the address of its official picture. It is looked up when
	// it is wanted, not saved with a disc.
	Picture string `json:"-"`
}

// Identity is what the pipeline learned about the disc.
type Identity struct {
	Kind           Kind          `json:"kind"`
	Title          string        `json:"title"`
	Year           int           `json:"year,omitempty"`
	TMDBID         int           `json:"tmdb_id,omitempty"`
	TVDBID         int           `json:"tvdb_id,omitempty"`
	Runtime        time.Duration `json:"runtime,omitempty"` // movie runtime
	Season         int           `json:"season,omitempty"`
	Disc           int           `json:"disc,omitempty"`
	Episodes       []Episode     `json:"episodes,omitempty"` // season episodes, in order
	EpisodeRuntime time.Duration `json:"episode_runtime,omitempty"`
	Confidence     float64       `json:"confidence"`
	Source         string        `json:"source"`
	Hint           Hint          `json:"hint"`
}

// Identified reports whether a lookup produced a usable title.
func (id *Identity) Identified() bool {
	return id != nil && id.Kind != KindUnknown && id.Title != ""
}

// Provider resolves a label hint into an Identity.
type Provider interface {
	Identify(ctx context.Context, hint Hint, discHints DiscHints) (*Identity, error)
}

// DiscHints are facts from the disc scan that help choose movie vs TV when the
// label is ambiguous.
type DiscHints struct {
	LongestTitle   time.Duration
	SimilarTitles  int // number of titles within 25% of the median mid-length title
	MedianDuration time.Duration
	// Feature is the length of the one title that can be a movie: at least
	// FeatureLength, and not the episodes played in a row. 0 when there is
	// none, or several of different lengths.
	Feature time.Duration
	// Titles are the lengths of the disc's titles, copies left out.
	Titles []time.Duration
	// Year is when the disc was made, by its files' dates; 0 if unknown.
	Year int
}

// FeatureLength is the least a movie takes in the hints.
const FeatureLength = 75 * time.Minute

// sameName is the least a name scores that is the label's own.
const sameName = 0.99

// tooNew says that something came out only after the disc was made. A label
// that names it, or its year, counts for more than the clock of whoever made
// the disc.
func (d DiscHints) tooNew(hint Hint, name float64, year int) bool {
	return d.Year > 0 && year > d.Year+1 && name < sameName && (hint.Year == 0 || abs(hint.Year-year) > 1)
}

// fitBonus is how much a movie as long as the disc's feature goes before
// others in the ranking. The name alone still makes the confidence.
const fitBonus = 0.3

// clearName is a name that no length outdoes.
const clearName = 0.9

// isFeature reports whether a movie is as long as the disc's feature.
func (d DiscHints) isFeature(runtime time.Duration) bool {
	return d.Feature > 0 && runtime > 0 && (d.Feature-runtime).Abs() <= 3*time.Minute
}

// canBeShow reports whether a disc can hold a show that only its name speaks
// for. With a feature on it, the label has to be that name or to say that it is
// a season, or the titles have to be as long as the show's episodes (0 when not
// known).
func (d DiscHints) canBeShow(hint Hint, name float64, episode time.Duration) bool {
	if d.Feature == 0 || hint.LooksTV || hint.Season > 0 || name >= sameName {
		return true
	}
	if episode <= 0 {
		return false
	}
	near := func(t, want time.Duration) bool { return (t - want).Abs() <= want*35/100 }
	n := 0
	for _, t := range d.Titles {
		if near(t, episode) {
			n++
		}
	}
	return n >= 2 || near(d.Feature, episode) || n == 1 && near(d.Feature, 2*episode) // a double-length pilot
}

// NoneProvider never identifies anything; the pipeline falls back to the
// unidentified strategy.
type NoneProvider struct{}

func (NoneProvider) Identify(_ context.Context, hint Hint, _ DiscHints) (*Identity, error) {
	return &Identity{Kind: KindUnknown, Hint: hint, Source: "none", Title: hint.Query, Year: hint.Year, Season: hint.Season, Disc: hint.Disc}, nil
}
