package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sourcequality/media-ripper/internal/arr"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/selector"
	"github.com/sourcequality/media-ripper/internal/store"
)

// Import policies: which discs Radarr/Sonarr import without a person
// confirming the titles first.
const (
	PolicyAlways    = "always"    // everything, as before
	PolicyConfident = "confident" // verified discs, and movies whose runtime matched
	PolicyVerified  = "verified"  // only discs checked title by title
)

// sourceManual marks an identity a person confirmed.
const sourceManual = "manual"

// needsReview reports whether a delivered job should wait for a person
// instead of being imported straight away.
func needsReview(s Job, rt *runtime) bool {
	if len(s.Outputs) > 0 && maybeHalf(s, rt.cfg) {
		return true
	}
	if rt.arrFor(s.Identity) == nil || len(s.Outputs) == 0 {
		return false // nothing would be imported anyway
	}
	policy := rt.cfg.Arr.ImportPolicy
	if policy == PolicyAlways {
		return false
	}
	if s.Identity.Source == sourceManual {
		return false
	}
	if s.HashMatched || s.CatalogMatched > 0 && s.CatalogMatched == s.CatalogCompared {
		return false
	}
	if policy == PolicyConfident && s.Identity.Kind == metadata.KindMovie && s.Identity.Runtime > 0 && s.Selection != nil && len(s.Selection.Picks) == 1 && len(mainOutputs(s.Outputs)) > 0 {
		d := s.Selection.Picks[0].Title.Duration
		if s.Part != nil && s.Part.State == partJoined {
			d = mainOutputs(s.Outputs)[0].Duration // every disc's part
		}
		d -= s.Identity.Runtime
		if d < 0 {
			d = -d
		}
		return d > rt.cfg.Selection.MovieRuntimeTolerance.D()
	}
	return true
}

// holdForReview ends a job with its files in staging, waiting for a person.
func (m *Manager) holdForReview(job *Job, why string) {
	job.setStage(StageReview, "needs review")
	job.logf("needs review: %s", why)
	if err := m.deps.Store.SaveReview(job.ID, job.Snapshot()); err != nil {
		m.log.Warn("save review", "job", job.ID, "err", err)
	}
}

// Reviews lists the jobs waiting for a person, oldest first. One that has
// been approved and is being imported does not wait any more.
func (m *Manager) Reviews() []Job {
	var out []Job
	m.mu.Lock()
	working := append([]*Job(nil), m.finishing...)
	m.mu.Unlock()
	approved := map[string]bool{}
	for _, j := range working {
		approved[j.currentID()] = true
	}
	for _, raw := range m.deps.Store.Reviews() {
		var j Job
		if json.Unmarshal(raw, &j) == nil && !approved[j.ID] {
			j.Verification = verification(j)
			out = append(out, j)
		}
	}
	return out
}

// ReviewEdit is a person's correction of a held disc. Episodes maps each
// title to keep to its episode number (0 for a movie's feature); titles
// not listed are left out.
type ReviewEdit struct {
	Kind     metadata.Kind `json:"kind"`
	Title    string        `json:"title"`
	Year     int           `json:"year"`
	TMDBID   int           `json:"tmdb_id"`
	TVDBID   int           `json:"tvdb_id"`
	Season   int           `json:"season"`
	Episodes map[int]int   `json:"episodes"`
	// Part and Parts: the disc is disc Part of a movie on Parts discs. 0
	// leaves that as it is, -1 says the disc holds the whole movie.
	Part  int `json:"part,omitempty"`
	Parts int `json:"parts,omitempty"`
	// Edition is the cut of a movie with one title, "" for none; nil keeps
	// what is known of it.
	Edition *string `json:"edition,omitempty"`
	// KeepExtras keeps the disc's extras that Episodes does not list, for a
	// correction that only names the title.
	KeepExtras bool `json:"-"`
}

// reviewMu lets one approval or correction at a time rename files: they share
// the staging folder. It is not held while Radarr or Sonarr imports.
var reviewMu sync.Mutex

// ApproveReview imports a held job, as it was or with a person's edit:
// staged files are renamed to the confirmed episodes, the import runs, and
// the match is remembered for the next time this disc goes in.
func (m *Manager) ApproveReview(ctx context.Context, id string, edit *ReviewEdit) (Job, error) {
	return m.approveReview(ctx, id, func(job *Job) error {
		if edit == nil {
			return nil
		}
		if err := uniqueEpisodes(edit); err != nil {
			return err
		}
		keepEdition(job.Snapshot(), edit)
		return applyEdit(job, edit)
	}, func() {})
}

