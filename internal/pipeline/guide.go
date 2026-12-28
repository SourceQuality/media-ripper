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
	guidesKept   = 50
	maxPicture   = 5 << 20
	pictureLimit = 20 * time.Second
)

// These say, for people, why there is nothing to compare with.
var (
	// ErrNoGuide: nothing that is set up knows the show.
	ErrNoGuide = errors.New("official episode pictures show up here once Sonarr has the show, or with a TMDB key in the settings")
	// ErrNoSeason: TMDB was asked, and does not have it.
	ErrNoSeason = errors.New("TMDB does not list this season")
)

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
	mu   sync.Mutex
	byID map[SeasonRef]keptGuide
}

type keptGuide struct {
	Guide
	until time.Time
}

func (c *guideCache) forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.byID = nil
}

// Guide looks up the episodes of a season.
func (m *Manager) Guide(ctx context.Context, ref SeasonRef) (Guide, error) {
	// Held while looking up: a page asks for all its pictures at once, and
	// one answer serves them all.
	m.guides.mu.Lock()
	defer m.guides.mu.Unlock()
	if g, ok := m.guides.byID[ref]; ok && time.Now().Before(g.until) {
		return g.Guide, nil
	}
	g, err := m.lookupGuide(ctx, ref)
	if err != nil {
		return Guide{}, err
	}
	if m.guides.byID == nil || len(m.guides.byID) >= guidesKept {
		m.guides.byID = map[SeasonRef]keptGuide{}
	}
	m.guides.byID[ref] = keptGuide{g, time.Now().Add(guideKept)}
	return g, nil
}

func (m *Manager) lookupGuide(ctx context.Context, ref SeasonRef) (Guide, error) {
	rt := m.rt.Load()
	cfg := rt.cfg.Metadata
	sonarr := Guide{Source: "Sonarr"}
	var sonarrErr, tmdbErr error
	if rt.sonarr != nil && ref.TVDBID > 0 {
		it, ok, err := rt.sonarr.InLibrary(ctx, arr.Item{TVDBID: ref.TVDBID})
		if err == nil && ok {
			var eps []arr.Episode
			eps, err = rt.sonarr.Season(ctx, it.ID, ref.Season)
			for _, e := range eps {
				sonarr.add(e.Number, e.Title, e.Runtime, e.Picture)
			}
		}
		if sonarrErr = err; sonarr.pictures() {
			return sonarr, nil
		}
	}
	if cfg.TMDBAPIKey != "" && (cfg.Provider == "auto" || cfg.Provider == "tmdb") {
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
			tmdbErr = ErrNoSeason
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
	}
	return Guide{}, ErrNoGuide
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
		return nil, "", fmt.Errorf("%s has no picture of episode %d", g.Source, episode)
	}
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
			return errors.New("the picture has moved to another site")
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
		return nil, "", errors.New("the picture is too large")
	}
	// By its contents, not by what the site calls it.
	switch kind = http.DetectContentType(img); kind {
	case "image/jpeg", "image/png", "image/webp":
		return img, kind, nil
	}
	return nil, "", fmt.Errorf("%s did not send a picture", req.URL.Host)
}
