package pipeline

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sourcequality/media-ripper/internal/arr"
	"github.com/sourcequality/media-ripper/internal/checklist"
	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/store"
)

// ChecklistView is a person's own list of discs next to what is really in
// the library.
type ChecklistView struct {
	// Set: a link to a list is saved.
	Set     bool      `json:"set"`
	Tab     string    `json:"tab,omitempty"`
	ReadAt  time.Time `json:"read_at,omitzero"`
	Colours bool      `json:"colours"` // the disc formats are known
	// Error is why the list could not be read just now; the rows are then
	// from ReadAt.
	Error  string         `json:"error,omitempty"`
	Radarr AppState       `json:"radarr"`
	Sonarr AppState       `json:"sonarr"`
	Rows   []ChecklistRow `json:"rows"`
}

// AppState says whether Radarr or Sonarr could be compared with.
type AppState struct {
	State string `json:"state"` // ok, off or bad
	Error string `json:"error,omitempty"`
}

// What a row of the list needs a person to look at.
const (
	checkTick    = "tick"    // ripped here, not ticked
	checkHave    = "have"    // in the library, not ticked
	checkMissing = "missing" // ticked, not in the library
	checkSmaller = "smaller" // a 4K disc, a smaller file
	checkPick    = "pick"    // not certain which film it is
)

// ChecklistRow is one disc of the list and what is known about it.
type ChecklistRow struct {
	checklist.Row
	Key   string        `json:"key"`
	TV    bool          `json:"tv,omitempty"`
	Match *LibraryTitle `json:"match,omitempty"`
	// Picked: a person said what the row is, or that the library lacks it.
	Picked bool `json:"picked,omitempty"`
	// Gone: the library no longer has the title that was picked.
	Gone  bool           `json:"gone,omitempty"`
	Maybe []LibraryTitle `json:"maybe,omitempty"`
	// File is what Radarr or Sonarr has; nil when that is not known.
	File  *LibraryFile `json:"file,omitempty"`
	Here  *RippedHere  `json:"here,omitempty"`
	Check string       `json:"check,omitempty"`

	tmdb int // a show's TMDB number, which the history may know it by
}

// LibraryTitle is a film or show of Radarr's or Sonarr's library.
type LibraryTitle struct {
	ID    int    `json:"id"` // TMDB for a film, TVDB for a show
	Title string `json:"title"`
	Year  int    `json:"year,omitempty"`
}

// LibraryFile is how much of a film or show there are files of.
type LibraryFile struct {
	Have       string `json:"have"` // all, some or none
	Quality    string `json:"quality,omitempty"`
	Resolution int    `json:"resolution,omitempty"`
	Size       int64  `json:"size,omitempty"`
	// Download: the file carries the marks of a downloaded release.
	Download bool `json:"download,omitempty"`
	// Seasons and Complete count a show's seasons, of those the row names.
	Seasons  int `json:"seasons,omitempty"`
	Complete int `json:"complete,omitempty"`
}

// RippedHere is the disc Media Ripper made the file from.
type RippedHere struct {
	JobID string    `json:"job_id"`
	At    time.Time `json:"at"`
	// kept: the file went to the library folder and not through Radarr or
	// Sonarr, so those do not know whether it is still there.
	kept bool
	// disc is its kind, as a row's Format, and seasons are those on it; empty
	// when not known.
	disc    string
	seasons []int
}

const (
	checklistFresh = 5 * time.Minute
	checklistRetry = 30 * time.Second // after a failure
)

// checklistCache keeps the list and the libraries for a few minutes: they are
// slow to read and change seldom.
type checklistCache struct {
	mu  sync.Mutex
	rt  *runtime
	at  time.Time
	cfg config.Sheet

	sheet    checklist.Sheet
	sheetAt  time.Time
	sheetErr error
	library
}

// library is what Radarr and Sonarr hold.
type library struct {
	movies               []arr.Movie
	series               []arr.Series
	moviesErr, seriesErr error
	moviesIx, seriesIx   *checklist.Index
}

func (m *Manager) sheetReader(s config.Sheet) *checklist.Reader {
	r := &checklist.Reader{URL: s.URL, Tab: cmp.Or(strings.TrimSpace(s.Tab), config.Default().Sheet.Tab)}
	if m.deps.HTTPClient != nil {
		r.Transport = m.deps.HTTPClient.Transport
	}
	return r
}

