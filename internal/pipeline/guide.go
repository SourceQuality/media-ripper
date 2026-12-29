package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sourcequality/media-ripper/internal/arr"
	"github.com/sourcequality/media-ripper/internal/metadata"
)

// The official pictures of a season's episodes, to hold next to the stills
// of a disc: they come from Sonarr when it has the show, else from TMDB.
// The pictures pass through here, so the browser needs no other site.

const (
	guideKept    = time.Hour
	guideFailed  = 20 * time.Second // before a source that failed is asked again
	guidesKept   = 50
	sonarrLimit  = 15 * time.Second // so that TMDB gets its turn
	guideLimit   = 45 * time.Second
	maxPicture   = 5 << 20
	pictureLimit = 20 * time.Second
)

// NoGuide says, for people, why there is nothing to compare a season with.
type NoGuide string

func (e NoGuide) Error() string { return string(e) }

const (
	errNoGuide NoGuide = "episode pictures need the show in Sonarr or a TMDB key"
	errNotTMDB NoGuide = "episode pictures need the show in Sonarr (TMDB is disabled)"
)

func errNoSeason(source string) NoGuide { return NoGuide("season not found on " + source) }

// SeasonRef names a season of a show by the ids its sources know it by.
type SeasonRef struct {
	TMDBID, TVDBID, Season int
}

// GuideEpisode is an episode as its source describes it.
type GuideEpisode struct {
	Number  int           `json:"number"`
	Title   string        `json:"title"`
	Runtime time.Duration `json:"runtime,omitempty"`
	Picture bool          `json:"picture"`
	url     string
}

// Guide lists a season's episodes.
type Guide struct {
	Source   string         `json:"source"` // Sonarr | TMDB
	Episodes []GuideEpisode `json:"episodes"`
}

type guideCache struct {
	mu    sync.Mutex // never held while a source is asked
	byRef map[SeasonRef]*guideEntry
}

// guideEntry is a lookup: under way until done is closed, then its result.
type guideEntry struct {
	done  chan struct{}
	guide Guide
	err   error
	until time.Time
}

// entry returns the lookup of a season, and whether it is a new one that
// the caller has to carry out.
func (c *guideCache) entry(ref SeasonRef) (e *guideEntry, fresh bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.byRef[ref]; e != nil {
		select {
		case <-e.done:
			if time.Now().Before(e.until) {
				return e, false
			}
		default:
			return e, false
		}
	}
	if c.byRef == nil || len(c.byRef) >= guidesKept {
		c.byRef = map[SeasonRef]*guideEntry{}
	}
	e = &guideEntry{done: make(chan struct{}), err: errors.New("lookup interrupted")}
	c.byRef[ref] = e
	return e, true
}

func (c *guideCache) forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.byRef = nil
}

// Guide looks up the episodes of a season. A page asks for all its pictures
// at once, and one lookup serves them all.
func (m *Manager) Guide(ctx context.Context, ref SeasonRef) (Guide, error) {
	e, fresh := m.guides.entry(ref)
	if fresh {
		defer close(e.done)
		// It goes on when this page leaves: others may wait for it.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), guideLimit)
		defer cancel()
		e.guide, e.err = m.lookupGuide(ctx, ref)
		e.until = time.Now().Add(guideKept)
		if e.err != nil {
			e.until = time.Now().Add(guideFailed)
		}
		return e.guide, e.err
	}
	select {
	case <-e.done:
		return e.guide, e.err
	case <-ctx.Done():
		return Guide{}, ctx.Err()
	}
}

