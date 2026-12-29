package metadata

import "testing"

func TestSplitEdition(t *testing.T) {
	for _, c := range [][3]string{
		{"Blade Runner: The Final Cut", "Blade Runner", "Final Cut"},
		{"Blade Runner: Final Cut", "Blade Runner", "Final Cut"},
		{"Kingdom of Heaven (Director's Cut)", "Kingdom of Heaven", "Director's Cut"},
		{"Aliens Directors Cut", "Aliens", "Director's Cut"},
		{"X-Men: Days of Future Past - The Rogue Cut", "X-Men: Days of Future Past", "Rogue Cut"},
		{"The Hobbit Extended", "The Hobbit", "Extended"},
		{"American Pie Unrated", "American Pie", "Unrated"},
		{"Hitman Unrated Extended Cut", "Hitman", "Unrated Extended Cut"},
		{"Blade Runner", "Blade Runner", ""},
		// Movies that are called like an edition.
		{"The Final Cut", "The Final Cut", ""},
		{"Final Cut", "Final Cut", ""},
		{"Director's Cut", "Director's Cut", ""},
		{"Uncut Gems", "Uncut Gems", ""},
		{"Urban Legends: Final Cut", "Urban Legends: Final Cut", ""},
		{"South Park: Bigger, Longer & Uncut", "South Park: Bigger, Longer & Uncut", ""},
		{"The Ultimate Gift", "The Ultimate Gift", ""},
	} {
		if title, edition := SplitEdition(c[0]); title != c[1] || edition != c[2] {
			t.Errorf("%q: %q, %q", c[0], title, edition)
		}
	}
}

func TestParseLabelEdition(t *testing.T) {
	for _, c := range []struct {
		label, query, edition string
		year, disc            int
	}{
		{"BLADE_RUNNER_THE_FINAL_CUT", "Blade Runner", "Final Cut", 0, 0},
		{"BLADE_RUNNER_FINALCUT_UHD", "Blade Runner", "Final Cut", 0, 0},
		{"BLADE_RUNNER_1982_FINAL_CUT", "Blade Runner", "Final Cut", 1982, 0},
		{"BLADE_RUNNER_FINAL_CUT_1982_BD", "Blade Runner", "Final Cut", 1982, 0},
		{"LORD_OF_THE_RINGS_EXTENDED_EDITION_DISC_1", "Lord of the Rings", "Extended Edition", 0, 1},
		{"KINGDOM_OF_HEAVEN_DIRECTOR_S_CUT", "Kingdom of Heaven", "Director's Cut", 0, 0},
		{"THE_HOBBIT_2012_EXTENDED_BD", "The Hobbit", "Extended", 2012, 0},
		{"THE_HOBBIT_EXTENDED_2012", "The Hobbit", "Extended", 2012, 0},
		{"BLADE_RUNNER_WORKPRINT", "Blade Runner", "Workprint", 0, 0},
		{"HITMAN_UNCUT", "Hitman", "Uncut", 0, 0},
		{"THE_FINAL_CUT", "The Final Cut", "", 0, 0},
		{"UNCUT_GEMS", "Uncut Gems", "", 0, 0},
		{"URBAN_LEGENDS_FINAL_CUT", "Urban Legends Final Cut", "", 0, 0},
		{"SOUTH_PARK_BIGGER_LONGER_AND_UNCUT", "South Park Bigger Longer and Uncut", "", 0, 0},
		{"JAWS_SPECIAL_EDITION", "Jaws", "", 0, 0},
	} {
		if h := ParseLabel(c.label); h.Query != c.query || h.Edition != c.edition || h.Year != c.year || h.Disc != c.disc {
			t.Errorf("%q: %+v", c.label, h)
		}
	}
}

func TestEditionNames(t *testing.T) {
	for _, c := range [][3]string{
		{"The Final Cut", "Blade Runner", "Final Cut"},
		{"Theatrical Version", "Aliens", "Theatrical Version"},
		{"Blade Runner: The Final Cut", "Blade Runner", "Final Cut"},
		{"The Final Cut", "The Final Cut", ""},
		{"Blade Runner", "Blade Runner", ""},
	} {
		if e := EditionIn(c[0], c[1]); e != c[2] {
			t.Errorf("%q of %q: %q", c[0], c[1], e)
		}
	}
	if e := CleanEdition("  Final\t{Cut}  "); e != "Final Cut" {
		t.Errorf("clean: %q", e)
	}
	if !SameEdition("The Final Cut", "final cut") || !SameEdition("Extended", "Extended Edition") || !SameEdition("Directors Cut", "Director's Cut") || SameEdition("Theatrical", "Final Cut") || SameEdition("", "Final Cut") {
		t.Error("SameEdition")
	}
}
