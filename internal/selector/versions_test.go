package selector

import (
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/metadata"
)

func TestVersionOf(t *testing.T) {
	for name, want := range map[string]string{
		"The Avatar Returns - No Intro":      NoIntro,
		"The Avatar Returns - With Intro":    WithIntro,
		"The Avatar Returns (without intro)": NoIntro,
		"Imprisoned, w/o the opening":        NoIntro,
		"Imprisoned (including intro)":       WithIntro,
		"Imprisoned w/ intro":                WithIntro,
		"Pilot [No Opening]":                 NoIntro,
		"The Avatar Returns":                 "",
		"Introductions":                      "",
		"With Friends Like These":            "",
		"No Exit":                            "",
		"The Opening":                        "",
	} {
		if got := VersionOf(name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}

// The first disc of Avatar's first season: every episode twice, one after the
// other in the first half and again in the second.
func TestSelectFromCatalogOneVersion(t *testing.T) {
	at := func(m, s int) time.Duration { return time.Duration(m)*time.Minute + time.Duration(s)*time.Second }
	disc := &makemkv.Disc{Titles: []*makemkv.Title{
		title(0, at(23, 39), 5, []int{1}, "00001.mpls"), // the first episode has no intro
		title(1, at(21, 40), 5, []int{2}, "00002.mpls"),
		title(2, at(22, 36), 5, []int{3}, "00003.mpls"),
		title(17, at(23, 40), 5, []int{1, 9}, "00017.mpls"),
		title(10, at(22, 28), 6, []int{8, 2}, "00010.mpls"),
		title(11, at(23, 25), 6, []int{8, 3}, "00011.mpls"),
		title(20, at(9, 0), 1, []int{30}, "00020.mpls"),
	}}
	id := &metadata.Identity{Kind: metadata.KindTV, Title: "Avatar: The Last Airbender", Season: 1}
	named := map[int]CatalogEntry{
		0:  {Type: "Episode", Title: "The Boy in the Iceberg", Season: 1, Episode: 1},
		17: {Type: "Episode", Title: "The Boy in the Iceberg", Season: 1, Episode: 1},
		1:  {Type: "Episode", Title: "The Avatar Returns - No Intro", Season: 1, Episode: 2},
		10: {Type: "Episode", Title: "The Avatar Returns - With Intro", Season: 1, Episode: 2},
		2:  {Type: "Episode", Title: "The Southern Air Temple - No Intro", Season: 1, Episode: 3},
		11: {Type: "Episode", Title: "The Southern Air Temple - With Intro", Season: 1, Episode: 3},
		20: {Type: "Extra", Title: "Making of"},
	}
	unnamed := map[int]CatalogEntry{}
	for n, e := range named {
		if e.Type == "Episode" {
			e.Title = ""
		}
		unnamed[n] = e
	}
	for name, entries := range map[string]map[int]CatalogEntry{"named": named, "unnamed": unnamed} {
		for version, want := range map[string][]int{WithIntro: {0, 10, 11}, NoIntro: {0, 1, 2}} {
			sel, err := SelectFromCatalog(disc, id, entries, "TheDiscDB", version)
			if err != nil {
				t.Fatal(err)
			}
			var got []int
			for i, p := range sel.Picks {
				got = append(got, p.Title.ID)
				if p.Episode != i+1 || p.EpisodeTitle != entries[p.Title.ID].Title {
					t.Errorf("%s, %s: pick %+v", name, version, p)
				}
			}
			if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
				t.Errorf("%s, %s: titles %v, want %v", name, version, got, want)
			}
			if sel.NextEpisode != 4 || len(sel.Skipped) != 4 {
				t.Errorf("%s, %s: next %d, skipped %+v", name, version, sel.NextEpisode, sel.Skipped)
			}
			for _, k := range sel.Skipped {
				e := entries[k.TitleID]
				if e.Type == "Episode" && (k.Season != 1 || k.Episode != e.Episode || k.EpisodeTitle != e.Title) || e.Type == "Extra" && k.Episode != 0 {
					t.Errorf("%s, %s: skipped %+v", name, version, k)
				}
				if k.TitleID == 17 && k.Reason != "other version of S01E01, title 0 selected" {
					t.Errorf("reason %q", k.Reason)
				}
			}
		}
	}
}

func TestPrefer(t *testing.T) {
	pick := func(id, sec int, name string) Pick {
		return Pick{Title: title(id, time.Duration(sec)*time.Second, 5, []int{id}, ""), EpisodeTitle: name}
	}
	for _, c := range []struct {
		what string
		a, b Pick
		want string
		is   bool
	}{
		{"names go before lengths", pick(1, 1300, "A - With Intro"), pick(2, 1350, "A - No Intro"), WithIntro, true},
		{"one name is enough", pick(1, 1300, "A"), pick(2, 1350, "A - No Intro"), WithIntro, true},
		{"the other name too", pick(1, 1300, "A"), pick(2, 1350, "A - No Intro"), NoIntro, false},
		{"longer has the intro", pick(1, 1300, ""), pick(2, 1350, ""), WithIntro, false},
		{"shorter has none", pick(1, 1300, ""), pick(2, 1350, ""), NoIntro, true},
		{"much shorter is not whole", pick(1, 700, ""), pick(2, 1350, ""), NoIntro, false},
		{"alike: the first", pick(1, 1300, ""), pick(2, 1303, ""), NoIntro, true},
	} {
		if got := Prefer(c.a, c.b, c.want); got != c.is {
			t.Errorf("%s: %v", c.what, got)
		}
		if got := Prefer(c.b, c.a, c.want); got == c.is {
			t.Errorf("%s, the other way round: %v", c.what, got)
		}
	}
}

// Titles of one episode number that are not the same episode are all picked.
func TestSelectFromCatalogNotVersions(t *testing.T) {
	disc := &makemkv.Disc{Titles: []*makemkv.Title{
		title(0, 22*time.Minute, 5, []int{1}, "a"), title(1, 30*time.Minute, 5, []int{2}, "b"),
	}}
	id := &metadata.Identity{Kind: metadata.KindTV, Title: "x", Season: 1}
	pick := func(a, b CatalogEntry) (ids []int) {
		sel, err := SelectFromCatalog(disc, id, map[int]CatalogEntry{0: a, 1: b}, "TheDiscDB", WithIntro)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range sel.Picks {
			ids = append(ids, p.Title.ID)
		}
		return ids
	}
	ep := func(season int, name string) CatalogEntry {
		return CatalogEntry{Type: "Episode", Title: name, Season: season, Episode: 1}
	}
	if got := pick(ep(1, "Finale, Part 1"), ep(1, "Finale, Part 2")); len(got) != 2 {
		t.Errorf("parts: %v", got)
	}
	if got := pick(ep(1, "Pilot"), ep(1, "Pilot (with introduction by Rod Serling)")); len(got) != 2 {
		t.Errorf("another cut: %v", got)
	}
	if got := pick(ep(1, "Pilot"), ep(0, "Unaired Pilot")); len(got) != 1 || got[0] != 0 {
		t.Errorf("special: %v", got)
	}
	if got := pick(ep(0, "Pilot"), ep(0, "Pilot - With Opening Titles")); len(got) != 1 || got[0] != 1 {
		t.Errorf("no season: %v", got)
	}
}