// approveReview imports a held job after change has corrected it. planned is
// called when the files have their names and only the import is left.
func (m *Manager) approveReview(ctx context.Context, id string, change func(job *Job) error, planned func()) (Job, error) {
	release, err := m.claim(id)
	if err != nil {
		return Job{}, err
	}
	defer release()
	reviewMu.Lock()
	unlock := sync.OnceFunc(reviewMu.Unlock)
	defer unlock()
	raw, ok := m.deps.Store.Review(id)
	if !ok {
		return Job{}, errors.New("disc is not waiting for review")
	}
	var snap Job
	if err := json.Unmarshal(raw, &snap); err != nil {
		return Job{}, err
	}
	rt := m.rt.Load()
	job := new(Job)
	*job = snap
	job.mu, job.rt = &sync.Mutex{}, rt
	if err := change(job); err != nil {
		return Job{}, err
	}
	job.set(func(j *Job) {
		if j.Identity != nil {
			id := *j.Identity
			id.Source, id.Confidence = sourceManual, 1
			j.Identity = &id
		}
	})
	setNextEpisode(job)
	if err := m.partConflict(job.Snapshot()); err != nil {
		return Job{}, err
	}
	defer m.holdFiles(id)() // the import may move them once more
	if err := m.restage(job, false); err != nil {
		return Job{}, err
	}
	job.logf("approved manually")
	s := job.Snapshot()
	// After a crash in the middle it waits for review again, with its files
	// where they are now.
	if err := m.deps.Store.SaveReview(id, s); err != nil {
		m.log.Warn("save review", "job", id, "err", err)
	}
	if s.Identity.Kind == metadata.KindTV && s.Selection != nil {
		next := 0
		for _, p := range s.Selection.Picks {
			if p.Season == s.Identity.Season && p.Episode >= next {
				next = p.Episode + 1
			}
		}
		if next > m.deps.Store.NextEpisode(seriesKey(s.Identity), s.Identity.Season) {
			_ = m.deps.Store.SetNextEpisode(seriesKey(s.Identity), s.Identity.Season, next, s.Identity.Disc)
		}
	}
	unlock()
	planned()
	defer m.importing(job)()
	m.settle(ctx, job)
	job.set(func(j *Job) { j.Elapsed = snap.Elapsed }) // the disc's own time, not a person's

	s = job.Snapshot()
	if err := m.deps.Store.SetDiscMatch(s.Fingerprint, matchOf(s)); err != nil {
		m.log.Warn("remember match", "err", err)
	}
	if err := m.deps.Store.AppendHistory(historyRecord(s)); err != nil {
		m.log.Warn("write history", "err", err)
	}
	if s.Stage != StageReview { // held again: a film's discs do not fit together
		_ = m.deps.Store.DeleteReview(id)
	}
	m.forgetStills(id)
	m.refreshRecent(s)
	rt.notifier.Send(context.WithoutCancel(ctx), m.doneEvent(job))
	return s, nil
}

// DiscardReview forgets a held job and leaves its files where they are.
func (m *Manager) DiscardReview(id string) error {
	release, err := m.claim(id)
	if err != nil {
		return err
	}
	defer release()
	if _, ok := m.deps.Store.Review(id); !ok {
		return errors.New("disc is not waiting for review")
	}
	m.forgetStills(id)
	return m.deps.Store.DeleteReview(id)
}

