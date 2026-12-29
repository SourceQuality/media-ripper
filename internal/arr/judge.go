package arr

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
)

// InPlace is what the library has where a file would go.
type InPlace struct {
	Quality string // of the file to import
	Files   []File
	// Lacks are the episodes of the file to import that the library has no
	// file for, e.g. "S01E02" of a double episode.
	Lacks []string
}

// candidate is a file of the app's manual import preview, matched to the
// movie or episodes it would be imported as.
type candidate struct {
	name    string
	item    int            // the movie or series
	file    map[string]any // as the app takes it
	reasons []string       // what the app has against it
	judged  bool           // by the quality in file, not by the app's guess
	season  any
	eps     []Episode
	// other reports whether the library has another edition than this file's.
	other func(edition string) bool
}

var errNoMovie, errNoEpisode = errors.New("no matching movie"), errors.New("no matching series episode")

// candidateOf reads a file of the preview. item, when not 0, is the movie or
// series that it is known to be of: the app matches by the name in the file
// name, which another title can have too. errNoMovie and errNoEpisode say
// that there is no place for the file.
func (c *Client) candidateOf(ctx context.Context, p, quality map[string]any, item int) (*candidate, error) {
	path, _ := p["path"].(string)
	x := &candidate{name: baseName(path), reasons: rejections(p)}
	x.file = map[string]any{"path": path, "languages": p["languages"], "releaseGroup": p["releaseGroup"], "indexerFlags": p["indexerFlags"], "quality": p["quality"]}
	x.judged = quality == nil || qualityName(p["quality"]) == qualityName(quality)
	if quality != nil {
		x.file["quality"] = quality
	}
	if c.Kind == Radarr {
		movie, _ := p["movie"].(map[string]any)
		if x.item = int(num(movie["id"])); item != 0 && x.item != item {
			x.item, x.judged = item, false
		}
		if x.item == 0 {
			return nil, errNoMovie
		}
		x.file["movieId"] = x.item
		return x, nil
	}
	series, _ := p["series"].(map[string]any)
	x.item = int(num(series["id"]))
	list, _ := p["episodes"].([]any)
	for _, e := range list {
		if em, ok := e.(map[string]any); ok {
			x.eps = append(x.eps, Episode{ID: int(num(em["id"])), Season: int(num(em["seasonNumber"])), Number: int(num(em["episodeNumber"])), FileID: int(num(em["episodeFileId"]))})
		}
	}
	if x.item == 0 || len(x.eps) == 0 {
		return nil, errNoEpisode
	}
	if item != 0 && x.item != item {
		theirs, err := c.Episodes(ctx, item)
		if err != nil {
			return nil, err
		}
		for i, e := range x.eps {
			at := slices.IndexFunc(theirs, func(t Episode) bool { return t.Season == e.Season && t.Number == e.Number })
			if at < 0 {
				return nil, errNoEpisode
			}
			x.eps[i] = theirs[at]
		}
		x.item, x.judged = item, false
	}
	ids := make([]int, 0, len(x.eps))
	for _, e := range x.eps {
		ids = append(ids, e.ID)
	}
	x.file["seriesId"], x.file["episodeIds"], x.file["releaseType"], x.season = x.item, ids, p["releaseType"], p["seasonNumber"]
	return x, nil
}

// judge has the app check the files again by the quality they really have.
// Its preview went by the quality it guessed from the file name: a remux
// that does not say so in its name is a WEBDL to it, and turned down where
// the library has a remux or an encode of a Blu-ray.
func (c *Client) judge(ctx context.Context, list []*candidate) error {
	var ask []map[string]any
	for i, x := range list {
		if !x.judged {
			f := maps.Clone(x.file)
			f["id"] = i + 1
			if x.season != nil {
				f["seasonNumber"] = x.season
			}
			ask = append(ask, f)
		}
	}
	if len(ask) == 0 {
		return nil
	}
	var answer []map[string]any
	err := c.do(ctx, http.MethodPost, "/manualimport", nil, ask, &answer)
	switch statusOf(err) {
	case http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusInternalServerError:
		return nil // an app that cannot: place decides without it
	}
	if err != nil {
		return err
	}
	for _, p := range answer {
		path, _ := p["path"].(string)
		for _, x := range list {
			if x.file["path"] == path {
				x.reasons, x.judged = rejections(p), true
			}
		}
	}
	return nil
}

// aboutLibrary reports whether a reason only says that the library has a file
// already, which it may still take this one for.
func aboutLibrary(reason string) bool {
	reason = strings.ToLower(reason)
	return strings.Contains(reason, "upgrade for existing") || strings.Contains(reason, "filesize as existing")
}

