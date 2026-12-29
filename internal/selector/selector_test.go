package selector

import (
	"strings"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/metadata"
)

func title(id int, d time.Duration, chapters int, segs []int, src string) *makemkv.Title {
	return &makemkv.Title{ID: id, Duration: d, Chapters: chapters, Segments: segs, SegmentsMap: "x", SourceFile: src,
		Streams: []makemkv.Stream{{Type: "Video", VideoSize: "1920x1080"}, {Type: "Audio", Lang: "eng"}}}
}

func TestMovieWithDecoys(t *testing.T) {
	disc := &makemkv.Disc{Type: "Blu-ray disc", Titles: []*makemkv.Title{
		title(0, 136*time.Minute, 24, []int{1, 2, 3, 4}, "00800.mpls"),
		title(1, 136*time.Minute, 2, []int{4, 1, 3, 2}, "00801.mpls"),      // shuffled decoy
		title(2, 136*time.Minute, 24, []int{1, 2, 3, 4}, "00802.mpls"),     // exact duplicate
		title(3, 2*time.Minute, 1, []int{50}, "00002.mpls"),                // trailer
		title(4, 25*time.Minute, 3, []int{60, 61}, "00010.mpls"),           // making-of
		title(5, 150*time.Minute, 30, []int{1, 2, 3, 4, 70}, "00803.mpls"), // extended cut
	}}
	id := &metadata.Identity{Kind: metadata.KindMovie, Title: "The Matrix", Runtime: 136 * time.Minute}
	sel, err := Select(disc, id, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(sel.Picks) != 1 || sel.Picks[0].Title.ID != 0 {
		t.Fatalf("picks = %+v", sel.Picks)
	}
	// Without a known runtime the longest wins (the extended cut).
	sel, _ = Select(disc, &metadata.Identity{Kind: metadata.KindMovie, Title: "x"}, Options{})
	if sel.Picks[0].Title.ID != 5 {
		t.Fatalf("longest = %d", sel.Picks[0].Title.ID)
	}
}

func TestMovieRuntimeOutsideTolerance(t *testing.T) {
	disc := &makemkv.Disc{Titles: []*makemkv.Title{
		title(0, 90*time.Minute, 10, []int{1}, ""),
		title(1, 95*time.Minute, 12, []int{2}, ""),
	}}
	id := &metadata.Identity{Kind: metadata.KindMovie, Title: "x", Runtime: 120 * time.Minute}
	sel, _ := Select(disc, id, Options{})
	if sel.Picks[0].Title.ID != 1 || len(sel.Notes) == 0 {
		t.Fatalf("expected longest with a note: %+v", sel)
	}
}

func TestTVDisc(t *testing.T) {
	ep := 44 * time.Minute
	disc := &makemkv.Disc{Type: "DVD disc", Titles: []*makemkv.Title{
		title(0, 4*ep+2*time.Minute, 20, []int{1, 2, 3, 4}, "VTS_01"), // play all
		title(1, ep, 5, []int{1}, "VTS_02"),
		title(2, ep+time.Minute, 5, []int{2}, "VTS_03"),
		title(3, ep-2*time.Minute, 5, []int{3}, "VTS_04"),
		title(4, ep+30*time.Second, 5, []int{4}, "VTS_05"),
		title(5, 3*time.Minute, 1, []int{9}, "VTS_06"),   // recap
		title(6, 22*time.Minute, 2, []int{10}, "VTS_07"), // featurette
	}}
	id := &metadata.Identity{Kind: metadata.KindTV, Title: "Show", Season: 2, EpisodeRuntime: ep,
		Episodes: []metadata.Episode{{Number: 5, Title: "Five"}, {Number: 6, Title: "Six"}, {Number: 7, Title: "Seven"}, {Number: 8, Title: "Eight"}}}
	sel, err := Select(disc, id, Options{NextEpisode: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(sel.Picks) != 4 {
		t.Fatalf("picks = %d: %+v", len(sel.Picks), sel.Picks)
	}
	for i, p := range sel.Picks {
		if p.Episode != 5+i || p.Season != 2 || p.Title.ID != 1+i {
			t.Fatalf("pick %d = %+v", i, p)
		}
	}
	if sel.Picks[0].EpisodeTitle != "Five" || sel.Picks[3].EpisodeTitle != "Eight" {
		t.Fatalf("episode titles: %+v", sel.Picks)
	}
	if sel.NextEpisode != 9 {
		t.Fatalf("next = %d", sel.NextEpisode)
	}
	playAllSkipped := false
	for _, s := range sel.Skipped {
		if s.TitleID == 0 {
			playAllSkipped = true
		}
	}
	if !playAllSkipped {
		t.Fatalf("play-all not skipped: %+v", sel.Skipped)
	}
}

func TestTVPlayAllWithinDoubleWindow(t *testing.T) {
	ep := 44 * time.Minute
	disc := &makemkv.Disc{Titles: []*makemkv.Title{
		title(0, 2*ep, 10, []int{1, 2}, "VTS_01"), // play-all of two episodes
		title(1, ep, 5, []int{1}, "VTS_02"),
		title(2, ep, 5, []int{2}, "VTS_03"),
	}}
	id := &metadata.Identity{Kind: metadata.KindTV, Title: "Show", Season: 1, EpisodeRuntime: ep}
	sel, err := Select(disc, id, Options{AllowDoubleEpisodes: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(sel.Picks) != 2 || sel.Picks[0].Title.ID != 1 || sel.Picks[1].Title.ID != 2 {
		t.Fatalf("picks = %+v", sel.Picks)
	}
}

func TestTVDoubleEpisode(t *testing.T) {
	ep := 22 * time.Minute
	disc := &makemkv.Disc{Titles: []*makemkv.Title{
		title(1, ep, 4, []int{1}, "a"),
		title(2, 2*ep+time.Minute, 8, []int{2}, "b"),
		title(3, ep, 4, []int{3}, "c"),
	}}
	id := &metadata.Identity{Kind: metadata.KindTV, Title: "Sitcom", Season: 1, EpisodeRuntime: ep}
	sel, err := Select(disc, id, Options{AllowDoubleEpisodes: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(sel.Picks) != 3 || sel.Picks[1].Episode != 2 || sel.Picks[1].EpisodeEnd != 3 || sel.Picks[2].Episode != 4 {
		t.Fatalf("picks = %+v", sel.Picks)
	}
}

func TestUnidentified(t *testing.T) {
	disc := &makemkv.Disc{Titles: []*makemkv.Title{
		title(0, 100*time.Minute, 12, []int{1}, ""),
		title(1, 3*time.Minute, 1, []int{2}, ""),
	}}
	sel, err := Select(disc, nil, Options{})
	if err != nil || len(sel.Picks) != 1 || sel.Picks[0].Title.ID != 0 {
		t.Fatalf("longest: %+v %v", sel, err)
	}
	if _, err := Select(disc, nil, Options{UnidentifiedStrategy: "skip"}); err != ErrNothingToRip {
		t.Fatalf("skip: %v", err)
	}
	sel, _ = Select(disc, nil, Options{UnidentifiedStrategy: "all"})
	if len(sel.Picks) != 2 {
		t.Fatalf("all: %d", len(sel.Picks))
	}
	// Looks like TV: four similar-length titles.
	tv := &makemkv.Disc{Titles: []*makemkv.Title{
		title(0, 43*time.Minute, 5, []int{1}, ""), title(1, 44*time.Minute, 5, []int{2}, ""),
		title(2, 42*time.Minute, 5, []int{3}, ""), title(3, 45*time.Minute, 5, []int{4}, ""),
	}}
	sel, _ = Select(tv, nil, Options{})
	if len(sel.Picks) != 4 || sel.Picks[0].Episode != 1 {
		t.Fatalf("unidentified tv: %+v", sel.Picks)
	}
}

// The Twilight Zone S1 D1 Blu-ray, as MakeMKV reported it: seven episodes at
// about 25 Mbps and an episode-length SD extra at 5.5 Mbps.
func TestTVDropsLowBitrateExtra(t *testing.T) {
	gb := func(g float64) int64 { return int64(g * 1e9) }
	sized := func(id int, d time.Duration, ch int, src string, size int64) *makemkv.Title {
		tt := title(id, d, ch, []int{id + 100}, src)
		tt.SizeBytes = size
		return tt
	}
	ep := 25*time.Minute + 54*time.Second
	disc := &makemkv.Disc{Type: "Blu-ray disc", Titles: []*makemkv.Title{
		sized(0, ep, 5, "00010.mpls", gb(4.58)),
		sized(1, 34*time.Minute+42*time.Second, 4, "00011.mpls", gb(1.43)),
		sized(2, 26*time.Minute, 5, "00005.mpls", gb(4.86)),
		sized(3, ep, 5, "00004.mpls", gb(5.34)),
		sized(4, ep, 5, "00003.mpls", gb(4.83)),
		sized(5, ep, 5, "00002.mpls", gb(4.89)),
		sized(6, ep, 5, "00001.mpls", gb(4.89)),
		sized(7, ep, 5, "00000.mpls", gb(4.87)),
		sized(8, 2*time.Minute+8*time.Second, 1, "00012.mpls", gb(0.3)),
		sized(9, 5*time.Minute+27*time.Second, 1, "00013.mpls", gb(0.6)),
	}}
	id := &metadata.Identity{Kind: metadata.KindTV, Title: "The Twilight Zone", Season: 1, EpisodeRuntime: 28 * time.Minute}
	sel, err := Select(disc, id, Options{NextEpisode: 1})
	if err != nil {
		t.Fatal(err)
	}
	want := []int{7, 6, 5, 4, 3, 2, 0}
	if len(sel.Picks) != len(want) {
		t.Fatalf("picks = %d, want %d: %+v", len(sel.Picks), len(want), sel.Picks)
	}
	for i, p := range sel.Picks {
		if p.Title.ID != want[i] || p.Episode != i+1 {
			t.Fatalf("pick %d = title %d E%d, want title %d E%d", i, p.Title.ID, p.Episode, want[i], i+1)
		}
	}
	if sel.NextEpisode != 8 {
		t.Fatalf("next = %d, want 8", sel.NextEpisode)
	}
	found := false
	for _, s := range sel.Skipped {
		if s.TitleID == 1 && strings.Contains(s.Reason, "Mbps") {
			found = true
		}
	}
	if !found {
		t.Fatalf("title 1 not skipped for bitrate: %+v", sel.Skipped)
	}
}

// Ordinary variation between episodes must not trip the bitrate check.
func TestTVKeepsNormalBitrateSpread(t *testing.T) {
	ep := 44 * time.Minute
	var titles []*makemkv.Title
	for i, g := range []float64{6.1, 9.8, 7.4, 5.2} {
		tt := title(i, ep, 6, []int{i + 1}, "")
		tt.SizeBytes = int64(g * 1e9)
		titles = append(titles, tt)
	}
	sel, _ := Select(&makemkv.Disc{Titles: titles}, &metadata.Identity{Kind: metadata.KindTV, Title: "x", Season: 1, EpisodeRuntime: ep}, Options{NextEpisode: 1})
	if len(sel.Picks) != 4 {
		t.Fatalf("picks = %d: %+v", len(sel.Picks), sel.Skipped)
	}
}

// With a catalogue match the disc's own numbering wins: disc 2 inserted
// first is still S01E08.., and the extra is skipped by name.
func TestSelectFromCatalog(t *testing.T) {
	ep := 26 * time.Minute
	disc := &makemkv.Disc{Titles: []*makemkv.Title{
		title(0, ep, 5, []int{1}, "00000.mpls"),
		title(1, 35*time.Minute, 4, []int{2}, "00011.mpls"),
		title(2, ep, 5, []int{3}, "00001.mpls"),
		title(3, 2*time.Minute, 1, []int{4}, "00013.mpls"),
	}}
	id := &metadata.Identity{Kind: metadata.KindTV, Title: "The Twilight Zone", Season: 1}
	entries := map[int]CatalogEntry{
		0: {Type: "Episode", Title: "Judgment Night", Season: 1, Episode: 10},
		1: {Type: "Extra", Title: "Rod Serling interview"},
		2: {Type: "Episode", Title: "Perchance to Dream", Season: 1, Episode: 9},
	}
	sel, err := SelectFromCatalog(disc, id, entries, "TheDiscDB", WithIntro)
	if err != nil {
		t.Fatal(err)
	}
	if len(sel.Picks) != 2 || sel.Picks[0].Episode != 9 || sel.Picks[0].Title.ID != 2 || sel.Picks[1].EpisodeTitle != "Judgment Night" {
		t.Fatalf("picks = %+v", sel.Picks)
	}
	if sel.NextEpisode != 11 {
		t.Fatalf("next = %d", sel.NextEpisode)
	}
	reasons := map[int]string{}
	for _, s := range sel.Skipped {
		reasons[s.TitleID] = s.Reason
	}
	if reasons[1] != `TheDiscDB: extra "Rod Serling interview"` || reasons[3] != "TheDiscDB: not catalogued" {
		t.Fatalf("skipped = %v", reasons)
	}

	movie := &makemkv.Disc{Titles: []*makemkv.Title{title(0, 100*time.Minute, 20, []int{1}, "00800.mpls"), title(1, 5*time.Minute, 1, []int{2}, "00010.mpls")}}
	sel, err = SelectFromCatalog(movie, &metadata.Identity{Kind: metadata.KindMovie, Title: "x"}, map[int]CatalogEntry{0: {Type: "MainMovie"}, 1: {Type: "Trailer"}}, "TheDiscDB", WithIntro)
	if err != nil || len(sel.Picks) != 1 || sel.Picks[0].Title.ID != 0 {
		t.Fatalf("movie: %v %+v", err, sel)
	}
}

func TestFeatureHint(t *testing.T) {
	min := time.Minute
	for name, c := range map[string]struct {
		titles []*makemkv.Title
		want   time.Duration
	}{
		"movie and extras":         {[]*makemkv.Title{title(0, 161*min, 30, []int{1}, "a"), title(1, 16*min, 1, []int{2}, "b"), title(2, 17*min, 1, []int{3}, "c")}, 161 * min},
		"movie twice":              {[]*makemkv.Title{title(0, 161*min, 30, []int{1}, "a"), title(1, 161*min, 30, []int{2}, "b")}, 161 * min},
		"two cuts":                 {[]*makemkv.Title{title(0, 117*min, 30, []int{1}, "a"), title(1, 137*min, 30, []int{2}, "b")}, 0},
		"episodes played in a row": {[]*makemkv.Title{title(0, 132*min, 30, []int{1, 2, 3}, "a"), title(1, 44*min, 5, []int{1}, "b"), title(2, 44*min, 5, []int{2}, "c"), title(3, 44*min, 5, []int{3}, "d")}, 0},
		"in a row, by length":      {[]*makemkv.Title{title(0, 132*min, 30, nil, "a"), title(1, 44*min, 5, nil, "b"), title(2, 43*min, 5, nil, "c"), title(3, 45*min, 5, nil, "d")}, 0},
		"episodes":                 {[]*makemkv.Title{title(1, 44*min, 5, []int{1}, "b"), title(2, 44*min, 5, []int{2}, "c")}, 0},
	} {
		if got := DiscHints(&makemkv.Disc{Titles: c.titles}).Feature; got != c.want {
			t.Errorf("%s: %s", name, got)
		}
	}
}