// applyEdit rewrites a held job's identity and picks from a person's edit.
func applyEdit(job *Job, e *ReviewEdit) error {
	if e.Kind != metadata.KindMovie && e.Kind != metadata.KindTV {
		return fmt.Errorf("kind must be movie or tv")
	}
	if strings.TrimSpace(e.Title) == "" {
		return errors.New("title is required")
	}
	if err := validPart(e); err != nil {
		return err
	}
	if len(e.Episodes) == 0 {
		return errors.New("select at least one title")
	}
	job.mu.Lock()
	defer job.mu.Unlock()
	if job.Selection == nil {
		return errors.New("job has no titles")
	}
	id := metadata.Identity{Kind: e.Kind, Title: e.Title, Year: e.Year, TMDBID: e.TMDBID, TVDBID: e.TVDBID, Season: e.Season, Confidence: 1, Source: sourceManual}
	if job.Identity != nil {
		id.Disc, id.Hint = job.Identity.Disc, job.Identity.Hint
		if id.Kind == job.Identity.Kind && id.Title == job.Identity.Title {
			id.Episodes, id.Runtime, id.EpisodeRuntime = job.Identity.Episodes, job.Identity.Runtime, job.Identity.EpisodeRuntime
		}
	}
	if e.Kind == metadata.KindTV && e.Season <= 0 {
		return errors.New("season is required for TV")
	}
	sel := *job.Selection
	sel.Kind = e.Kind
	var picks []selector.Pick
	for _, p := range job.Selection.Picks {
		ep, keep := e.Episodes[p.Title.ID]
		if !keep && e.KeepExtras && p.Extra != "" {
			picks = append(picks, p)
			continue
		}
		if !keep {
			sel.Skipped = append(sel.Skipped, selector.Skipped{TitleID: p.Title.ID, Duration: p.Title.Duration, Reason: "not selected"})
			continue
		}
		p.Reason = "confirmed manually"
		if e.Kind == metadata.KindTV {
			if ep <= 0 {
				return fmt.Errorf("title %d needs an episode number", p.Title.ID)
			}
			if ep != p.Episode || e.Season != p.Season {
				p.EpisodeTitle = episodeName(&id, ep)
			}
			p.Season, p.Episode, p.EpisodeEnd, p.Edition = e.Season, ep, 0, ""
		} else {
			p.Season, p.Episode, p.EpisodeEnd, p.EpisodeTitle = 0, 0, 0, ""
		}
		picks = append(picks, p)
	}
	sort.SliceStable(picks, func(i, j int) bool { return picks[i].Episode < picks[j].Episode })
	sel.Picks = picks
	if e.Kind == metadata.KindMovie && e.Edition != nil {
		sel = *withEdition(&sel, *e.Edition)
	}
	job.Identity, job.Selection = &id, &sel
	job.Catalog, job.CatalogMatched, job.CatalogCompared = "", 0, 0
	applyPart(job, *e)
	return nil
}

func episodeName(id *metadata.Identity, ep int) string {
	for _, e := range id.Episodes {
		if e.Number == ep {
			return e.Title
		}
	}
	return ""
}

// restage renames the job's staged files to what its picks now say and
// drops outputs of titles that were left out (their files stay put). On an
// error the files it renamed get their names back. keepWarnings keeps the
// job's warnings; otherwise they go, as for a new import.
func (m *Manager) restage(job *Job, keepWarnings bool) (err error) {
	defer m.holdFiles(job.ID)()
	var undo [][2]string
	var emptied []string
	defer func() {
		if err != nil {
			for i := len(undo) - 1; i >= 0; i-- {
				_ = os.Rename(undo[i][1], undo[i][0])
			}
		}
	}()
	s := job.Snapshot()
	cfg := job.rt.cfg
	bluray := strings.Contains(strings.ToLower(s.DiscType), "blu-ray")
	byTitle := map[int]selector.Pick{}
	for _, p := range s.Selection.Picks {
		byTitle[p.Title.ID] = p
	}
	var outs []Output
	for _, o := range s.Outputs {
		p, keep := byTitle[o.TitleID]
		if !keep {
			job.logf("not importing %s, file kept at %s", filepath.Base(o.Path), o.Path)
			continue
		}
		dest, err := destPath(cfg, job.rt, s, p, filepath.Ext(o.Path), bluray)
		if err != nil {
			return err
		}
		if dest != o.Path {
			if _, err := os.Stat(dest); err == nil {
				return fmt.Errorf("%s already exists", dest)
			}
			if err := mkdirAll(filepath.Dir(dest), os.FileMode(cfg.Output.DirMode)); err != nil {
				return err
			}
			if err := os.Rename(o.Path, dest); err != nil {
				return fmt.Errorf("rename %s: %w", filepath.Base(o.Path), err)
			}
			undo = append(undo, [2]string{o.Path, dest})
			emptied = append(emptied, filepath.Dir(o.Path))
			job.logf("renamed %s → %s", filepath.Base(o.Path), filepath.Base(dest))
			o.Path = dest
		}
		o.Import = ""
		outs = append(outs, o)
	}
	if len(outs) == 0 {
		return errors.New("no files to import")
	}
	for _, dir := range emptied {
		removeEmptyUpTo(dir, filepath.Join(cfg.Output.Path, cfg.Arr.StagingSubdir))
	}
	job.set(func(j *Job) {
		j.Outputs = outs
		if !keepWarnings {
			j.Warnings = nil
		}
	})
	return nil
}

