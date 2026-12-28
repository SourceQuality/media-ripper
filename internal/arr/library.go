package arr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// Movie is a film in Radarr's library.
type Movie struct {
	TMDBID        int    `json:"tmdbId"`
	Title         string `json:"title"`
	OriginalTitle string `json:"originalTitle"`
	Alternate     []struct {
		Title string `json:"title"`
	} `json:"alternateTitles"`
	Year          int  `json:"year"`
	SecondaryYear int  `json:"secondaryYear"`
	HasFile       bool `json:"hasFile"`
	File          struct {
		Size int64 `json:"size"`
		// SceneName and ReleaseGroup are known of files that came from a
		// download.
		SceneName    string `json:"sceneName"`
		ReleaseGroup string `json:"releaseGroup"`
		Quality      struct {
			Quality struct {
				Name       string `json:"name"`
				Source     string `json:"source"`
				Resolution int    `json:"resolution"`
			} `json:"quality"`
		} `json:"quality"`
	} `json:"movieFile"`
}

// Series is a show in Sonarr's library.
type Series struct {
	TVDBID    int    `json:"tvdbId"`
	TMDBID    int    `json:"tmdbId"`
	Title     string `json:"title"`
	Alternate []struct {
		Title string `json:"title"`
	} `json:"alternateTitles"`
	Year    int           `json:"year"`
	Seasons []SeasonFiles `json:"seasons"`
}

// SeasonFiles counts the episodes of a season.
type SeasonFiles struct {
	Number     int `json:"seasonNumber"`
	Statistics struct {
		// Files counts the episodes there is a file of, Total every
		// episode, wanted or not.
		Files int `json:"episodeFileCount"`
		Total int `json:"totalEpisodeCount"`
	} `json:"statistics"`
}

// Movies lists Radarr's whole library.
func (c *Client) Movies(ctx context.Context) ([]Movie, error) {
	if c.Kind != Radarr {
		return nil, errors.New("movies are Radarr's")
	}
	return listAll[Movie](ctx, c, "/movie", url.Values{"excludeLocalCovers": {"true"}})
}

// AllSeries lists Sonarr's whole library.
func (c *Client) AllSeries(ctx context.Context) ([]Series, error) {
	if c.Kind != Sonarr {
		return nil, errors.New("series are Sonarr's")
	}
	return listAll[Series](ctx, c, "/series", nil)
}

// listAll reads a list one item at a time. A library of a thousand films is
// well over ten megabytes of posters, ratings and overviews, of which only a
// few fields are kept.
func listAll[T any](ctx context.Context, c *Client, path string, q url.Values) ([]T, error) {
	resp, err := c.send(ctx, http.MethodGet, path, q, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	fail := func(err error) ([]T, error) { return nil, fmt.Errorf("%s: reading its library: %w", c.Kind, err) }
	dec := json.NewDecoder(resp.Body)
	if t, err := dec.Token(); err != nil {
		return fail(err)
	} else if t != json.Delim('[') {
		return fail(errors.New("it did not send a list"))
	}
	out := []T{}
	for dec.More() {
		var x T
		if err := dec.Decode(&x); err != nil {
			return fail(err)
		}
		out = append(out, x)
	}
	if _, err := dec.Token(); err != nil { // cut off before the end
		return fail(err)
	}
	return out, nil
}
