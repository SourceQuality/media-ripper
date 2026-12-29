package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/sourcequality/media-ripper/internal/drive"
	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/selector"
	"github.com/sourcequality/media-ripper/internal/store"
)

// Manual mode: a scanned disc stays in the drive while a person labels
// what each title is, with previews, then chooses to rip it, keep it for
// TheDiscDB only, or eject it.

// Title kinds a person can give.
const (
	LabelMain    = "main"    // the feature (Name: its cut, e.g. "Extended")
	LabelEpisode = "episode" // Season/Episode
	LabelExtra   = "extra"   // Name: what it is
	LabelTrailer = "trailer" // Name: what it advertises
	LabelSkip    = "skip"    // nothing worth keeping
)

// TitleLabel is what one title of a disc is.
type TitleLabel struct {
	TitleID  int           `json:"title_id"`
	Duration time.Duration `json:"duration"`
	Kind     string        `json:"kind"`
	Name     string        `json:"name,omitempty"`
	// Category of an extra: featurette (default), behind-the-scenes,
	// deleted-scene, interview, scene, short or other.
	Category string `json:"category,omitempty"`
	Season   int    `json:"season,omitempty"`
	Episode  int    `json:"episode,omitempty"`
	// EpisodeEnd is the last episode of a title that holds several.
	EpisodeEnd int  `json:"episode_end,omitempty"`
	Rip        bool `json:"rip"`
	// Guess says where an offered label came from; empty once a person
	// has labelled the title.
	Guess string `json:"guess,omitempty"`
}

// LabelDecision is what a person decided for a disc being labelled.
type LabelDecision struct {
	Action string       `json:"action"` // rip | contribute | eject
	Labels []TitleLabel `json:"labels"`
	// Identity corrects what the disc is; nil keeps the identification.
	Identity *ReviewEdit `json:"identity,omitempty"`
	// removed: nobody decided, the disc is out. replaced: another one is in.
	removed, replaced bool
}

const discRemoved = "disc removed before labeling"

// extraFolders are the library folders Plex and Jellyfin read extras from.
var extraFolders = map[string]string{
	"featurette": "Featurettes", "behind-the-scenes": "Behind The Scenes", "deleted-scene": "Deleted Scenes",
	"interview": "Interviews", "scene": "Scenes", "short": "Shorts", "other": "Other",
}

// extraFolder is where a ripped extra or trailer goes.
func extraFolder(l TitleLabel) string {
	if l.Kind == LabelTrailer {
		return "Trailers"
	}
	if f, ok := extraFolders[l.Category]; ok {
		return f
	}
	return "Featurettes"
}

// labelsOf are the labels remembered with a disc.
func labelsOf(dm store.DiscMatch) []TitleLabel {
	var ls []TitleLabel
	if len(dm.Labels) == 0 || json.Unmarshal(dm.Labels, &ls) != nil {
		return nil
	}
	return ls
}

// editOf is a remembered match as the correction it came from.
func editOf(dm store.DiscMatch) *ReviewEdit {
	return &ReviewEdit{Kind: metadata.Kind(dm.Kind), Title: dm.Title, Year: dm.Year, TMDBID: dm.TMDBID, TVDBID: dm.TVDBID, Season: dm.Season, Part: dm.Part, Parts: dm.Parts}
}

// trailerMax is the longest a title is offered as a trailer.
const trailerMax = 3*time.Minute + 30*time.Second

// guessLabels offers a label for every title: the selection's picks as
// they are, the rest by length, or what a person said for this disc last
// time.
func (m *Manager) guessLabels(job *Job, disc *makemkv.Disc, sel *selector.Selection) []TitleLabel {
	s := job.Snapshot()
	picks := map[int]selector.Pick{}
	var main time.Duration
	if sel != nil {
		for _, p := range sel.Picks {
			picks[p.Title.ID] = p
			if p.Title.Duration > main {
				main = p.Title.Duration
			}
		}
	}
	versions := map[int]selector.Skipped{} // of episodes that another title is selected for
	if sel != nil {
		for _, k := range sel.Skipped {
			if k.Episode > 0 {
				versions[k.TitleID] = k
			}
		}
	}
	if p, ok := m.longestAsMovie(job, disc, sel); ok {
		picks[p.Title.ID], main = p, p.Title.Duration
	}
	saved := map[int]TitleLabel{}
	if dm, ok := m.deps.Store.DiscMatch(s.Fingerprint); ok {
		for _, l := range labelsOf(dm) {
			saved[l.TitleID] = l
		}
	}
	var out []TitleLabel
	for _, t := range disc.Titles {
		l := TitleLabel{TitleID: t.ID, Duration: t.Duration}
		if prev, ok := saved[t.ID]; ok && absDur(prev.Duration-t.Duration) < 2*time.Second {
			prev.Guess = "previous label"
			out = append(out, prev)
			continue
		}
		p, picked := picks[t.ID]
		switch {
		case picked && p.Episode > 0:
			l.Kind, l.Season, l.Episode, l.Name, l.Rip, l.Guess = LabelEpisode, p.Season, p.Episode, p.EpisodeTitle, true, p.Reason
		case picked:
			l.Kind, l.Name, l.Rip, l.Guess = LabelMain, p.Edition, true, p.Reason
		case versions[t.ID].Episode > 0:
			v := versions[t.ID]
			l.Kind, l.Season, l.Episode, l.Name, l.Guess = LabelEpisode, v.Season, v.Episode, v.EpisodeTitle, v.Reason
		case main > 0 && t.Duration > main*9/10:
			l.Kind, l.Guess = LabelSkip, "same length as the main movie"
		case t.Duration <= trailerMax:
			l.Kind, l.Guess = LabelTrailer, "trailer length"
		default:
			l.Kind, l.Guess = LabelExtra, "not selected"
		}
		out = append(out, l)
	}
	return out
}

