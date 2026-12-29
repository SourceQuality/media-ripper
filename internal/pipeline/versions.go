package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/selector"
)

// Some discs hold an episode twice: with its intro and without. Sonarr has one
// file for an episode and puts the second in the place of the first, so only
// one of them may be imported.

// otherKept marks a file that was given up for another version of the same
// episode, from the same disc.
const otherKept = "other version kept"

var errVersions = errors.New("disc has two versions of an episode, reload the page to choose")

// givenUp reports whether a file went for another one, and is gone.
func (o Output) givenUp() bool { return o.Import == libraryKept || o.Import == otherKept }

// codeOf is an output's episode for people, "" for none.
func codeOf(s Job, o Output) string {
	if season, n := episodeOf(s, o); n > 0 {
		return fmt.Sprintf("S%02dE%02d", season, n)
	}
	return ""
}

// sameEpisode reports whether two of a disc's outputs are versions of one
// episode.
func sameEpisode(s Job, a, b Output) bool {
	code := codeOf(s, a)
	return code != "" && a.TitleID != b.TitleID && a.Extra == "" && b.Extra == "" && code == codeOf(s, b)
}

// hasVersions reports whether a person has to choose between a disc's own
// versions of an episode.
func hasVersions(s Job) bool {
	return slices.ContainsFunc(s.Outputs, func(o Output) bool {
		return o.contested() && slices.ContainsFunc(s.Outputs, func(v Output) bool { return sameEpisode(s, o, v) && !v.givenUp() })
	})
}

// setAside finds the files among those to import that must not go in, because
// another version of the episode does: the one that a person chose, or else
// the one that the settings want.
func setAside(s Job, send []string, want string) map[string]bool {
	aside := map[string]bool{}
	outs := slices.DeleteFunc(mainOutputs(s.Outputs), func(o Output) bool { return !slices.Contains(send, o.Path) })
	for i, a := range outs {
		for _, b := range outs[i+1:] {
			if aside[a.Path] || aside[b.Path] || !sameEpisode(s, a, b) {
				continue
			}
			first := a.Replace
			if a.Replace == b.Replace {
				first = selector.Prefer(pickOf(s, a), pickOf(s, b), want)
			}
			if first {
				aside[b.Path] = true
			} else {
				aside[a.Path] = true
			}
		}
	}
	return aside
}

// pickOf is the selection's entry for an output that has an episode.
func pickOf(s Job, o Output) selector.Pick {
	n := slices.IndexFunc(s.Selection.Picks, func(p selector.Pick) bool { return p.Title.ID == o.TitleID && p.Extra == "" })
	return s.Selection.Picks[n]
}

// markReplaced marks the disc's files that the library no longer has, because
// another version of the episode, now in, took their place.
func markReplaced(job *Job, in []string) {
	job.set(func(j *Job) {
		for i, o := range j.Outputs {
			if o.Import == "imported" && !slices.Contains(in, o.Path) && slices.ContainsFunc(j.Outputs, func(v Output) bool {
				return slices.Contains(in, v.Path) && sameEpisode(*j, o, v)
			}) {
				j.Outputs[i].Import = otherKept
			}
		}
	})
}

// ChooseFiles settles a disc that has several versions of an episode. The rips
// of these titles go in the place of the library's files. The disc's other
// files that wait for a choice are deleted from the staging folder, as by
// KeepLibrary and with its checks. shown are the library files that the person
// chose about, in the order of the outputs.
func (m *Manager) ChooseFiles(ctx context.Context, id string, shown []AppFile, titles []int) (Job, error) {
	s, ok := m.Record(id)
	if !ok {
		return Job{}, errors.New("disc not found")
	}
	var chosen, rest []Output
	for _, o := range s.Outputs {
		switch {
		case !o.contested():
		case !slices.Contains(titles, o.TitleID):
			rest = append(rest, o)
		case slices.ContainsFunc(chosen, func(c Output) bool { return sameEpisode(s, c, o) }):
			return Job{}, fmt.Errorf("%s is selected twice", codeOf(s, o))
		default:
			chosen = append(chosen, o)
		}
	}
	if len(chosen)+len(rest) == 0 {
		return Job{}, errNothingHeld
	}
	if len(chosen) != len(titles) {
		return Job{}, errChoiceChanged
	}
	if len(rest) > 0 {
		var err error
		if s, err = m.keepLibrary(ctx, id, shown, titles); err != nil || len(chosen) == 0 {
			return s, err
		}
		shown = nil
		for _, o := range s.Outputs {
			if o.contested() {
				shown = append(shown, o.Library...)
			}
		}
	}
	return m.replaceLibrary(ctx, id, shown)
}

// staysInstead reports whether a rip can be given up because another version
// of its episode is among the titles to import, and still in staging.
func staysInstead(s Job, o Output, titles []int) (bool, error) {
	for _, v := range s.Outputs {
		if !slices.Contains(titles, v.TitleID) || !v.contested() || !sameEpisode(s, o, v) {
			continue
		}
		if info, err := os.Stat(v.Path); err != nil || info.Size() != v.Size {
			return false, fmt.Errorf("%s is no longer in staging, nothing deleted", v.Path)
		}
		return true, nil
	}
	return false, nil
}

// keptFor says what a rip that is given up went for.
func keptFor(s Job, o Output, titles []int) string {
	if slices.ContainsFunc(s.Outputs, func(v Output) bool {
		in := v.Import == "imported" && slices.ContainsFunc(o.Library, func(f AppFile) bool { return f.Size == v.Size })
		return sameEpisode(s, o, v) && (in || slices.Contains(titles, v.TitleID))
	}) {
		return otherKept
	}
	return libraryKept
}

// uniqueEpisodes refuses an episode that is selected twice.
func uniqueEpisodes(e *ReviewEdit) error {
	seen := map[int]bool{}
	for _, n := range e.Episodes {
		if e.Kind == metadata.KindTV && n > 0 && seen[n] {
			return fmt.Errorf("S%02dE%02d is selected twice", e.Season, n)
		}
		seen[n] = true
	}
	return nil
}