// readChecklist returns the list and the libraries, read again when they are
// old, when the settings changed, or when fresh is set. The caller holds the
// cache's lock.
func (m *Manager) readChecklist(ctx context.Context, fresh bool) *checklistCache {
	c, rt := &m.checklist, m.rt.Load()
	keep := checklistFresh
	if c.sheetErr != nil || c.moviesErr != nil || c.seriesErr != nil {
		keep = checklistRetry
	}
	if !fresh && c.rt == rt && time.Since(c.at) < keep {
		return c
	}
	if c.cfg != rt.cfg.Sheet { // another list
		c.sheet, c.sheetAt, c.sheetErr = checklist.Sheet{}, time.Time{}, nil
	}
	// A person who leaves the page does not stop the reading: it is kept for
	// when they come back.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
	defer cancel()
	var wg sync.WaitGroup
	var lib library
	wg.Add(3)
	go func() {
		defer wg.Done()
		sheet, err := m.sheetReader(rt.cfg.Sheet).Read(ctx)
		if c.sheetErr = err; err == nil {
			c.sheet, c.sheetAt = sheet, time.Now()
		}
	}()
	go func() {
		defer wg.Done()
		if rt.radarr != nil {
			lib.movies, lib.moviesErr = rt.radarr.Movies(ctx)
		}
	}()
	go func() {
		defer wg.Done()
		if rt.sonarr != nil {
			lib.series, lib.seriesErr = rt.sonarr.AllSeries(ctx)
		}
	}()
	wg.Wait()
	entries := make([]checklist.Entry, len(lib.movies))
	for i, x := range lib.movies {
		e := checklist.Entry{Titles: []string{x.Title}, Year: x.Year, OtherYear: x.SecondaryYear}
		if x.OriginalTitle != "" {
			e.Titles = append(e.Titles, x.OriginalTitle)
		}
		for _, t := range x.Alternate {
			e.Titles = append(e.Titles, t.Title)
		}
		entries[i] = e
	}
	lib.moviesIx = checklist.NewIndex(entries)
	entries = make([]checklist.Entry, len(lib.series))
	for i, x := range lib.series {
		e := checklist.Entry{Titles: []string{x.Title}, Year: x.Year}
		for _, t := range x.Alternate {
			e.Titles = append(e.Titles, t.Title)
		}
		entries[i] = e
	}
	lib.seriesIx = checklist.NewIndex(entries)
	c.rt, c.at, c.cfg, c.library = rt, time.Now(), rt.cfg.Sheet, lib
	return c
}

func appState(c *arr.Client, err error) AppState {
	switch {
	case c == nil:
		return AppState{State: "off"}
	case err != nil:
		return AppState{State: "bad", Error: err.Error()}
	}
	return AppState{State: "ok"}
}

// Checklist compares the person's list with the library. fresh reads
// everything again.
func (m *Manager) Checklist(ctx context.Context, fresh bool) (ChecklistView, error) {
	v := ChecklistView{Rows: []ChecklistRow{}}
	if m.Config().Sheet.URL == "" {
		return v, nil
	}
	ripped, err := m.rippedHere()
	if err != nil {
		return v, err
	}
	picks := m.deps.Store.SheetPicks()
	m.checklist.mu.Lock()
	defer m.checklist.mu.Unlock()
	c := m.readChecklist(ctx, fresh)
	v.Set, v.Tab, v.ReadAt, v.Colours = true, c.sheet.Tab, c.sheetAt, c.sheet.Colours
	v.Radarr, v.Sonarr = appState(c.rt.radarr, c.moviesErr), appState(c.rt.sonarr, c.seriesErr)
	if c.sheetErr != nil {
		v.Error = c.sheetErr.Error()
	}
	for _, r := range c.sheet.Rows {
		row := ChecklistRow{Row: r, Key: r.Key(), TV: r.TV()}
		var pick *store.SheetPick
		if p, ok := picks[row.Key]; ok {
			pick, row.Picked, row.TV = &p, true, p.Kind == "tv"
		}
		// "Open Season 2" is a film, and a short series has just one year.
		if !row.Picked && !r.Years() && v.Radarr.State != "bad" {
			film, show := c.moviesIx.Has(r.Title, r.FirstYear()), c.seriesIx.Has(r.Title, r.FirstYear())
			row.TV = !film && (row.TV || show)
		}
		if row.TV {
			c.fillShow(&row, pick, v.Sonarr.State == "ok")
			if row.Match == nil && !row.Picked && !r.Years() && v.Radarr.State == "bad" {
				row.File = nil // it may be a film after all
			}
		} else {
			c.fillFilm(&row, pick, v.Radarr.State == "ok")
		}
		row.Here = ripped.find(row)
		row.Check = row.check()
		v.Rows = append(v.Rows, row)
	}
	return v, nil
}

