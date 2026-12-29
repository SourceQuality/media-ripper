// Package arr talks to Radarr and Sonarr: lookups for identification, and
// the import handoff after a rip is delivered.
package arr

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sourcequality/media-ripper/internal/config"
)

// Kind distinguishes the two apps; they share most of the API shape.
type Kind string

const (
	Radarr Kind = "radarr"
	Sonarr Kind = "sonarr"
)

// Client is one Radarr or Sonarr instance.
type Client struct {
	Kind Kind
	Cfg  config.ArrApp
	HTTP *http.Client
	// WriteTimeout bounds requests that change something (adding a title,
	// starting an import) or have the app read video files (previewing an
	// import), which a busy app can take minutes over. Other reads keep
	// HTTP's shorter timeout, so a dead app is noticed quickly.
	WriteTimeout time.Duration
	Logger       *slog.Logger
	// Poll is how often a running command is re-checked (default 3s).
	Poll time.Duration
	// Patience is how long the app may be out of reach during an import,
	// as while it restarts, before the import is given up (default 5m).
	Patience time.Duration
}

// apiError is an answer other than a success.
type apiError struct {
	Status int
	msg    string
}

func (e *apiError) Error() string { return e.msg }

func statusOf(err error) int {
	var a *apiError
	if errors.As(err, &a) {
		return a.Status
	}
	return 0
}