// matchOf is the confirmed match to remember for a disc.
func matchOf(s Job) store.DiscMatch {
	id := s.Identity
	m := store.DiscMatch{Kind: string(id.Kind), Title: id.Title, Year: id.Year, TMDBID: id.TMDBID, TVDBID: id.TVDBID, Season: id.Season, Disc: id.Disc, Episodes: map[int]int{}}
	for _, p := range s.Selection.Picks {
		if p.Extra == "" {
			m.Episodes[p.Title.ID] = p.Episode
		}
	}
	if id.Kind == metadata.KindMovie {
		m.Editions = map[int]string{}
		for _, i := range mainPickAt(s.Selection) {
			m.Editions[s.Selection.Picks[i].Title.ID] = s.Selection.Picks[i].Edition
		}
	}
	if s.Part != nil {
		m.Part, m.Parts = s.Part.Number, s.Part.Total
	}
	if len(s.Labels) > 0 {
		m.Labels, _ = json.Marshal(s.Labels)
	}
	return m
}

// confirmedIdentity turns a remembered match into the disc's identity.
func confirmedIdentity(dm store.DiscMatch, hint metadata.Hint) *metadata.Identity {
	return &metadata.Identity{Kind: metadata.Kind(dm.Kind), Title: dm.Title, Year: dm.Year, TMDBID: dm.TMDBID, TVDBID: dm.TVDBID,
		Season: dm.Season, Disc: dm.Disc, Confidence: 1, Source: sourceManual, Hint: hint}
}

// confirmedEntries are a remembered match's titles in catalogue form.
func confirmedEntries(dm store.DiscMatch) map[int]selector.CatalogEntry {
	out := map[int]selector.CatalogEntry{}
	for tid, ep := range dm.Episodes {
		if dm.Kind == string(metadata.KindMovie) {
			out[tid] = selector.CatalogEntry{Type: "MainMovie"}
		} else {
			out[tid] = selector.CatalogEntry{Type: "Episode", Season: dm.Season, Episode: ep}
		}
	}
	return out
}

// LookupResult is one candidate for the review form's title search.
type LookupResult struct {
	Kind   metadata.Kind `json:"kind"`
	Title  string        `json:"title"`
	Year   int           `json:"year,omitempty"`
	TMDBID int           `json:"tmdb_id,omitempty"`
	TVDBID int           `json:"tvdb_id,omitempty"`
	// Runtime is the length of the movie, or of a usual episode; Seasons
	// how many a show has. 0 when the app does not say.
	Runtime time.Duration `json:"runtime,omitempty"`
	Seasons int           `json:"seasons,omitempty"`
}

// SearchText is what to search for: a disc's label has no spaces.
func SearchText(q string) string {
	if q = strings.TrimSpace(q); !strings.Contains(q, " ") {
		q = strings.ReplaceAll(q, "_", " ")
	}
	return q
}

// LookupAll searches Radarr and Sonarr at once, the titles that are exactly
// what was typed first. An app that cannot be asked does not hide what the
// other found: why says what is missing.
func (m *Manager) LookupAll(ctx context.Context, q string) (out []LookupResult, why []string, err error) {
	q = SearchText(q)
	type answer struct {
		list []LookupResult
		err  error
	}
	rt := m.rt.Load()
	kinds := map[metadata.Kind]bool{metadata.KindMovie: rt.radarr != nil, metadata.KindTV: rt.sonarr != nil}
	if !kinds[metadata.KindMovie] && !kinds[metadata.KindTV] {
		return nil, nil, errors.New("Radarr and Sonarr are not configured")
	}
	ask := func(kind metadata.Kind) chan answer {
		c := make(chan answer, 1)
		if !kinds[kind] {
			c <- answer{}
			return c
		}
		go func() {
			list, err := m.Lookup(ctx, kind, q)
			c <- answer{list, err}
		}()
		return c
	}
	movies, shows := ask(metadata.KindMovie), ask(metadata.KindTV)
	a, b := <-movies, <-shows
	if a.err != nil {
		why = append(why, "Radarr unavailable: "+a.err.Error())
	}
	if b.err != nil {
		why = append(why, "Sonarr unavailable: "+b.err.Error())
	}
	for i := range max(len(a.list), len(b.list)) {
		if i < len(a.list) {
			out = append(out, a.list[i])
		}
		if i < len(b.list) {
			out = append(out, b.list[i])
		}
	}
	base, _ := metadata.SplitEdition(q)
	exact := func(r LookupResult) bool {
		return strings.EqualFold(r.Title, q) || r.Kind == metadata.KindMovie && strings.EqualFold(r.Title, base)
	}
	sort.SliceStable(out, func(i, j int) bool { return exact(out[i]) && !exact(out[j]) })
	return out, why, nil
}