func filmTitle(x arr.Movie) LibraryTitle {
	return LibraryTitle{ID: x.TMDBID, Title: x.Title, Year: x.Year}
}
func showTitle(x arr.Series) LibraryTitle {
	return LibraryTitle{ID: x.TVDBID, Title: x.Title, Year: x.Year}
}

// choose settles which title of the library a row is: what a person said, or
// else what its title and year say.
func choose[T any](row *ChecklistRow, pick *store.SheetPick, ix *checklist.Index, list []T, title func(T) LibraryTitle, files func(T) bool) (T, bool) {
	var none T
	if pick != nil {
		if pick.ID == 0 {
			return none, false
		}
		row.Match = &LibraryTitle{ID: pick.ID, Title: pick.Title, Year: pick.Year}
		i := slices.IndexFunc(list, func(x T) bool { return title(x).ID == pick.ID })
		if i < 0 {
			row.Gone = true
			return none, false
		}
		return list[i], true
	}
	found := ix.Find(row.Row)
	for _, i := range found.Maybe {
		// Which film an unripped disc is matters only when there is a file.
		if row.Mark == checklist.Ripped || files(list[i]) {
			row.Maybe = append(row.Maybe, title(list[i]))
		}
	}
	if row.Mark == checklist.Ripped {
		for _, i := range found.Like {
			row.Maybe = append(row.Maybe, title(list[i]))
		}
	}
	if found.At < 0 {
		return none, false
	}
	t := title(list[found.At])
	row.Match = &t
	return list[found.At], true
}

func (c *checklistCache) fillFilm(row *ChecklistRow, pick *store.SheetPick, known bool) {
	x, ok := choose(row, pick, c.moviesIx, c.movies, filmTitle, func(x arr.Movie) bool { return x.HasFile })
	if !known {
		return
	}
	row.File = &LibraryFile{Have: "none"}
	if !ok || !x.HasFile {
		return
	}
	q := x.File.Quality.Quality
	web := strings.HasPrefix(strings.ToLower(q.Source), "web")
	row.File = &LibraryFile{Have: "all", Quality: q.Name, Resolution: q.Resolution, Size: x.File.Size, Download: web || x.File.SceneName != "" || x.File.ReleaseGroup != ""}
}

func (c *checklistCache) fillShow(row *ChecklistRow, pick *store.SheetPick, known bool) {
	x, ok := choose(row, pick, c.seriesIx, c.series, showTitle, func(x arr.Series) bool {
		return slices.ContainsFunc(x.Seasons, func(s arr.SeasonFiles) bool { return s.Number > 0 && s.Statistics.Files > 0 })
	})
	row.tmdb = x.TMDBID
	if !known {
		return
	}
	row.File = &LibraryFile{Have: "none"}
	if !ok {
		return
	}
	named, files := row.Row.Seasons(), 0
	for _, s := range x.Seasons {
		if s.Number == 0 || (named != nil && !slices.Contains(named, s.Number)) || (named == nil && s.Statistics.Total == 0) {
			continue
		}
		row.File.Seasons++
		files += s.Statistics.Files
		if s.Statistics.Total > 0 && s.Statistics.Files >= s.Statistics.Total {
			row.File.Complete++
		}
	}
	row.File.Seasons = max(row.File.Seasons, len(named))
	switch {
	case row.File.Seasons > 0 && row.File.Complete == row.File.Seasons:
		row.File.Have = "all"
	case files > 0:
		row.File.Have = "some"
	}
}

// check says what about the row needs a person: where the list and the
// library disagree, or where it is not certain which film the row is.
func (r ChecklistRow) check() string {
	have, smaller := "", false // smaller than the disc
	if r.File != nil {
		have = r.File.Have
		smaller = have == "all" && r.File.Resolution > 0 && (r.Format == "4K" && r.File.Resolution < 2160 || r.Format == "Blu-ray" && r.File.Resolution < 720)
	}
	if r.Mark == checklist.Ripped {
		switch {
		case have == "none" && len(r.Maybe) > 0:
			return checkPick
		case (have == "none" || have == "some") && (r.Here == nil || !r.Here.kept):
			return checkMissing
		case smaller && r.Format == "4K":
			return checkSmaller
		}
		return ""
	}
	if smaller && (r.Here == nil || r.Here.disc == "") {
		return "" // the file is from another disc, so this one is still to do
	}
	switch {
	case r.Here != nil && !r.TV && (have != "none" || r.Here.kept):
		return checkTick
	case have == "all" && r.Here != nil:
		return checkTick
	case have == "all":
		return checkHave
	case have == "none" && len(r.Maybe) > 0:
		return checkPick
	}
	return ""
}