// longestAsMovie is the title to offer as the movie when none was selected: the
// longest that is long enough, unless the disc is a show's or a catalogue says
// that the title is something else.
func (m *Manager) longestAsMovie(job *Job, disc *makemkv.Disc, sel *selector.Selection) (selector.Pick, bool) {
	id := metadata.Identity{Kind: metadata.KindMovie}
	if had := job.Snapshot().Identity; had != nil {
		if had.Kind == metadata.KindTV {
			return selector.Pick{}, false
		}
		id.Runtime = had.Runtime
	}
	if sel != nil && len(sel.Picks) > 0 {
		return selector.Pick{}, false
	}
	movie, err := selector.Select(disc, &id, m.selectOptions(job.rt.cfg, job.Fingerprint, &id))
	if err != nil {
		return selector.Pick{}, false
	}
	p := movie.Picks[0]
	if sel != nil && slices.ContainsFunc(sel.Skipped, func(s selector.Skipped) bool { return s.TitleID == p.Title.ID && s.Listed }) {
		return selector.Pick{}, false
	}
	return p, true
}

func absDur(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

// labelTick is how often a disc that waits for labels is looked at.
var labelTick = 2 * time.Second

// waitForLabels holds the scanned disc until a person decides. Taking the
// disc out counts as ejecting it. It reports false when the job is
// cancelled, the service stops or the drive is back under another name.
func (m *Manager) waitForLabels(ctx context.Context, d drive.Drive, job *Job, disc *makemkv.Disc, sel *selector.Selection) (LabelDecision, bool) {
	labels := m.guessLabels(job, disc, sel) // reads the job: not under its lock
	job.set(func(j *Job) { j.Labels = labels })
	// Ready for the decision before anyone can see that it is wanted.
	ch := make(chan LabelDecision, 1)
	m.mu.Lock()
	if m.labelWait == nil {
		m.labelWait = map[string]chan LabelDecision{}
	}
	m.labelWait[job.ID] = ch
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.labelWait, job.ID)
		m.mu.Unlock()
	}()
	job.setStage(StageLabelling, "waiting for labels")
	_ = d.Lock(false) // the tray opens if you change your mind
	job.rt.notifier.Send(ctx, m.event(job, "label"))
	thumbs, stopThumbs := context.WithCancel(ctx)
	go m.makeThumbnails(thumbs, job)
	// Whatever is decided, the disc is free of previews afterwards.
	defer m.stopPreviews()
	defer stopThumbs()
	r, _ := m.runner(job.Drive)
	tick := time.NewTicker(labelTick)
	defer tick.Stop()
	var held *LabelDecision // until it is known which disc is in
	away := false           // the disc was out of sight, and may be another one now
	// look reports how the wait ends, if it does.
	look := func() (LabelDecision, bool) {
		st, err := d.Status()
		if err != nil || st != drive.DiscOK {
			away = true
		}
		switch {
		case err != nil:
			if held != nil && held.Action == "rip" && driveGone(err) {
				return *held, true // the rip fails, and runs again when the drive is back
			}
		case st == drive.DiscOK:
			if away {
				fp, _, err := d.Fingerprint()
				if err != nil {
					break
				}
				if fp != job.Fingerprint {
					return LabelDecision{Action: "eject", removed: true, replaced: true}, true
				}
				away = false
			}
			if held != nil {
				return *held, true
			}
		case (st == drive.TrayOpen || st == drive.NoDisc) && (r == nil || r.settled()):
			return LabelDecision{Action: "eject", removed: true}, true
		}
		return LabelDecision{}, false
	}
	for {
		select {
		case dec := <-ch:
			held = &dec
		case <-ctx.Done():
			return LabelDecision{}, false
		case <-tick.C:
			if (held == nil || held.Action == "contribute") && r != nil && !r.present() && m.servedElsewhere(r) {
				job.set(func(j *Job) { j.moved = true })
				return LabelDecision{}, false
			}
		}
		dec, over := look()
		if !over && held != nil && held.Action == "eject" {
			dec, over = *held, true
		}
		if over {
			// Out of labelling first: no new preview starts after this.
			job.setStage(StageSelecting, "processing")
			return dec, true
		}
		if held != nil {
			job.setStage(StageLabelling, "waiting for drive")
		}
	}
}