func (m *Manager) lookupGuide(ctx context.Context, ref SeasonRef) (Guide, error) {
	rt := m.rt.Load()
	cfg := rt.cfg.Metadata
	sonarr := Guide{Source: "Sonarr"}
	var sonarrErr, tmdbErr error
	if rt.sonarr != nil && (ref.TVDBID > 0 || ref.TMDBID > 0) {
		ctx, cancel := context.WithTimeout(ctx, sonarrLimit)
		defer cancel()
		var it arr.Item
		var ok bool
		var err error
		if ref.TVDBID > 0 {
			it, ok, err = rt.sonarr.InLibrary(ctx, arr.Item{TVDBID: ref.TVDBID})
		} else {
			it, ok, err = rt.sonarr.SeriesByTMDB(ctx, ref.TMDBID)
		}
		if err == nil && ok {
			var eps []arr.Episode
			eps, err = rt.sonarr.Season(ctx, it.ID, ref.Season)
			for _, e := range eps {
				sonarr.add(e.Number, e.Title, e.Runtime, e.Picture)
			}
			if err == nil && len(eps) == 0 {
				err = errNoSeason("Sonarr")
			}
		}
		if sonarrErr = err; sonarr.pictures() {
			return sonarr, nil
		}
	}
	useTMDB := cfg.Provider == "auto" || cfg.Provider == "tmdb"
	if cfg.TMDBAPIKey != "" && useTMDB {
		t := metadata.NewTMDB(cfg.TMDBAPIKey, cfg.Language, cfg.Timeout.D())
		if m.deps.HTTPClient != nil {
			t.Client = m.deps.HTTPClient
		}
		tmdb := Guide{Source: "TMDB"}
		var eps []metadata.Episode
		eps, tmdbErr = t.Season(ctx, ref.TMDBID, ref.TVDBID, ref.Season)
		for _, e := range eps {
			tmdb.add(e.Number, e.Title, e.Runtime, e.Picture)
		}
		if tmdbErr == nil && len(eps) == 0 {
			tmdbErr = errNoSeason("TMDB")
		}
		if tmdb.pictures() || len(sonarr.Episodes) == 0 && len(tmdb.Episodes) > 0 {
			return tmdb, nil
		}
	}
	switch {
	case len(sonarr.Episodes) > 0:
		return sonarr, nil
	case sonarrErr != nil:
		return Guide{}, sonarrErr
	case tmdbErr != nil:
		return Guide{}, tmdbErr
	case cfg.TMDBAPIKey != "" && !useTMDB:
		return Guide{}, errNotTMDB
	}
	return Guide{}, errNoGuide
}

func (g *Guide) add(number int, title string, runtime time.Duration, picture string) {
	picture = pictureURL(picture)
	g.Episodes = append(g.Episodes, GuideEpisode{Number: number, Title: title, Runtime: runtime, Picture: picture != "", url: picture})
}

func (g *Guide) pictures() bool {
	return slices.ContainsFunc(g.Episodes, func(e GuideEpisode) bool { return e.Picture })
}

// pictureURL returns the https address of a picture on one of the two sites
// that hold them, or "".
func pictureURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Port() != "" {
		return ""
	}
	if h := strings.ToLower(u.Hostname()); h != "image.tmdb.org" && h != "thetvdb.com" && !strings.HasSuffix(h, ".thetvdb.com") {
		return ""
	}
	u.Scheme = "https"
	return u.String()
}

// EpisodePicture fetches the official picture of an episode.
func (m *Manager) EpisodePicture(ctx context.Context, ref SeasonRef, episode int) (img []byte, kind string, err error) {
	g, err := m.Guide(ctx, ref)
	if err != nil {
		return nil, "", err
	}
	address := ""
	for _, e := range g.Episodes {
		if e.Number == episode {
			address = e.url
		}
	}
	if address == "" {
		return nil, "", fmt.Errorf("no %s picture for episode %d", g.Source, episode)
	}
	return m.fetchPicture(ctx, address)
}

// fetchPicture downloads a picture from an address that pictureURL let
// through.
func (m *Manager) fetchPicture(ctx context.Context, address string) (img []byte, kind string, err error) {
	ctx, cancel := context.WithTimeout(ctx, pictureLimit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, "", err
	}
	var client http.Client
	if m.deps.HTTPClient != nil {
		client = *m.deps.HTTPClient
	}
	client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) > 3 || pictureURL(r.URL.String()) != r.URL.String() {
			return errors.New("picture redirected to another site")
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("%s answered %s", req.URL.Host, resp.Status)
	}
	img, err = io.ReadAll(io.LimitReader(resp.Body, maxPicture+1))
	if err != nil {
		return nil, "", err
	}
	if len(img) > maxPicture {
		return nil, "", errors.New("picture too large")
	}
	if kind = pictureKind(img); kind == "" {
		return nil, "", fmt.Errorf("no picture returned by %s", req.URL.Host)
	}
	return img, kind, nil
}

// pictureKind goes by what is in a file, not by what a site calls it: ""
// when it is no picture.
func pictureKind(img []byte) string {
	switch kind := http.DetectContentType(img); kind {
	case "image/jpeg", "image/png", "image/webp":
		return kind
	}
	return ""
}
