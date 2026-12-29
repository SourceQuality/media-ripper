package pipeline

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/selector"
	"github.com/sourcequality/media-ripper/internal/store"
)

// A review ends with an import, or without one: discarded, or waiting for the
// disc because a title that is wanted was not ripped. The files stay in
// staging, the disc's page can still import them, and the disc is ripped
// again when it goes back in.

// reviewable reports whether a finished disc's titles can be sorted out from
// its record: it was discarded, or none of its files went into the library as
// the movie or an episode.
func reviewable(s Job) bool {
	switch s.Stage {
	case StageDiscarded:
	case StageDone:
		if s.Contribute || s.DryRun || s.Part != nil || s.Fingerprint == "" || slices.ContainsFunc(s.Outputs, func(o Output) bool { return o.Extra == "" && o.Import == "" }) {
			return false
		}
	default:
		return false
	}
	return s.Selection != nil && len(s.Outputs) > 0 &&
		!slices.ContainsFunc(s.Outputs, func(o Output) bool { return o.settled() })
}

// titlesOnDisk are the titles whose files are still where the job has them,
// extras among them.
func titlesOnDisk(s Job) map[int]bool {
	out := map[int]bool{}
	for _, o := range s.Outputs {
		if o.settled() {
			continue
		}
		if _, err := os.Stat(o.Path); !errors.Is(err, os.ErrNotExist) {
			out[o.TitleID] = true
		}
	}
	return out
}

// MissingTitles lists the ripped titles of a disc whose files are gone, for
// its review.
func (m *Manager) MissingTitles(id string) ([]int, error) {
	s, ok := m.review(id)
	if !ok {
		if s, ok = m.Record(id); !ok {
			return nil, errors.New("disc not found")
		}
	}
	var there map[int]bool
	if !m.lookAtLibrary(func() { there = titlesOnDisk(s) }) {
		return nil, errors.New("library folder is not responding")
	}
	gone := []int{}
	for _, o := range s.Outputs {
		if !there[o.TitleID] && !slices.Contains(gone, o.TitleID) {
			gone = append(gone, o.TitleID)
		}
	}
	return gone, nil
}

// needsDisc is why a review cannot be imported: these titles have no file.
type needsDisc []string

func (n needsDisc) Error() string { return "not ripped: " + strings.Join(n, ", ") }

const reinsert = "reinsert the disc to rip "

// awaitDisc remembers what a person said a disc is, for when it goes back in
// to have the missing titles ripped. was is the job as it was before.
func (m *Manager) awaitDisc(now, was Job, missing needsDisc) (Job, error) {
	if was.Fingerprint == "" {
		return Job{}, errors.New("disc has no fingerprint")
	}
	dm := matchOf(now)
	dm.Rerip = true
	m.endPause(workDir(m.Config(), &was), nil) // it was of the earlier title
	if err := m.deps.Store.SetDiscMatch(was.Fingerprint, dm); err != nil {
		return Job{}, err
	}
	a, b := was.Identity, now.Identity
	same := a != nil && a.Kind == metadata.KindTV && b.Kind == metadata.KindTV && seriesKey(a) == seriesKey(b) && a.Season == b.Season
	s, err := m.endReview(was, fmt.Sprintf("%s%s as %s", reinsert, strings.Join(missing, ", "), displayTitleSnap(now)), !same)
	if err != nil {
		return Job{}, err
	}
	// The season goes on after the episodes that this disc was just given.
	if next := now.Selection.NextEpisode; b.Kind == metadata.KindTV && next > m.deps.Store.NextEpisode(seriesKey(b), b.Season) {
		if err := m.deps.Store.SetNextEpisode(seriesKey(b), b.Season, next, b.Disc); err != nil {
			m.log.Warn("record series progress", "job", s.ID, "err", err)
		}
	}
	return s, nil
}

// endReview records that a disc was not imported, with a warning if there is
// more to say, and accepts the disc again. uncount: its episodes are not that.
// The caller has claimed the job.
func (m *Manager) endReview(s Job, warning string, uncount bool) (Job, error) {
	s.Stage, s.Message = StageDiscarded, "discarded" // nor is its import tried again
	s.Warnings = slices.DeleteFunc(slices.Clone(s.Warnings), func(w string) bool { return strings.HasPrefix(w, reinsert) })
	if warning != "" {
		s.Warnings = append(s.Warnings, warning)
	}
	if err := m.record(s); err != nil {
		return Job{}, err
	}
	if err := m.deps.Store.DeleteReview(s.ID); err != nil {
		return Job{}, err
	}
	m.forgetStills(s.ID)
	m.refreshRecent(s)
	m.takeAgain([]Job{s}, uncount)
	return s, nil
}