// New builds a client; nil when the app is not configured.
func New(kind Kind, cfg config.ArrApp, timeout time.Duration, log *slog.Logger) *Client {
	if !cfg.Configured() {
		return nil
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &Client{Kind: kind, Cfg: cfg, HTTP: &http.Client{Timeout: timeout}, WriteTimeout: max(timeout, 5*time.Minute), Logger: log}
}

// send makes a request and returns the answer once it is a success. The
// caller closes its body.
func (c *Client) send(ctx context.Context, method, path string, q url.Values, body any) (*http.Response, error) {
	u := strings.TrimRight(c.Cfg.URL, "/") + "/api/v3" + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Api-Key", c.Cfg.APIKey)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := c.HTTP
	// Previewing an import has the app open every file in the folder.
	if (method != http.MethodGet || path == "/manualimport") && c.WriteTimeout > client.Timeout && client.Timeout > 0 {
		slow := *client
		slow.Timeout = c.WriteTimeout
		client = &slow
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", c.Kind, err)
	}
	if resp.StatusCode < 300 {
		return resp, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, &apiError{resp.StatusCode, fmt.Sprintf("%s: invalid api key", c.Kind)}
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	msg := strings.TrimSpace(string(data))
	if len(msg) > 300 {
		msg = msg[:300]
	}
	return nil, &apiError{resp.StatusCode, fmt.Sprintf("%s: %s %s: http %d: %s", c.Kind, method, path, resp.StatusCode, msg)}
}

func (c *Client) do(ctx context.Context, method, path string, q url.Values, body any, out any) error {
	resp, err := c.send(ctx, method, path, q, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

// Item is a movie (Radarr) or series (Sonarr) as the app describes it. The
// raw object is kept so an add can send it back unchanged plus our fields.
type Item struct {
	ID      int // 0 when not in the library
	TMDBID  int
	TVDBID  int
	Title   string
	Year    int
	Runtime time.Duration
	Seasons []Season
	Path    string
	// Monitored: the app looks for (better) releases of it.
	Monitored bool
	raw       map[string]any
}

// Pictures returns the addresses of an item's poster and wide picture on the
// site they came from, "" for what it has not.
func (it Item) Pictures() (poster, wide string) {
	list, _ := it.raw["images"].([]any)
	for _, x := range list {
		img, _ := x.(map[string]any)
		address, _ := img["remoteUrl"].(string)
		switch img["coverType"] {
		case "poster":
			poster = address
		case "fanart":
			wide = address
		}
	}
	return poster, wide
}

// Season is a season summary from a Sonarr lookup.
type Season struct {
	Number       int
	EpisodeCount int
}

// Episode is a Sonarr episode of a series in the library.
type Episode struct {
	ID      int
	Season  int
	Number  int
	FileID  int // of its File, 0 without one
	Title   string
	Runtime time.Duration
	// Picture is the address of its official picture. Only Season has it.
	Picture string
}

func parseItem(raw map[string]any) Item {
	it := Item{raw: raw}
	it.ID = int(num(raw["id"]))
	it.TMDBID = int(num(raw["tmdbId"]))
	it.TVDBID = int(num(raw["tvdbId"]))
	it.Title, _ = raw["title"].(string)
	it.Year = int(num(raw["year"]))
	it.Runtime = time.Duration(num(raw["runtime"])) * time.Minute
	it.Path, _ = raw["path"].(string)
	it.Monitored, _ = raw["monitored"].(bool)
	if seasons, ok := raw["seasons"].([]any); ok {
		for _, s := range seasons {
			sm, _ := s.(map[string]any)
			sn := Season{Number: int(num(sm["seasonNumber"]))}
			if st, ok := sm["statistics"].(map[string]any); ok {
				sn.EpisodeCount = int(num(st["totalEpisodeCount"]))
			}
			it.Seasons = append(it.Seasons, sn)
		}
	}
	return it
}

func num(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case json.Number:
		f, _ := n.Float64()
		return f
	}
	return 0
}

// Lookup searches the app's metadata source (TMDB for Radarr, TVDB/Skyhook
// for Sonarr). Results are in the app's relevance order.
func (c *Client) Lookup(ctx context.Context, term string) ([]Item, error) {
	path := "/movie/lookup"
	if c.Kind == Sonarr {
		path = "/series/lookup"
	}
	var raw []map[string]any
	if err := c.do(ctx, http.MethodGet, path, url.Values{"term": {term}}, nil, &raw); err != nil {
		return nil, err
	}
	out := make([]Item, 0, len(raw))
	for _, r := range raw {
		out = append(out, parseItem(r))
	}
	return out, nil
}

// InLibrary finds the item by TMDB (Radarr) or TVDB (Sonarr) id.
func (c *Client) InLibrary(ctx context.Context, it Item) (Item, bool, error) {
	path, q := "/movie", url.Values{"tmdbId": {strconv.Itoa(it.TMDBID)}}
	if c.Kind == Sonarr {
		path, q = "/series", url.Values{"tvdbId": {strconv.Itoa(it.TVDBID)}}
	}
	var raw []map[string]any
	if err := c.do(ctx, http.MethodGet, path, q, nil, &raw); err != nil {
		return Item{}, false, err
	}
	for _, r := range raw {
		p := parseItem(r)
		if (c.Kind == Radarr && p.TMDBID == it.TMDBID) || (c.Kind == Sonarr && p.TVDBID == it.TVDBID) {
			return p, true, nil
		}
	}
	return Item{}, false, nil
}

// SeriesByTMDB finds a series in Sonarr by its TMDB id. Sonarr filters by
// the TVDB id only, so this reads the whole list.
func (c *Client) SeriesByTMDB(ctx context.Context, id int) (Item, bool, error) {
	var raw []map[string]any
	if err := c.do(ctx, http.MethodGet, "/series", nil, nil, &raw); err != nil {
		return Item{}, false, err
	}
	for _, r := range raw {
		if it := parseItem(r); id > 0 && it.TMDBID == id {
			return it, true, nil
		}
	}
	return Item{}, false, nil
}

// Add puts a looked-up item into the library using the configured root
// folder and quality profile, unmonitored unless configured otherwise.
func (c *Client) Add(ctx context.Context, it Item) (Item, error) {
	if it.raw == nil {
		return Item{}, errors.New("add needs a lookup result")
	}
	profile, err := c.qualityProfileID(ctx)
	if err != nil {
		return Item{}, err
	}
	body := map[string]any{}
	for k, v := range it.raw {
		body[k] = v
	}
	delete(body, "id")
	body["qualityProfileId"] = profile
	body["rootFolderPath"] = c.Cfg.RootFolder
	body["monitored"] = c.Cfg.Monitored
	path := "/movie"
	if c.Kind == Radarr {
		body["addOptions"] = map[string]any{"searchForMovie": false}
	} else {
		path = "/series"
		body["seasonFolder"] = true
		body["addOptions"] = map[string]any{"searchForMissingEpisodes": false}
		if seasons, ok := body["seasons"].([]any); ok {
			for _, s := range seasons {
				if sm, ok := s.(map[string]any); ok {
					sm["monitored"] = c.Cfg.Monitored
				}
			}
		}
	}
	var raw map[string]any
	if err := c.do(ctx, http.MethodPost, path, nil, body, &raw); err != nil {
		return Item{}, err
	}
	return parseItem(raw), nil
}

func (c *Client) qualityProfileID(ctx context.Context) (int, error) {
	var profiles []struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	if err := c.do(ctx, http.MethodGet, "/qualityprofile", nil, nil, &profiles); err != nil {
		return 0, err
	}
	if len(profiles) == 0 {
		return 0, fmt.Errorf("%s has no quality profiles", c.Kind)
	}
	want := strings.TrimSpace(c.Cfg.QualityProfile)
	if want == "" {
		return profiles[0].ID, nil
	}
	for _, p := range profiles {
		if strings.EqualFold(p.Name, want) || strconv.Itoa(p.ID) == want {
			return p.ID, nil
		}
	}
	return 0, fmt.Errorf("%s: quality profile %q not found", c.Kind, want)
}

// WaitReady waits after Add until Sonarr has loaded the new series'
// episodes. Sonarr fills them in with a background refresh; an import
// started before that matches nothing and still reports "completed".
// Radarr knows a movie as soon as it is added, but lists the files that its
// folder has already only after such a refresh.
func (c *Client) WaitReady(ctx context.Context, it Item, wait time.Duration) error {
	if it.ID == 0 {
		return nil
	}
	poll := c.Poll
	if poll <= 0 {
		poll = 3 * time.Second
	}
	deadline := time.Now().Add(wait)
	for {
		if c.Kind == Radarr {
			// Without an answer the import goes on, as it always did.
			if busy, err := c.refreshing(ctx, it.ID); err != nil || !busy || time.Now().After(deadline) {
				return ctx.Err()
			}
		} else if eps, err := c.Episodes(ctx, it.ID); err != nil {
			return err
		} else if len(eps) > 0 {
			return nil
		} else if time.Now().After(deadline) {
			return fmt.Errorf("sonarr had not loaded the episodes of %s after %s", it.Title, wait)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
}

// refreshing reports whether Radarr is reading a movie's data and folder.
func (c *Client) refreshing(ctx context.Context, movieID int) (bool, error) {
	list, err := c.commands(ctx)
	return slices.ContainsFunc(list, func(q appCommand) bool {
		var body struct {
			MovieIDs []int `json:"movieIds"`
		}
		return q.Name == "RefreshMovie" && q.pending() && json.Unmarshal(q.Body, &body) == nil && slices.Contains(body.MovieIDs, movieID)
	}), err
}

// Episodes lists a library series' episodes (Sonarr only).
func (c *Client) Episodes(ctx context.Context, seriesID int) ([]Episode, error) {
	return c.episodes(ctx, url.Values{"seriesId": {strconv.Itoa(seriesID)}})
}

// Season lists one season of a library series, with its official pictures
// (Sonarr only).
func (c *Client) Season(ctx context.Context, seriesID, season int) ([]Episode, error) {
	eps, err := c.episodes(ctx, url.Values{"seriesId": {strconv.Itoa(seriesID)}, "seasonNumber": {strconv.Itoa(season)}, "includeImages": {"true"}})
	out := eps[:0]
	for _, e := range eps {
		if e.Season == season {
			out = append(out, e)
		}
	}
	return out, err
}

func (c *Client) episodes(ctx context.Context, q url.Values) ([]Episode, error) {
	if c.Kind != Sonarr {
		return nil, nil
	}
	var raw []struct {
		ID            int    `json:"id"`
		SeasonNumber  int    `json:"seasonNumber"`
		EpisodeNumber int    `json:"episodeNumber"`
		EpisodeFileID int    `json:"episodeFileId"`
		Title         string `json:"title"`
		Runtime       int    `json:"runtime"`
		Images        []struct {
			CoverType string `json:"coverType"`
			URL       string `json:"url"`
			RemoteURL string `json:"remoteUrl"`
		} `json:"images"`
	}
	if err := c.do(ctx, http.MethodGet, "/episode", q, nil, &raw); err != nil {
		return nil, err
	}
	out := make([]Episode, 0, len(raw))
	for _, e := range raw {
		ep := Episode{ID: e.ID, Season: e.SeasonNumber, Number: e.EpisodeNumber, FileID: e.EpisodeFileID, Title: e.Title, Runtime: time.Duration(e.Runtime) * time.Minute}
		for _, img := range e.Images {
			if strings.EqualFold(img.CoverType, "screenshot") {
				ep.Picture = img.RemoteURL
				if ep.Picture == "" { // Sonarr 3
					ep.Picture = img.URL
				}
			}
		}
		out = append(out, ep)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Season != out[j].Season {
			return out[i].Season < out[j].Season
		}
		return out[i].Number < out[j].Number
	})
	return out, nil
}

// RemotePath translates a local path to how the app sees it, using the
// longest matching path_map prefix.
func (c *Client) RemotePath(local string) string {
	best := ""
	for from := range c.Cfg.PathMap {
		f := strings.TrimRight(from, "/")
		if (local == f || strings.HasPrefix(local, f+"/")) && len(f) > len(best) {
			best = f
		}
	}
	if best == "" {
		return local
	}
	to := strings.TrimRight(c.Cfg.PathMap[best], "/")
	if to == "" {
		to = c.Cfg.PathMap[best]
	}
	rest := strings.TrimPrefix(local, best)
	if !strings.HasPrefix(to, "/") && strings.Contains(to, "\\") {
		// Windows-side app: join with backslashes.
		return to + strings.ReplaceAll(rest, "/", "\\")
	}
	return to + rest
}

// LocalPath turns a path as the app sees it back into this machine's
// view, undoing the path map (the longest mapped prefix wins).
func (c *Client) LocalPath(remote string) string {
	norm := strings.ReplaceAll(remote, "\\", "/")
	best, bestTo := "", ""
	for from, to := range c.Cfg.PathMap {
		t := strings.TrimRight(strings.ReplaceAll(to, "\\", "/"), "/")
		if t != "" && (norm == t || strings.HasPrefix(norm, t+"/")) && len(t) > len(bestTo) {
			best, bestTo = strings.TrimRight(from, "/"), t
		}
	}
	if bestTo == "" {
		return remote
	}
	return best + strings.TrimPrefix(norm, bestTo)
}

// Nearby are the places on this machine where a folder of the app that no
// path_map entry covers may be: next to those that one does cover.
func (c *Client) Nearby(remote string) []string {
	remote = strings.ReplaceAll(remote, "\\", "/")
	var out []string
	for _, from := range slices.Sorted(maps.Keys(c.Cfg.PathMap)) {
		to := path.Clean(strings.ReplaceAll(c.Cfg.PathMap[from], "\\", "/"))
		from = path.Clean(from)
		for path.Base(from) == path.Base(to) && len(path.Dir(from)) > 1 && path.Dir(to) != "." {
			from, to = path.Dir(from), path.Dir(to)
			if rest, ok := strings.CutPrefix(remote, strings.TrimRight(to, "/")+"/"); ok && !slices.Contains(out, path.Join(from, rest)) {
				out = append(out, path.Join(from, rest))
			}
		}
	}
	return out
}

// Root is the library folder that an item's own folder is in, as the app sees
// it, "" when that is not known.
func (it Item) Root() string {
	if root, _ := it.raw["rootFolderPath"].(string); root != "" {
		return strings.TrimRight(root, `/\`)
	}
	return ParentOf(it.Path)
}

// ParentOf is the folder that a path of the app is in, "" for none.
func ParentOf(remote string) string {
	remote = strings.TrimRight(remote, `/\`)
	return remote[:max(strings.LastIndexAny(remote, `/\`), 0)]
}

// ImportOptions tunes Import.
type ImportOptions struct {
	// Wait bounds how long the app may work on the import, not counting the
	// time it waits its turn (default 10m). An import that takes longer ends
	// with ErrStillRunning.
	Wait time.Duration
	// Files, when set, are the only files to import, by path as this machine
	// sees them. Other files in the folder are another disc's.
	Files []string
	// Quality names the quality to judge the files by and to record, e.g.
	// "Bluray-1080p Remux". The app would otherwise guess from the file name,
	// which carries no source ("HDTV-1080p" for a Blu-ray remux). Unknown
	// names keep the guess. Qualities are those of single files, by name.
	Quality   string
	Qualities map[string]string
	// Item is the movie or series the files are of, by its id in the app; 0
	// takes the one that the app finds by the file name.
	Item int
	// Replace are the library's files, by id and size, that a person gave up
	// for the new ones. Any other file only goes for one of a better quality.
	Replace map[int]int64
	// OtherEdition reports whether a file, by name, is of another edition of
	// the movie than one in the library, which it then only replaces when that
	// one was given up.
	OtherEdition func(name, library string) bool
}

// ImportResult says what the app was given and why it left the rest.
type ImportResult struct {
	Imported int                 // files sent to the app
	Rejected map[string][]string // file name -> reasons
	ItemID   int                 // the series or movie they were matched to
	// Held are the files not sent because the library has one as good, by
	// name, and Replaced what the library gave up for the ones sent.
	Held     map[string]InPlace
	Replaced map[string][]File
}

// Import has the app import the files under dir. It asks the app to
// preview the folder (its manual import matching), then imports exactly
// the matched files with a ManualImport command, less those that the library
// has as good a file for. The folder scan
// (DownloadedEpisodesScan) was tried first and, on Sonarr 4, reported
// "Failed to import" for files the preview matched cleanly, with no
// reason logged at the default level.
//
// The app always copies: a move needs it to delete from staging, which it
// often cannot (another user, another machine), and then it rolls the
// import back while still reporting success. The caller checks what the
// app kept (Holds) and tidies staging itself.
func (c *Client) Import(ctx context.Context, dir string, opts ImportOptions) (ImportResult, error) {
	res := ImportResult{Rejected: map[string][]string{}, Held: map[string]InPlace{}, Replaced: map[string][]File{}}
	var preview []map[string]any
	q := url.Values{"folder": {c.RemotePath(filepath.ToSlash(dir))}, "filterExistingFiles": {"true"}}
	if err := c.do(ctx, http.MethodGet, "/manualimport", q, nil, &preview); err != nil {
		return res, err
	}
	qualities, err := c.qualities(ctx)
	if err != nil {
		return res, err
	}
	ours := map[string]bool{}
	for _, f := range opts.Files {
		ours[filepath.Base(f)] = true
	}
	var list []*candidate
	for _, p := range preview {
		path, _ := p["path"].(string)
		name := baseName(path)
		if len(ours) > 0 && !ours[name] {
			continue
		}
		x, err := c.candidateOf(ctx, p, qualityByName(qualities, cmp.Or(opts.Qualities[name], opts.Quality)), opts.Item)
		if err != nil && !errors.Is(err, errNoMovie) && !errors.Is(err, errNoEpisode) {
			return res, err
		}
		if err != nil {
			if res.Rejected[name] = rejections(p); len(res.Rejected[name]) == 0 {
				res.Rejected[name] = []string{err.Error()}
			}
			continue
		}
		if res.ItemID == 0 {
			res.ItemID = x.item
		}
		if opts.OtherEdition != nil {
			x.other = func(edition string) bool { return opts.OtherEdition(name, edition) }
		}
		list = append(list, x)
	}
	if err := c.judge(ctx, list); err != nil {
		return res, err
	}
	var files []map[string]any
	library := map[int][]File{}
	for _, x := range list {
		have, err := c.inPlace(ctx, x, library)
		if err != nil {
			return res, err
		}
		switch x.place(have, qualities, opts.Replace) {
		case refuse:
			res.Rejected[x.name] = x.reasons
		case hold:
			res.Held[x.name] = InPlace{Quality: qualityName(x.file["quality"]), Files: have, Lacks: x.lacks(have)}
		case take:
			if len(have) > 0 {
				res.Replaced[x.name] = have
			}
			files = append(files, x.file)
		}
	}
	if len(files) == 0 {
		if len(res.Held) > 0 {
			return res, nil
		}
		return res, c.noneError(q.Get("folder"), res)
	}
	cmd, err := c.runCommand(ctx, map[string]any{"name": "ManualImport", "files": files, "importMode": "copy"}, opts.Wait)
	if err != nil {
		return res, err
	}
	if strings.EqualFold(cmd.Result, "unsuccessful") {
		return res, fmt.Errorf("%s: import %s", c.Kind, firstNonEmpty(cmd.Message, "unsuccessful"))
	}
	res.Imported = len(files)
	return res, nil
}

// Holds returns the sizes of the files the app has for a series or movie,
// which is how an import is confirmed: a ManualImport can report success
// for files it then failed to take.
func (c *Client) Holds(ctx context.Context, itemID int) (map[int64]bool, error) {
	files, err := c.Files(ctx, itemID)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]bool, len(files))
	for _, f := range files {
		out[f.Size] = true
	}
	return out, nil
}

// File is one file the app holds for a movie or series.
type File struct {
	ID      int
	Path    string // as the app sees it
	Size    int64
	Quality string // "" when the app does not say
	Edition string // of a movie, "" for none
}

// MovieFiles lists the files Radarr holds for a movie.
func (c *Client) MovieFiles(ctx context.Context, movieID int) ([]File, error) {
	if c.Kind != Radarr {
		return nil, errors.New("movies need Radarr")
	}
	return c.Files(ctx, movieID)
}

// Files lists the files the app holds for a movie or series.
func (c *Client) Files(ctx context.Context, itemID int) ([]File, error) {
	path, q := "/moviefile", url.Values{"movieId": {strconv.Itoa(itemID)}}
	if c.Kind == Sonarr {
		path, q = "/episodefile", url.Values{"seriesId": {strconv.Itoa(itemID)}}
	}
	var raw []struct {
		ID      int            `json:"id"`
		Path    string         `json:"path"`
		Size    int64          `json:"size"`
		Quality map[string]any `json:"quality"`
		Edition string         `json:"edition"`
	}
	if err := c.do(ctx, http.MethodGet, path, q, nil, &raw); err != nil {
		return nil, err
	}
	out := make([]File, 0, len(raw))
	for _, f := range raw {
		out = append(out, File{ID: f.ID, Path: f.Path, Size: f.Size, Quality: qualityName(f.Quality), Edition: f.Edition})
	}
	return out, nil
}

// Folder is what the app sees in a folder: the names of its subfolders and
// its files.
type Folder struct {
	Dirs  []string
	Files []File
}

// ListFolder lists a folder as the app sees it, through the file browser
// its own UI uses (/filesystem).
func (c *Client) ListFolder(ctx context.Context, path string) (Folder, error) {
	var raw struct {
		Directories []struct {
			Name string `json:"name"`
		} `json:"directories"`
		Files []struct {
			Path string `json:"path"`
			Size int64  `json:"size"`
		} `json:"files"`
	}
	q := url.Values{"path": {path}, "includeFiles": {"true"}, "allowFoldersWithoutTrailingSlashes": {"true"}}
	if err := c.do(ctx, http.MethodGet, "/filesystem", q, nil, &raw); err != nil {
		return Folder{}, err
	}
	var f Folder
	for _, d := range raw.Directories {
		f.Dirs = append(f.Dirs, d.Name)
	}
	for _, x := range raw.Files {
		f.Files = append(f.Files, File{Path: x.Path, Size: x.Size})
	}
	return f, nil
}

// Remove takes a movie or series out of the library and leaves its files
// on disk.
func (c *Client) Remove(ctx context.Context, itemID int) error {
	path := "/movie/"
	q := url.Values{"deleteFiles": {"false"}, "addImportExclusion": {"false"}}
	if c.Kind == Sonarr {
		path = "/series/"
		q.Del("addImportExclusion")
	}
	return c.do(ctx, http.MethodDelete, path+strconv.Itoa(itemID), q, nil, nil)
}

// ImportInto has Radarr move the video file of the given size in a folder,
// given as the app sees it, into one movie: the preview is matched against
// that movie rather than guessed from the file name, and any other file in
// the folder is left where it is.
func (c *Client) ImportInto(ctx context.Context, folder string, movieID int, size int64, opts ImportOptions) (ImportResult, error) {
	res := ImportResult{Rejected: map[string][]string{}, ItemID: movieID}
	if c.Kind != Radarr {
		return res, errors.New("movies need Radarr")
	}
	var preview []map[string]any
	q := url.Values{"folder": {folder}, "movieId": {strconv.Itoa(movieID)}, "filterExistingFiles": {"true"}}
	if err := c.do(ctx, http.MethodGet, "/manualimport", q, nil, &preview); err != nil {
		return res, err
	}
	qualities, err := c.qualities(ctx)
	if err != nil {
		return res, err
	}
	var list []*candidate
	for _, p := range preview {
		if int64(num(p["size"])) != size {
			continue
		}
		x, err := c.candidateOf(ctx, p, qualityByName(qualities, opts.Quality), movieID)
		if err != nil {
			return res, err
		}
		list = append(list, x)
	}
	if err := c.judge(ctx, list); err != nil {
		return res, err
	}
	var files []map[string]any
	for _, x := range list {
		if len(x.reasons) > 0 {
			res.Rejected[x.name] = x.reasons
			continue
		}
		files = append(files, x.file)
	}
	if len(files) == 0 {
		if len(res.Rejected) == 0 {
			return res, fmt.Errorf("%s found no video file of %d bytes in %s", c.Kind, size, folder)
		}
		return res, fmt.Errorf("%s rejected the file: %s", c.Kind, describeRejected(res.Rejected))
	}
	cmd, err := c.runCommand(ctx, map[string]any{"name": "ManualImport", "files": files, "importMode": "move"}, opts.Wait)
	if err != nil {
		return res, err
	}
	if strings.EqualFold(cmd.Result, "unsuccessful") {
		return res, fmt.Errorf("%s: import %s", c.Kind, firstNonEmpty(cmd.Message, "unsuccessful"))
	}
	res.Imported = len(files)
	return res, nil
}

type command struct {
	ID      int    `json:"id"`
	Status  string `json:"status"`
	Result  string `json:"result"`
	Message string `json:"message"`
}

// ErrStillRunning ends the wait for an import that takes longer than
// ImportOptions.Wait. The app goes on with it, so it may well succeed.
var ErrStillRunning = errors.New("still importing")

// queueWait bounds how long an import may wait for the app to start on it.
// It copies one import at a time, so a queue of large ones takes hours.
const queueWait = 24 * time.Hour

// runCommand posts a command and waits for it to finish.
func (c *Client) runCommand(ctx context.Context, body map[string]any, wait time.Duration) (command, error) {
	var cmd command
	if err := c.do(ctx, http.MethodPost, "/command", nil, body, &cmd); err != nil {
		return cmd, err
	}
	return c.follow(ctx, cmd, wait)
}

// follow waits for a command to finish. The app reports no progress on a
// copy, only that it is at work, so wait is counted from when it started.
func (c *Client) follow(ctx context.Context, cmd command, wait time.Duration) (command, error) {
	if wait <= 0 {
		wait = 10 * time.Minute
	}
	poll, patience := c.Poll, c.Patience
	if poll <= 0 {
		poll = 3 * time.Second
	}
	if patience <= 0 {
		patience = 5 * time.Minute
	}
	posted := time.Now()
	started, answered, looked := posted, posted, time.Time{}
	queued, listed, gone := true, false, 0
	for {
		switch strings.ToLower(cmd.Status) {
		case "completed":
			return cmd, nil
		case "failed", "aborted", "cancelled":
			return cmd, fmt.Errorf("%s: import %s: %s", c.Kind, cmd.Status, cmd.Message)
		case "orphaned": // what a restarted app calls the work it lost
			return cmd, fmt.Errorf("%s: restarted during the import", c.Kind)
		case "queued":
			if time.Since(posted) > queueWait {
				return cmd, fmt.Errorf("%s: %w after %s", c.Kind, ErrStillRunning, short(queueWait))
			}
			// One that a person takes off the app's queue is still called
			// queued when asked for by its id. Only the list tells.
			if time.Since(looked) >= 20*poll {
				looked = time.Now()
				if list, err := c.commands(ctx); err == nil {
					if slices.ContainsFunc(list, func(q appCommand) bool { return q.ID == cmd.ID }) {
						listed, gone = true, 0
					} else if gone++; listed && gone > 1 {
						return cmd, fmt.Errorf("%s: import was cancelled", c.Kind)
					}
				}
			}
		default:
			if queued {
				queued, started = false, time.Now()
			}
			if time.Since(started) > wait {
				return cmd, fmt.Errorf("%s: %w after %s", c.Kind, ErrStillRunning, short(wait))
			}
		}
		select {
		case <-ctx.Done():
			return cmd, ctx.Err()
		case <-time.After(poll):
		}
		var now command
		err := c.do(ctx, http.MethodGet, "/command/"+strconv.Itoa(cmd.ID), nil, nil, &now)
		switch status := statusOf(err); {
		case err == nil && now.ID == cmd.ID:
			cmd, answered = now, time.Now()
		case ctx.Err() != nil:
			return cmd, ctx.Err()
		case status == http.StatusUnauthorized:
			return cmd, err
		case time.Since(answered) <= patience: // restarting, or a proxy in front of it says so
		case status == http.StatusNotFound: // it lost the command
			return cmd, fmt.Errorf("%s: restarted during the import", c.Kind)
		case err == nil: // an empty answer, as from a proxy with nothing behind it
			return cmd, fmt.Errorf("%s: GET /command: no answer (timeout)", c.Kind)
		default:
			return cmd, err
		}
	}
}

// appCommand is a command in the app's list.
type appCommand struct {
	command
	Name string          `json:"name"`
	Body json.RawMessage `json:"body"` // differs from command to command
}

// commandFile is a file of an import: its path as the app sees it, and what
// it is imported as.
type commandFile struct {
	Path     string `json:"path"`
	MovieID  int    `json:"movieId"`
	SeriesID int    `json:"seriesId"`
}

// pending reports whether the app has not finished the command.
func (q appCommand) pending() bool {
	return strings.EqualFold(q.Status, "queued") || strings.EqualFold(q.Status, "started")
}

// importing returns the files that the app is importing by this command or
// has queued.
func (q appCommand) importing() []commandFile {
	var body struct {
		Files []commandFile `json:"files"`
	}
	if q.Name != "ManualImport" || !q.pending() || json.Unmarshal(q.Body, &body) != nil {
		return nil
	}
	return body.Files
}

// commands lists what the app is working on, has queued or did lately.
func (c *Client) commands(ctx context.Context) ([]appCommand, error) {
	var list []appCommand
	err := c.do(ctx, http.MethodGet, "/command", nil, nil, &list)
	return list, err
}

// Importing returns the files that the app is importing or has queued, as it
// sees them (RemotePath).
func (c *Client) Importing(ctx context.Context) (map[string]bool, error) {
	list, err := c.commands(ctx)
	if err != nil {
		return nil, err
	}
	files := map[string]bool{}
	for _, q := range list {
		for _, f := range q.importing() {
			files[f.Path] = true
		}
	}
	return files, nil
}

// FollowImport waits for an import that the app is already working on, as
// after a restart of this program, and reports whether there was one: of any
// of these files or, when item is not 0, of other files of the same movie or
// series. How it ended shows in what the app holds then.
func (c *Client) FollowImport(ctx context.Context, files []string, item int, wait time.Duration) (bool, error) {
	if len(files) == 0 {
		return false, nil
	}
	list, err := c.commands(ctx)
	if statusOf(err) == http.StatusNotFound {
		return false, nil // whatever answers has no such list
	}
	if err != nil {
		return false, err
	}
	ours := map[string]bool{}
	for _, f := range files {
		ours[c.RemotePath(filepath.ToSlash(f))] = true
	}
	for _, q := range list {
		if !slices.ContainsFunc(q.importing(), func(f commandFile) bool {
			return ours[f.Path] || item != 0 && item == cmp.Or(f.MovieID, f.SeriesID)
		}) {
			continue
		}
		_, err := c.follow(ctx, q.command, wait)
		if errors.Is(err, ErrStillRunning) || ctx.Err() != nil {
			return true, err
		}
		return true, nil
	}
	return false, nil
}

// short writes a time to the minute: "5h23m", "24h".
func short(d time.Duration) string {
	d = d.Round(time.Minute)
	if d%time.Hour == 0 {
		return fmt.Sprintf("%dh", d/time.Hour)
	}
	return strings.TrimSuffix(d.String(), "0s")
}

// baseName is the file name in a path as the app sees it.
func baseName(path string) string {
	return filepath.Base(filepath.FromSlash(strings.ReplaceAll(path, "\\", "/")))
}

func rejections(p map[string]any) []string {
	list, _ := p["rejections"].([]any)
	var out []string
	for _, r := range list {
		if rm, ok := r.(map[string]any); ok {
			if reason, _ := rm["reason"].(string); reason != "" {
				out = append(out, reason)
			}
		}
	}
	return out
}

func describeRejected(m map[string][]string) string {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, n := range names {
		parts = append(parts, n+" ("+strings.Join(m[n], "; ")+")")
	}
	return strings.Join(parts, ", ")
}

// DescribeRejected formats rejected files for a log line or warning.
func (r ImportResult) DescribeRejected() string { return describeRejected(r.Rejected) }

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// About is what an app says of itself, for the settings page.
type About struct {
	Version         string   `json:"version"`
	RootFolders     []string `json:"root_folders"`
	QualityProfiles []string `json:"quality_profiles"`
}

// About checks the connection and lists what the settings can choose from.
func (c *Client) About(ctx context.Context) (About, error) {
	a := About{RootFolders: []string{}, QualityProfiles: []string{}}
	var status struct {
		AppName string `json:"appName"`
		Version string `json:"version"`
	}
	if err := c.do(ctx, http.MethodGet, "/system/status", nil, nil, &status); err != nil {
		return a, err
	}
	if status.AppName != "" && !strings.EqualFold(status.AppName, string(c.Kind)) {
		return a, fmt.Errorf("this is %s, not %s", status.AppName, c.Kind)
	}
	a.Version = status.Version
	var roots []struct {
		Path string `json:"path"`
	}
	if err := c.do(ctx, http.MethodGet, "/rootfolder", nil, nil, &roots); err != nil {
		return a, err
	}
	for _, r := range roots {
		a.RootFolders = append(a.RootFolders, r.Path)
	}
	var profiles []struct {
		Name string `json:"name"`
	}
	if err := c.do(ctx, http.MethodGet, "/qualityprofile", nil, nil, &profiles); err != nil {
		return a, err
	}
	for _, p := range profiles {
		a.QualityProfiles = append(a.QualityProfiles, p.Name)
	}
	return a, nil
}