// labelsBefore is what a person decided for a disc whose job was cut short,
// if it still has the same titles.
func labelsBefore(cut *Job, disc *makemkv.Disc) (LabelDecision, bool) {
	if cut == nil || !cut.Labelled || cut.Identity == nil || selectionBefore(cut, disc) == nil {
		return LabelDecision{}, false
	}
	id := cut.Identity
	edit := &ReviewEdit{Kind: id.Kind, Title: id.Title, Year: id.Year, TMDBID: id.TMDBID, TVDBID: id.TVDBID, Season: id.Season, Part: -1}
	if cut.Part != nil {
		edit.Part, edit.Parts = cut.Part.Number, cut.Part.Total
	}
	return LabelDecision{Action: "rip", Labels: cut.Labels, Identity: edit}, true
}

// SubmitLabels hands a person's decision to a disc waiting to be labelled.
func (m *Manager) SubmitLabels(id string, dec LabelDecision) error {
	m.mu.Lock()
	ch := m.labelWait[id]
	m.mu.Unlock()
	job := m.recentJob(id)
	if ch == nil || job == nil {
		return errors.New("disc is not waiting for labels")
	}
	if err := checkLabels(job.Snapshot(), &dec); err != nil {
		return err
	}
	select {
	case ch <- dec:
		return nil
	default:
		return errors.New("already processing")
	}
}

func checkLabels(s Job, dec *LabelDecision) error {
	switch dec.Action {
	case "rip", "contribute", "eject":
	default:
		return fmt.Errorf("unknown action %q", dec.Action)
	}
	known := map[int]bool{}
	for _, l := range s.Labels {
		known[l.TitleID] = true
	}
	ripping, episodes := 0, map[int]bool{}
	for i := range dec.Labels {
		l := &dec.Labels[i]
		if !known[l.TitleID] {
			return fmt.Errorf("title %d is not on this disc", l.TitleID)
		}
		switch l.Kind {
		case LabelMain, LabelTrailer:
		case LabelSkip:
			l.Rip = false
		case LabelExtra:
			if _, ok := extraFolders[l.Category]; l.Category != "" && !ok {
				return fmt.Errorf("title %d: unknown extra category %q", l.TitleID, l.Category)
			}
		case LabelEpisode:
			if l.Rip && (l.Season <= 0 || l.Episode <= 0) {
				return fmt.Errorf("title %d needs a season and episode number", l.TitleID)
			}
			if l.Rip && dec.Action == "rip" { // all go in as one season
				if episodes[l.Episode] {
					return fmt.Errorf("episode %d is selected twice", l.Episode)
				}
				episodes[l.Episode] = true
			}
		default:
			return fmt.Errorf("title %d: unknown kind %q", l.TitleID, l.Kind)
		}
		l.Name, l.Guess = strings.TrimSpace(l.Name), ""
		if l.Rip {
			ripping++
		}
	}
	if dec.Action == "rip" && ripping == 0 {
		return errors.New("select at least one title")
	}
	return nil
}

// applyLabels turns a person's labels into the disc's selection, and
// remembers them for the next time this disc goes in.
func (m *Manager) applyLabels(job *Job, disc *makemkv.Disc, dec LabelDecision) (*selector.Selection, error) {
	if err := m.labelSelection(job, disc, dec); err != nil {
		return nil, err
	}
	job.set(func(j *Job) { j.Labelled = true })
	s := job.Snapshot()
	if err := m.deps.Store.SetDiscMatch(s.Fingerprint, matchOf(s)); err != nil {
		m.log.Warn("remember labels", "err", err)
	}
	job.logf("labeled manually, ripping %d title(s)", len(s.Selection.Picks))
	return s.Selection, nil
}

// notSelected is why a title without a name was left out by a person.
const notSelected = "not selected"

