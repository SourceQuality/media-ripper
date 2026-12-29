package metadata

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestParseLabel(t *testing.T) {
	cases := []struct {
		in                 string
		query              string
		year, season, disc int
		looksTV, junk      bool
	}{
		{"THE_MATRIX", "The Matrix", 0, 0, 0, false, false},
		{"THE_MATRIX_1999", "The Matrix", 1999, 0, 0, false, false},
		{"BIG_BUCK_BUNNY_2008_BD", "Big Buck Bunny", 2008, 0, 0, false, false},
		{"FRIENDS_S3_D2", "Friends", 0, 3, 2, true, false},
		{"FRIENDS_SEASON_3_DISC_2", "Friends", 0, 3, 2, true, false},
		{"BAND_OF_BROTHERS_DISC_1", "Band of Brothers", 0, 0, 1, false, false},
		{"THE_OFFICE_SEASON_2", "The Office", 0, 2, 0, true, false},
		{"BREAKING_BAD_S01_DISC1", "Breaking Bad", 0, 1, 1, true, false},
		{"LORD_OF_THE_RINGS_EXTENDED_EDITION_DISC_1", "Lord of the Rings", 0, 0, 1, false, false},
		{"BD_ROM", "", 0, 0, 0, false, true},
		{"LOGICAL_VOLUME_ID", "", 0, 0, 0, false, true},
		{"", "", 0, 0, 0, false, true},
		{"2001", "2001", 0, 0, 0, false, false},
		{"2001_A_SPACE_ODYSSEY", "2001 a Space Odyssey", 0, 0, 0, false, false},
		{"BLADE_RUNNER_2049", "Blade Runner 2049", 0, 0, 0, false, false},
		{"WB_INCEPTION", "Inception", 0, 0, 0, false, false},
		{"Star Wars Episode IV 1977", "Star Wars Episode Iv", 1977, 0, 0, false, false},
		{"MASH_S2D1", "Mash", 0, 2, 1, true, false},
		{"MARVEL STUDIOS' GUARDIANS OF THE GALAXY VOL. 3 - BLU-RAY", "Guardians of the Galaxy", 0, 0, 3, false, false},
	}
	for _, c := range cases {
		h := ParseLabel(c.in)
		if h.Query != c.query || h.Year != c.year || h.Season != c.season || h.Disc != c.disc || h.LooksTV != c.looksTV || h.Junk != c.junk {
			t.Errorf("%q: got %+v", c.in, h)
		}
	}
}

func TestSimilarity(t *testing.T) {
	if s := Similarity("The Matrix", "The Matrix"); s != 1 {
		t.Fatalf("identical = %v", s)
	}
	if a, b := Similarity("Matrix", "The Matrix"), Similarity("Matrix", "The Matrix Reloaded"); a <= b {
		t.Fatalf("exact (%v) should beat superset (%v)", a, b)
	}
	if s := Similarity("Friends", "Seinfeld"); s != 0 {
		t.Fatalf("unrelated = %v", s)
	}
}

// shop answers a lookup with the titles that have all of its first words.
type shop struct {
	titles []string
	err    error
	asked  []string
}

func (s *shop) Lookup(_ context.Context, term string) ([]ArrItem, error) {
	s.asked = append(s.asked, term)
	var out []ArrItem
	for i, title := range s.titles {
		if strings.HasPrefix(title, strings.Fields(term)[0]) {
			out = append(out, ArrItem{TMDBID: i + 1, Title: title, Runtime: 2 * time.Hour})
		}
	}
	return out, s.err
}

func (s *shop) SeasonEpisodes(context.Context, ArrItem, int) ([]Episode, error) { return nil, nil }

// "Vol. 3" is part of a movie's title where there is such a movie, and the
// number of the disc elsewhere.
func TestVolumeInTitle(t *testing.T) {
	movies := []string{"Guardians of the Galaxy", "Guardians of the Galaxy Vol. 2", "Guardians of the Galaxy Vol. 3",
		"Dune", "Dune: Part Two", "Back to the Future", "Back to the Future Part II", "Back to the Future Part III", "Gone with the Wind", "Kill Bill: Vol. 1", "Kill Bill: Volume II"}
	for label, want := range map[string]struct {
		title string
		disc  int
	}{
		"MARVEL STUDIOS' GUARDIANS OF THE GALAXY VOL. 3 - BLU-RAY": {"Guardians of the Galaxy Vol. 3", 0},
		"GUARDIANS_OF_THE_GALAXY_VOL_2":                            {"Guardians of the Galaxy Vol. 2", 0},
		"GUARDIANS_OF_THE_GALAXY":                                  {"Guardians of the Galaxy", 0},
		"DUNE_PART_2":                                              {"Dune: Part Two", 0},
		"DUNE_PART_1":                                              {"Dune", 1},
		"BACK_TO_THE_FUTURE_PART_3":                                {"Back to the Future Part III", 0},
		"KILL_BILL_VOLUME_1":                                       {"Kill Bill: Vol. 1", 0},
		"KILL_BILL_VOL_2":                                          {"Kill Bill: Volume II", 0},
		"GONE_WITH_THE_WIND_PART_2":                                {"Gone with the Wind", 2},
		"GONE_WITH_THE_WIND_DISC_2":                                {"Gone with the Wind", 2},
		"FRIENDS_VOL_3":                                            {"Friends", 3},
		"FRIENDS_S1_VOL_3":                                         {"Friends", 3},
	} {
		p := &ArrProvider{Radarr: &shop{titles: movies}, Sonarr: &shop{titles: []string{"Friends", "Guardians of the Galaxy"}}}
		id, err := p.Identify(context.Background(), ParseLabel(label), DiscHints{})
		if err != nil || id.Title != want.title || id.Disc != want.disc || id.Hint.Disc != want.disc || id.Hint.Raw != label {
			t.Errorf("%s: %v %+v", label, err, id)
		}
	}
	// Without an answer it may be another movie than the one without a volume.
	p := &ArrProvider{Radarr: &shop{titles: movies, err: errors.New("timeout")}}
	if id, err := p.Identify(context.Background(), ParseLabel("DUNE_PART_2"), DiscHints{}); err == nil || id.Identified() || id.Disc != 2 {
		t.Errorf("%v %+v", err, id)
	}
}
