package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sourcequality/media-ripper/internal/arr"
	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/naming"
	"github.com/sourcequality/media-ripper/internal/selector"
	"github.com/sourcequality/media-ripper/internal/store"
)

// A movie's edition ("Final Cut") is kept with the title that was picked for
// it. Plex reads it from the file name: "Blade Runner (1982) {edition-Final
// Cut}.mkv". Radarr names the files in its library itself, by the edition it
// keeps with each file.

// mainPickAt are the places of the selection's picks that are no extras.
func mainPickAt(sel *selector.Selection) []int {
	var out []int
	if sel != nil {
		for i, p := range sel.Picks {
			if p.Extra == "" {
				out = append(out, i)
			}
		}
	}
	return out
}

// editionOf is the edition of a job's file, "" for none.
func editionOf(s Job, o Output) string {
	if s.Identity == nil || s.Identity.Kind != metadata.KindMovie || o.Extra != "" || s.Selection == nil {
		return ""
	}
	main := mainPickAt(s.Selection)
	for _, i := range main {
		if p := s.Selection.Picks[i]; p.Title.ID == o.TitleID || len(main) == 1 {
			return p.Edition
		}
	}
	return ""
}

// jobEdition is the edition of a movie with one file.
func jobEdition(s Job) string {
	if main := mainPickAt(s.Selection); len(main) == 1 && s.Identity != nil && s.Identity.Kind == metadata.KindMovie {
		return s.Selection.Picks[main[0]].Edition
	}
	return ""
}

// withEdition is the selection with another edition for its movie. One with
// several cuts keeps theirs.
func withEdition(sel *selector.Selection, edition string) *selector.Selection {
	main := mainPickAt(sel)
	if len(main) != 1 {
		return sel
	}
	out := *sel
	out.Picks = slices.Clone(sel.Picks)
	out.Picks[main[0]].Edition = metadata.CleanEdition(edition)
	return &out
}

// longerCut is how much longer another title has to be to be another cut.
const longerCut = time.Minute

// findEdition says which edition the picked titles are: what a person said for
// this disc, what the catalogue calls the title, or what the disc is called.
func findEdition(disc *makemkv.Disc, id *metadata.Identity, sel *selector.Selection, hint metadata.Hint, catalogDisc *CatalogDisc, said *store.DiscMatch) {
	if sel == nil || id == nil || id.Kind != metadata.KindMovie {
		return
	}
	main := mainPickAt(sel)
	if said != nil && said.Editions != nil {
		for _, i := range main {
			sel.Picks[i].Edition = said.Editions[sel.Picks[i].Title.ID]
		}
		return
	}
	if said != nil {
		var labels []TitleLabel // which named the cut before that
		_ = json.Unmarshal(said.Labels, &labels)
		for _, i := range main {
			for _, l := range labels {
				if l.Kind == LabelMain && l.TitleID == sel.Picks[i].Title.ID {
					sel.Picks[i].Edition = metadata.CleanEdition(l.Name)
				}
			}
		}
	}
	if len(main) != 1 || sel.Picks[main[0]].Edition != "" {
		return
	}
	p := &sel.Picks[main[0]]
	// The disc's name is of its longest cut. Another title that is longer than
	// the picked one may be that.
	for _, t := range disc.Titles {
		if t.Duration > p.Title.Duration+longerCut && t.Duration < p.Title.Duration*3/2 {
			return
		}
	}
	if catalogDisc != nil {
		p.Edition = metadata.EditionIn(catalogDisc.Name, id.Title)
	}
	if p.Edition == "" {
		p.Edition = hint.Edition
	}
	if metadata.SameEdition(p.Edition, id.Title) { // the movie is called that
		p.Edition = ""
	}
}

// keepEdition completes a correction that says nothing of the edition: a movie
// that was found under a title with an edition in it keeps that as its edition.
func keepEdition(s Job, e *ReviewEdit) {
	if e.Kind != metadata.KindMovie {
		e.Edition = nil
	}
	if e.Edition != nil {
		clean := metadata.CleanEdition(*e.Edition)
		e.Edition = &clean
		return
	}
	if e.Kind != metadata.KindMovie || s.Identity == nil || s.Identity.Title == e.Title || jobEdition(s) != "" {
		return
	}
	if base, edition := metadata.SplitEdition(s.Identity.Title); edition != "" && strings.EqualFold(base, e.Title) {
		e.Edition = &edition
	}
}

// editionTag is the end of a movie's file name that says its edition.
func editionTag(edition string) string {
	if edition = metadata.CleanEdition(edition); edition == "" {
		return ""
	}
	return " {edition-" + naming.Sanitize(edition) + "}"
}

// maxName bounds a file name without its extension: file systems take 255
// bytes, and a part's number or a " (2)" can follow.
const maxName = 200

// tagEdition adds the edition to a file name.
func tagEdition(rel, edition string) string {
	tag := editionTag(edition)
	if tag == "" {
		return rel
	}
	ext := filepath.Ext(rel)
	dir, base := filepath.Split(strings.TrimSuffix(rel, ext))
	if len(base)+len(tag) > maxName {
		base = strings.TrimSpace(strings.ToValidUTF8(base[:max(maxName-len(tag), 1)], ""))
	}
	return dir + base + tag + ext
}