// labelSelection gives a job the identity and the titles that a person's
// labels say. An episode that keeps its number keeps its name.
func (m *Manager) labelSelection(job *Job, disc *makemkv.Disc, dec LabelDecision) error {
	s := job.Snapshot()
	edit := dec.Identity
	if edit == nil {
		if s.Identity == nil || !s.Identity.Identified() {
			return errors.New("select a title for the disc")
		}
		id := s.Identity
		edit = &ReviewEdit{Kind: id.Kind, Title: id.Title, Year: id.Year, TMDBID: id.TMDBID, TVDBID: id.TVDBID, Season: id.Season}
	}
	if err := validPart(edit); err != nil {
		return err
	}
	byID := map[int]*makemkv.Title{}
	for _, t := range disc.Titles {
		byID[t.ID] = t
	}
	before := map[int]selector.Pick{}
	if s.Selection != nil && s.Identity != nil && s.Identity.Kind == metadata.KindTV && edit.Kind == metadata.KindTV && sameSeries(s.Identity, *edit) {
		for _, p := range s.Selection.Picks {
			before[p.Title.ID] = p
		}
	}
	labels := slices.Clone(dec.Labels)
	base := selector.Selection{Kind: edit.Kind}
	edit.Episodes = map[int]int{}
	next := 0
	ends := map[int]int{} // by title
	var extras []selector.Pick
	for i, l := range labels {
		t := byID[l.TitleID]
		if t == nil {
			continue
		}
		labels[i].Duration = t.Duration // told apart by it from another disc's
		if !l.Rip {
			why := notSelected
			if l.Name != "" {
				why = fmt.Sprintf("labeled %s: %s", l.Kind, l.Name)
			}
			base.Skipped = append(base.Skipped, selector.Skipped{TitleID: t.ID, Duration: t.Duration, Reason: why})
			continue
		}
		if l.Kind == LabelExtra || l.Kind == LabelTrailer {
			extras = append(extras, selector.Pick{Title: t, Reason: "labeled manually", Extra: extraFolder(l), ExtraName: l.Name})
			continue
		}
		p := selector.Pick{Title: t, Reason: "labeled manually"}
		if l.Kind == LabelMain {
			p.Edition = metadata.CleanEdition(l.Name)
		}
		base.Picks = append(base.Picks, p)
		edit.Episodes[t.ID] = l.Episode
		if l.Kind == LabelEpisode {
			if edit.Season <= 0 {
				edit.Season = l.Season
			}
			if was := before[t.ID]; was.Season == l.Season && was.Episode == l.Episode {
				labels[i].EpisodeEnd = was.EpisodeEnd
			}
			if labels[i].EpisodeEnd > l.Episode {
				ends[t.ID] = labels[i].EpisodeEnd
			}
			next = max(next, l.Episode+1, ends[t.ID]+1)
		}
	}
	if len(base.Picks) == 0 && len(extras) == 0 {
		return errors.New("no title to rip")
	}
	if edit.Kind == "" {
		edit.Kind = metadata.KindMovie
		if next > 0 {
			edit.Kind = metadata.KindTV
		}
	}
	if len(base.Picks) > 0 {
		job.set(func(j *Job) { j.Selection = &base })
		if err := applyEdit(job, edit); err != nil {
			return err
		}
	} else { // only extras: the disc's identity, as given
		if strings.TrimSpace(edit.Title) == "" {
			return errors.New("select a title for the disc")
		}
		id := metadata.Identity{Kind: edit.Kind, Title: edit.Title, Year: edit.Year, TMDBID: edit.TMDBID, TVDBID: edit.TVDBID, Season: edit.Season, Confidence: 1, Source: sourceManual}
		if s.Identity != nil {
			id.Disc, id.Hint = s.Identity.Disc, s.Identity.Hint
		}
		job.set(func(j *Job) { j.Identity, j.Selection, j.Part = &id, &base, nil })
	}
	job.set(func(j *Job) {
		if len(base.Picks) != 1 {
			j.Part = nil // several cuts, or only extras
		}
		j.Labels = labels
		if next > 0 {
			j.Selection.NextEpisode = next
		}
		sort.SliceStable(j.Selection.Picks, func(a, b int) bool { return j.Selection.Picks[a].Episode < j.Selection.Picks[b].Episode })
		for i, p := range j.Selection.Picks {
			j.Selection.Picks[i].EpisodeEnd = ends[p.Title.ID]
			if was := before[p.Title.ID]; was.Episode > 0 && was.Season == p.Season && was.Episode == p.Episode {
				if was.EpisodeTitle != "" {
					j.Selection.Picks[i].EpisodeTitle = was.EpisodeTitle
				}
			}
		}
		// The feature and episodes first; extras after them.
		j.Selection.Picks = append(j.Selection.Picks, extras...)
	})
	return nil
}