// rippedDiscs is what Media Ripper's own history says it ripped, the newest
// disc of each film and show first.
type rippedDiscs struct {
	shows  map[string][]*RippedHere // "tvdb:81189" and "tmdb:1396"
	films  []*rippedFilm
	filmIx *checklist.Index
}

type rippedFilm struct {
	tmdb  int // 0 when no disc of it had a number
	discs []*RippedHere
}

func (h rippedDiscs) find(row ChecklistRow) *RippedHere {
	var discs []*RippedHere
	switch {
	case row.TV && row.Match != nil:
		discs = append(slices.Clone(h.shows[fmt.Sprintf("tvdb:%d", row.Match.ID)]), h.shows[fmt.Sprintf("tmdb:%d", row.tmdb)]...)
	case !row.TV:
		i := -1
		if row.Match != nil && row.Match.ID != 0 {
			i = slices.IndexFunc(h.films, func(f *rippedFilm) bool { return f.tmdb == row.Match.ID })
		}
		// Without a number in common the disc's own title has to do.
		if i < 0 && !row.Picked {
			i = h.filmIx.Find(row.Row).At
			if i >= 0 && row.Match != nil && h.films[i].tmdb != 0 {
				i = -1 // its number says it is another film
			}
		}
		if i >= 0 {
			discs = h.films[i].discs
		}
	}
	// One disc of a film does not count for another kind of it, nor one season
	// for another.
	named := row.Row.Seasons()
	for _, x := range discs {
		if row.Format != "" && x.disc != "" && x.disc != row.Format {
			continue
		}
		if row.TV && named != nil && x.seasons != nil && !slices.ContainsFunc(x.seasons, func(n int) bool { return slices.Contains(named, n) }) {
			continue
		}
		return x
	}
	return nil
}

// rippedHere goes through the history for the films and shows that reached
// the library.
func (m *Manager) rippedHere() (rippedDiscs, error) {
	out := rippedDiscs{shows: map[string][]*RippedHere{}}
	h, err := m.deps.Store.History(0)
	if err != nil {
		return out, err
	}
	var entries []checklist.Entry
	discs := map[string]string{}
	named := map[string]*rippedFilm{} // by title and year, and by number
	for _, raw := range h {           // newest first
		var j Job
		if json.Unmarshal(raw, &j) != nil || j.Stage != StageDone || j.DryRun || j.Contribute || !j.Identity.Identified() {
			continue
		}
		id := j.Identity
		// A disc that was corrected to another title is what it was last.
		if is := fmt.Sprint(id.Kind, id.TMDBID, id.TVDBID, id.Title); j.Fingerprint != "" {
			if was, ok := discs[j.Fingerprint]; ok && was != is {
				continue
			}
			discs[j.Fingerprint] = is
		}
		x := &RippedHere{JobID: j.ID, At: cmp.Or(j.FinishedAt, j.StartedAt), kept: true}
		got := j.Backup != nil && len(j.Outputs) == 0 // only a full copy was asked for
		got = got || j.Part != nil && j.Part.Marked
		for _, o := range j.Outputs {
			if o.Extra == "" && !strings.HasPrefix(o.Import, "not ") {
				got = true
				x.kept = x.kept && o.Import == ""
			}
		}
		if !got || j.Part.open() {
			continue
		}
		switch kind := strings.ToLower(j.DiscType); {
		case slices.ContainsFunc(j.Titles, is4K):
			x.disc = "4K"
		case strings.HasPrefix(kind, "dvd"):
			x.disc = "DVD"
		case strings.HasPrefix(kind, "blu-ray") && slices.ContainsFunc(j.Titles, func(t TitleSummary) bool { return t.Video != "" }):
			x.disc = "Blu-ray" // not called 4K by its type
		}
		if id.Kind == metadata.KindTV {
			if j.Selection != nil {
				for _, p := range j.Selection.Picks {
					if p.Season > 0 && p.Extra == "" && !slices.Contains(x.seasons, p.Season) {
						x.seasons = append(x.seasons, p.Season)
					}
				}
			}
			if x.seasons == nil && id.Season > 0 {
				x.seasons = []int{id.Season}
			}
			for key, n := range map[string]int{"tvdb": id.TVDBID, "tmdb": id.TMDBID} {
				if key = fmt.Sprintf("%s:%d", key, n); n != 0 {
					out.shows[key] = append(out.shows[key], x)
				}
			}
			continue
		}
		title, number := fmt.Sprintf("%s|%d", strings.ToLower(id.Title), id.Year), fmt.Sprintf("tmdb:%d", id.TMDBID)
		f := named[number]
		if same := named[title]; f == nil && same != nil && (same.tmdb == 0 || id.TMDBID == 0) {
			f = same // one of the two discs was named by hand
		}
		if f == nil {
			f = &rippedFilm{}
			out.films = append(out.films, f)
			entries = append(entries, checklist.Entry{Titles: []string{id.Title}, Year: id.Year})
		}
		if f.discs = append(f.discs, x); named[title] == nil {
			named[title] = f
		}
		if id.TMDBID != 0 {
			f.tmdb, named[number] = id.TMDBID, f
		}
	}
	out.filmIx = checklist.NewIndex(entries)
	return out, nil
}