// storeEditions has Radarr keep the editions of the files it took, and name
// the files by them. The import stands whatever comes of it.
func (m *Manager) storeEditions(ctx context.Context, job *Job, client *arr.Client, itemID int, outs []Output) {
	s := job.Snapshot()
	outs = slices.DeleteFunc(slices.Clone(outs), func(o Output) bool { return editionOf(s, o) == "" })
	if client.Kind != arr.Radarr || len(outs) == 0 {
		return
	}
	files, err := client.Files(ctx, itemID)
	for _, o := range outs {
		edition := editionOf(s, o)
		if err == nil {
			err = setEdition(ctx, client, itemID, files, o.Size, edition, false)
		}
		if err != nil {
			job.logf("radarr: edition %s: %v", edition, err)
			job.warn(fmt.Sprintf("radarr: edition %s not set: %v", edition, err))
			return
		}
		job.logf("radarr: edition set to %s", edition)
	}
}

var errFileGone = errors.New("file not found in Radarr")

// setEdition sets the edition of the movie's file of a size. The file is
// renamed when the edition is new to Radarr, or always.
func setEdition(ctx context.Context, client *arr.Client, itemID int, files []arr.File, size int64, edition string, always bool) error {
	at := slices.IndexFunc(files, func(f arr.File) bool { return f.Size == size })
	if at < 0 {
		return errFileGone
	}
	changed, err := client.SetEdition(ctx, files[at].ID, edition)
	if err != nil || !changed && !always {
		return err
	}
	return client.RenameFile(ctx, itemID, files[at].ID)
}

// changeEdition changes the edition of a movie that Radarr has.
func (m *Manager) changeEdition(ctx context.Context, s Job, edition string) (Job, string, error) {
	client := m.rt.Load().radarr
	if len(mainPickAt(s.Selection)) != 1 {
		return Job{}, "", errors.New("imported as multiple files, change it in Radarr")
	}
	item, ok, err := client.InLibrary(ctx, arr.Item{TMDBID: s.Identity.TMDBID})
	if err != nil {
		return Job{}, "", err
	}
	if !ok {
		return Job{}, "", fmt.Errorf("%s is not in Radarr", s.Identity.Title)
	}
	files, err := client.MovieFiles(ctx, item.ID)
	if err != nil {
		return Job{}, "", err
	}
	if err := setEdition(ctx, client, item.ID, files, mainOutputs(s.Outputs)[0].Size, edition, true); err != nil {
		return Job{}, "", fmt.Errorf("edition not changed: %w", err)
	}
	job := m.jobOf(s)
	job.set(func(j *Job) {
		j.Selection = withEdition(j.Selection, edition)
		j.Warnings = slices.DeleteFunc(slices.Clone(j.Warnings), func(w string) bool { return strings.HasPrefix(w, "radarr: edition ") })
		id := j.Selection.Picks[mainPickAt(j.Selection)[0]].Title.ID
		j.Labels = slices.Clone(j.Labels)
		for i := range j.Labels {
			if l := &j.Labels[i]; l.TitleID == id && l.Kind == LabelMain {
				l.Name = edition
			}
		}
	})
	msg := "Edition set to " + edition
	if edition == "" {
		msg = "Edition removed"
	}
	job.logf("%s", strings.ToLower(msg[:1])+msg[1:])
	if n, err := client.Naming(ctx); err == nil && !n.Rename {
		msg += ". File not renamed, Rename Movies is off in Radarr"
	} else if err == nil && !n.HasEdition() {
		msg += ". File name unchanged, " + noEditionToken
	}
	done := job.Snapshot()
	m.rememberEdition(done, edition)
	if err := m.deps.Store.AppendHistory(historyRecord(done)); err != nil {
		m.log.Warn("write history", "err", err)
	}
	m.refreshRecent(done)
	return done, msg, nil
}

// noEditionToken says what Radarr needs for Plex to see editions.
const noEditionToken = "add " + arr.EditionToken + " to Radarr's movie format"

// rememberEdition keeps the edition for the next time the disc goes in. What
// else was confirmed for the disc stays as it is.
func (m *Manager) rememberEdition(s Job, edition string) {
	if s.Fingerprint == "" {
		return
	}
	dm, ok := m.deps.Store.DiscMatch(s.Fingerprint)
	if !ok || dm.Kind != string(metadata.KindMovie) {
		dm = matchOf(s)
	} else {
		dm.Editions = matchOf(s).Editions
		var labels []TitleLabel
		if json.Unmarshal(dm.Labels, &labels) == nil && len(s.Labels) > 0 {
			dm.Labels, _ = json.Marshal(s.Labels)
		}
	}
	if err := m.deps.Store.SetDiscMatch(s.Fingerprint, dm); err != nil {
		m.log.Warn("remember match", "err", err)
	}
}

// otherEdition reports whether a file and one in the library are known to be
// different editions of the movie, which do not replace each other unasked.
func otherEdition(ours, theirs string) bool {
	return ours != "" && theirs != "" && !metadata.SameEdition(ours, theirs)
}