// record rewrites a job's history record, in its place.
func (m *Manager) record(s Job) error {
	changed, err := m.deps.Store.UpdateHistory(func(id string, _ json.RawMessage) any {
		if id != s.ID {
			return nil
		}
		return historyRecord(s)
	})
	if err == nil && len(changed) == 0 {
		err = m.deps.Store.AppendHistory(historyRecord(s))
	}
	return err
}

// takeAgain has discarded discs ripped when they go back in, and their
// seasons go on where they did before them if uncount is set. Newest first.
func (m *Manager) takeAgain(discs []Job, uncount bool) {
	h, err := m.deps.Store.History(0)
	if err != nil {
		m.log.Warn("accept discarded discs again", "err", err)
		return
	}
	done := map[string]bool{} // another rip of the disc went through
	for _, raw := range h {
		var j Job
		if json.Unmarshal(raw, &j) == nil && j.Stage == StageDone && !j.Contribute {
			done[j.Fingerprint] = true
		}
	}
	var fps []string
	for _, s := range discs {
		if s.Fingerprint == "" || done[s.Fingerprint] {
			continue
		}
		fps = append(fps, s.Fingerprint)
		if uncount {
			m.uncountEpisodes(s)
		}
	}
	if len(fps) == 0 {
		return
	}
	if err := m.deps.Store.ForgetDisc(fps...); err != nil {
		m.log.Warn("accept discarded discs again", "err", err)
	}
}

// uncountEpisodes takes back what countEpisodes noted for a disc, unless the
// season has gone on since.
func (m *Manager) uncountEpisodes(s Job) {
	if s.Selection == nil || s.Identity == nil || s.Identity.Kind != metadata.KindTV || s.Selection.NextEpisode <= 0 {
		return
	}
	first := 0
	for _, p := range s.Selection.Picks {
		if p.Extra == "" && p.Season == s.Identity.Season && p.Episode > 0 && (first == 0 || p.Episode < first) {
			first = p.Episode
		}
	}
	series, season := seriesKey(s.Identity), s.Identity.Season
	if first == 0 || m.deps.Store.NextEpisode(series, season) != s.Selection.NextEpisode {
		return
	}
	if err := m.deps.Store.SetNextEpisode(series, season, first, max(s.Identity.Disc-1, 0)); err != nil {
		m.log.Warn("record series progress", "job", s.ID, "err", err)
	}
}

// closeOldReviews marks the discs as discarded that up to v0.27 were left as
// waiting for a review that no longer existed.
func (m *Manager) closeOldReviews() {
	open := map[string]bool{}
	for _, j := range m.reviewRecords() {
		open[j.ID] = true
	}
	var closed []Job
	if _, err := m.deps.Store.UpdateHistory(func(id string, raw json.RawMessage) any {
		var j Job
		if open[id] || json.Unmarshal(raw, &j) != nil || j.Stage != StageReview {
			return nil
		}
		j.Stage = StageDiscarded
		closed = append(closed, j)
		return historyRecord(j)
	}); err != nil {
		m.log.Warn("close old reviews", "err", err)
		return
	}
	if len(closed) == 0 {
		return
	}
	slices.SortFunc(closed, func(a, b Job) int { return b.StartedAt.Compare(a.StartedAt) })
	m.takeAgain(closed, true)
	for _, j := range closed {
		m.log.Info("review was discarded; the disc can be ripped again", "job", j.ID, "title", displayTitleSnap(j))
	}
}