// LibraryTitles searches Radarr's or Sonarr's library, for picking what a row
// of the list is.
func (m *Manager) LibraryTitles(ctx context.Context, kind, q string) ([]LibraryTitle, error) {
	m.checklist.mu.Lock()
	defer m.checklist.mu.Unlock()
	c := m.readChecklist(ctx, false)
	out := []LibraryTitle{}
	const most = 20
	switch kind {
	case "movie":
		if c.rt.radarr == nil {
			return nil, errors.New("Radarr is not configured")
		} else if c.moviesErr != nil {
			return nil, c.moviesErr
		}
		for _, i := range c.moviesIx.Search(q, most) {
			out = append(out, filmTitle(c.movies[i]))
		}
	case "tv":
		if c.rt.sonarr == nil {
			return nil, errors.New("Sonarr is not configured")
		} else if c.seriesErr != nil {
			return nil, c.seriesErr
		}
		for _, i := range c.seriesIx.Search(q, most) {
			out = append(out, showTitle(c.series[i]))
		}
	default:
		return nil, errors.New("kind must be movie or tv")
	}
	return out, nil
}

// PickTitle remembers what a row of the list is. It is kept with Media
// Ripper's own records; the list is not touched. A nil pick forgets it.
func (m *Manager) PickTitle(key string, pick *store.SheetPick) error {
	if strings.TrimSpace(key) == "" {
		return errors.New("row is required")
	}
	if pick != nil {
		if pick.Kind != "movie" && pick.Kind != "tv" {
			return errors.New("kind must be movie or tv")
		}
		if pick.ID < 0 || (pick.ID > 0 && pick.Title == "") {
			return errors.New("title is required")
		}
		pick.PickedAt = time.Now()
	}
	return m.deps.Store.SetSheetPick(key, pick)
}

// SheetTest is what a test of the list's link found.
type SheetTest struct {
	Tab     string `json:"tab"`
	Rows    int    `json:"rows"`
	Ripped  int    `json:"ripped"`
	Colours bool   `json:"colours"`
}

// TestSheet reads the list with settings that are not saved yet. An empty
// link means the saved one.
func (m *Manager) TestSheet(ctx context.Context, link, tab string) (SheetTest, error) {
	s := config.Sheet{URL: cmp.Or(strings.TrimSpace(link), m.Config().Sheet.URL), Tab: tab}
	if s.URL == "" {
		return SheetTest{}, errors.New("enter a link")
	}
	list, err := m.sheetReader(s).Read(ctx)
	if err != nil {
		return SheetTest{}, err
	}
	t := SheetTest{Tab: list.Tab, Rows: len(list.Rows), Colours: list.Colours}
	for _, r := range list.Rows {
		if r.Mark == checklist.Ripped {
			t.Ripped++
		}
	}
	return t, nil
}

func (m *Manager) checkSheet(ctx context.Context, cfg *config.Config) SetupItem {
	const name = "Google Sheet"
	if cfg.Sheet.URL == "" {
		return SetupItem{name, "off", "not configured"}
	}
	t, err := m.TestSheet(ctx, "", cfg.Sheet.Tab)
	if err != nil {
		return SetupItem{name, "bad", err.Error()}
	}
	return SetupItem{name, "ok", fmt.Sprintf("%d discs in tab %s, read-only", t.Rows, t.Tab)}
}