// verdict is what to do with a candidate.
type verdict int

const (
	take   verdict = iota
	refuse         // the app has something against the file
	hold           // the library has a file that is as good: a person decides
)

// place decides on a candidate, given the files the library has in its place.
// The app itself would take a file of the same quality for the one it has,
// and delete that; here only a better one goes in without asking.
func (x *candidate) place(have []File, qualities []Quality, replace map[int]int64) verdict {
	library := len(x.reasons) > 0
	for _, r := range x.reasons {
		if !aboutLibrary(r) {
			return refuse
		}
	}
	if len(have) == 0 {
		if library {
			return refuse
		}
		return take
	}
	if !slices.ContainsFunc(have, func(f File) bool { size, ok := replace[f.ID]; return !ok || size != f.Size }) {
		return take
	}
	if x.other != nil && slices.ContainsFunc(have, func(f File) bool { return x.other(f.Edition) }) {
		return hold
	}
	weight := weightOf(qualities, qualityName(x.file["quality"]))
	better := weight > 0 && !slices.ContainsFunc(have, func(f File) bool {
		w := weightOf(qualities, f.Quality)
		return w <= 0 || w >= weight
	})
	if better && (!library || !x.judged) {
		return take
	}
	return hold
}

// inPlace returns the library's files that a candidate would take the place
// of. files keeps what was read of each movie and series.
func (c *Client) inPlace(ctx context.Context, x *candidate, files map[int][]File) ([]File, error) {
	if c.Kind == Sonarr && !slices.ContainsFunc(x.eps, func(e Episode) bool { return e.FileID > 0 }) {
		return nil, nil
	}
	if _, ok := files[x.item]; !ok {
		list, err := c.Files(ctx, x.item)
		if err != nil {
			return nil, err
		}
		files[x.item] = list
	}
	if c.Kind == Radarr {
		return files[x.item], nil
	}
	var out []File
	for _, f := range files[x.item] {
		if slices.ContainsFunc(x.eps, func(e Episode) bool { return e.FileID == f.ID }) {
			out = append(out, f)
		}
	}
	return out, nil
}

// lacks names the episodes of a candidate that the library has no file for.
func (x *candidate) lacks(have []File) []string {
	var out []string
	for _, e := range x.eps {
		if !slices.ContainsFunc(have, func(f File) bool { return f.ID == e.FileID }) {
			out = append(out, fmt.Sprintf("S%02dE%02d", e.Season, e.Number))
		}
	}
	return out
}

// Quality is a quality as the app defines it. The larger the weight the
// better.
type Quality struct {
	Name   string
	Weight int
	raw    map[string]any
}

// qualities lists the app's qualities.
func (c *Client) qualities(ctx context.Context) ([]Quality, error) {
	var defs []struct {
		Quality map[string]any `json:"quality"`
		Weight  int            `json:"weight"`
	}
	if err := c.do(ctx, http.MethodGet, "/qualitydefinition", nil, nil, &defs); err != nil {
		return nil, err
	}
	out := make([]Quality, 0, len(defs))
	for _, d := range defs {
		name, _ := d.Quality["name"].(string)
		out = append(out, Quality{Name: name, Weight: d.Weight, raw: d.Quality})
	}
	return out, nil
}

func weightOf(list []Quality, name string) int {
	for _, q := range list {
		if strings.EqualFold(q.Name, name) {
			return q.Weight
		}
	}
	return 0
}

// qualityByName returns the app's quality object for name, or nil to keep
// the app's own guess when name is empty or unknown to this app.
func qualityByName(list []Quality, name string) map[string]any {
	for _, q := range list {
		if name != "" && strings.EqualFold(q.Name, name) {
			return map[string]any{"quality": q.raw, "revision": map[string]any{"version": 1, "real": 0, "isRepack": false}}
		}
	}
	return nil
}

// qualityName is the name in a quality object of a file.
func qualityName(v any) string {
	q, _ := v.(map[string]any)
	q, _ = q["quality"].(map[string]any)
	name, _ := q["name"].(string)
	return name
}

// noneError says why none of the files went in.
func (c *Client) noneError(folder string, res ImportResult) error {
	if len(res.Rejected) == 0 {
		return fmt.Errorf("%s found no video files in %s", c.Kind, folder)
	}
	return fmt.Errorf("%s matched none of the files: %s", c.Kind, describeRejected(res.Rejected))
}