// Lookup searches Sonarr (tv) or Radarr (movie) for the review form.
func (m *Manager) Lookup(ctx context.Context, kind metadata.Kind, q string) ([]LookupResult, error) {
	rt := m.rt.Load()
	client, name := rt.radarr, "Radarr"
	if kind == metadata.KindTV {
		client, name = rt.sonarr, "Sonarr"
	}
	if client == nil {
		return nil, errors.New(name + " is not configured")
	}
	items, err := client.Lookup(ctx, q)
	if base, edition := metadata.SplitEdition(q); kind == metadata.KindMovie && edition != "" && err == nil {
		// The movie is listed without its edition, and comes first.
		plain, err := client.Lookup(ctx, base)
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			if !slices.ContainsFunc(plain, func(p arr.Item) bool { return p.TMDBID == it.TMDBID }) {
				plain = append(plain, it)
			}
		}
		items = plain
	}
	if err != nil {
		return nil, err
	}
	out := make([]LookupResult, 0, len(items))
	for i, it := range items {
		if i == 15 {
			break
		}
		seasons := 0
		for _, s := range it.Seasons {
			if s.Number > 0 { // 0 is the specials
				seasons++
			}
		}
		out = append(out, LookupResult{Kind: kind, Title: it.Title, Year: it.Year, TMDBID: it.TMDBID, TVDBID: it.TVDBID, Runtime: it.Runtime, Seasons: seasons})
	}
	return out, nil
}

// DiscordAction carries out a button pressed on a Discord message
// ("mr:<action>:<argument>"), or an option picked in a menu (values), and
// says what happened, for the message. An import can take hours; the message
// says until then that it is being processed.
func (m *Manager) DiscordAction(_ context.Context, customID string, values ...string) string {
	out := ""
	if _, err := m.Background(-1, func(ctx context.Context) { out = m.discordAction(ctx, customID, values...) }); err != nil {
		return "Failed: " + err.Error()
	}
	return out
}

func (m *Manager) discordAction(ctx context.Context, customID string, values ...string) string {
	parts := strings.SplitN(customID, ":", 3)
	if len(parts) != 3 || parts[0] != "mr" {
		return "Unknown action"
	}
	action, arg := parts[1], parts[2]
	switch action {
	case "title":
		// The form opens instead (DiscordModal); this is a disc it cannot
		// be offered for.
		return m.titleUnavailable(arg)
	case "titlepick":
		if len(values) == 0 {
			return "Nothing selected"
		}
		return m.discordPickTitle(ctx, arg, values[0])
	case "approve":
		j, err := m.ApproveReview(ctx, arg, nil)
		if err != nil {
			return "Import failed: " + err.Error()
		}
		imported := 0
		for _, o := range j.Outputs {
			if o.Import == "imported" {
				imported++
			}
		}
		if len(j.Warnings) > 0 {
			return fmt.Sprintf("Imported %d of %d: %s", imported, len(j.Outputs), strings.Join(j.Warnings, "; "))
		}
		if imported == 0 { // no Radarr or Sonarr: straight into the library
			return "✅ Approved"
		}
		return fmt.Sprintf("✅ Imported %d title(s)", imported)
	case "retry":
		j, err := m.RetryImport(ctx, arg)
		if err != nil {
			return "Retry failed: " + err.Error()
		}
		if onlyHeld(j) {
			return "Not imported: " + strings.Join(j.Warnings, "; ")
		}
		if importFailed(j) {
			return "Import failed: " + strings.Join(j.Warnings, "; ")
		}
		return "✅ Imported"
	case "redeliver":
		if _, err := m.RetryDelivery(arg); err != nil {
			return "Copy failed: " + err.Error()
		}
		return "📦 Copying to library"
	case "discard":
		if err := m.DiscardReview(arg); err != nil {
			return "Discard failed: " + err.Error()
		}
		return "Discarded. Files kept in staging."
	case "cancel":
		if err := m.Cancel(arg); err != nil {
			return "Cancel failed: " + err.Error()
		}
		return "Cancelled"
	case "eject":
		if err := m.Eject("/dev/" + filepath.Base(arg)); err != nil {
			return "Eject failed: " + err.Error()
		}
		return "Ejected"
	}
	return "Unknown action"
}