// applyReviewLabels rewrites a finished job by what a person said each of its
// titles is. It fails with needsDisc when one they want has no file.
func (m *Manager) applyReviewLabels(job *Job, e ReviewEdit) error {
	if err := validEdit(&e); err != nil {
		return err
	}
	s := job.Snapshot()
	disc := m.discOf(s)
	if disc == nil {
		return errors.New("title list missing")
	}
	known := Job{}
	for _, t := range disc.Titles {
		known.Labels = append(known.Labels, TitleLabel{TitleID: t.ID})
	}
	dec := LabelDecision{Action: "rip", Labels: saidLabels(s, e.Labels), Identity: &e}
	for i := range dec.Labels {
		if dec.Labels[i].Kind == LabelEpisode {
			dec.Labels[i].Season = e.Season // the disc's
		}
	}
	if e.Kind == metadata.KindMovie {
		if i := slices.IndexFunc(dec.Labels, func(l TitleLabel) bool { return l.Rip && l.Kind == LabelEpisode }); i >= 0 {
			return fmt.Errorf("title %d is set as an episode of a movie", dec.Labels[i].TitleID)
		}
	}
	if err := checkLabels(known, &dec); err != nil {
		return err
	}
	for _, l := range dec.Labels {
		if l.Rip && l.Kind == LabelMain && e.Kind == metadata.KindTV {
			return fmt.Errorf("title %d is set as the movie of a TV show", l.TitleID)
		}
	}
	if err := m.labelSelection(job, disc, dec); err != nil {
		return err
	}
	job.set(func(j *Job) {
		j.Selection.Skipped = keepReasons(j.Selection, s.Selection)
		j.Catalog, j.CatalogMatched, j.CatalogCompared = "", 0, 0
	})
	there := titlesOnDisk(s)
	var missing needsDisc
	for _, p := range job.Snapshot().Selection.Picks {
		if !there[p.Title.ID] {
			missing = append(missing, fmt.Sprintf("title %d", p.Title.ID))
		}
	}
	switch {
	case len(missing) == 0:
		return nil
	case !e.Rerip:
		return fmt.Errorf("file not found: %s", strings.Join(missing, ", "))
	}
	return missing
}

// saidLabels are the labels that say something. The form lists every title:
// one that is left out without a name or a number keeps the label it had.
func saidLabels(s Job, labels []TitleLabel) []TitleLabel {
	had, picked := map[int]TitleLabel{}, map[int]bool{}
	for _, l := range s.Labels {
		l.Rip = false
		had[l.TitleID] = l
	}
	if s.Selection != nil {
		for _, p := range s.Selection.Picks {
			picked[p.Title.ID] = true
		}
	}
	var out []TitleLabel
	listed := map[int]bool{}
	for _, l := range labels {
		listed[l.TitleID] = true
		if !l.Rip && strings.TrimSpace(l.Name) == "" && l.Episode == 0 {
			old, ok := had[l.TitleID]
			switch {
			case ok:
				l = old
			case picked[l.TitleID]:
				l = TitleLabel{TitleID: l.TitleID, Kind: LabelSkip}
			default:
				continue
			}
		}
		out = append(out, l)
	}
	for _, l := range s.Labels {
		if !listed[l.TitleID] {
			out = append(out, had[l.TitleID])
		}
	}
	return out
}

// keepReasons is why titles were left out: as was said before, where nobody
// has said anything new.
func keepReasons(now, before *selector.Selection) []selector.Skipped {
	if before == nil {
		return now.Skipped
	}
	said := map[int]string{}
	for _, s := range now.Skipped {
		said[s.TitleID] = s.Reason
	}
	picked := map[int]bool{}
	for _, p := range now.Picks {
		picked[p.Title.ID] = true
	}
	var out []selector.Skipped
	listed := map[int]bool{}
	for _, s := range before.Skipped {
		if picked[s.TitleID] || listed[s.TitleID] {
			continue
		}
		if why, ok := said[s.TitleID]; ok && why != notSelected {
			s.Reason = why
		}
		listed[s.TitleID] = true
		out = append(out, s)
	}
	for _, s := range now.Skipped {
		if !listed[s.TitleID] {
			out = append(out, s)
		}
	}
	return out
}

// markImported notes that a disc is done, when it was accepted again before its
// files were imported after all.
func (m *Manager) markImported(s Job) {
	if s.Fingerprint == "" || s.Stage == StageDiscarded {
		return
	}
	if _, known := m.deps.Store.Disc(s.Fingerprint); known {
		return
	}
	if len(titlesOnDisk(s)) == 0 && !slices.ContainsFunc(s.Outputs, Output.settled) {
		return // nothing of it is left: it can be ripped again
	}
	var outs []string
	for _, o := range s.Outputs {
		outs = append(outs, o.Path)
	}
	if err := m.deps.Store.MarkDisc(store.DiscRecord{Fingerprint: s.Fingerprint, Label: s.Label, Title: displayTitleSnap(s), Outputs: outs}); err != nil {
		m.log.Warn("record disc", "job", s.ID, "err", err)
	}
}
