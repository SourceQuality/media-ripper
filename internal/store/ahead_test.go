package store

import "testing"

func openAhead(t *testing.T) (*Store, string, func(season, want int)) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s, dir, func(season, want int) {
		t.Helper()
		if got := s.NextEpisode("show", season); got != want {
			t.Fatalf("season %d goes on with %d, want %d", season, got, want)
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestCountAhead(t *testing.T) {
	s, dir, next := openAhead(t)
	must(t, s.SetNextEpisode("show", 1, 5, 1))
	must(t, s.CountAhead("a", "show", 1, 5, 9, 2, false))
	must(t, s.CountAhead("b", "show", 1, 9, 13, 3, false))
	next(1, 13)
	if a, b, c := s.StartEpisode("a", "show", 1), s.StartEpisode("b", "show", 1), s.StartEpisode("c", "show", 1); a != 5 || b != 9 || c != 13 {
		t.Fatalf("discs start at %d, %d, %d", a, b, c)
	}
	s, err := Open(dir) // it lasts
	must(t, err)
	if !s.CountedAhead("a") || s.StartEpisode("a", "show", 1) != 5 {
		t.Fatal("forgotten after a restart")
	}
	if found, err := s.SettleAhead("a"); !found || err != nil {
		t.Fatal(found, err)
	}
	if found, err := s.SettleAhead("a"); found || err != nil || s.CountedAhead("a") {
		t.Fatal("settled twice")
	}
	if got := s.NextEpisode("show", 1); got != 13 {
		t.Fatalf("goes on with %d, want 13", got)
	}
}

// The last disc counted turns out to be of another season, or no show.
func TestCountAheadCorrected(t *testing.T) {
	s, _, next := openAhead(t)
	must(t, s.SetNextEpisode("show", 1, 5, 1))
	must(t, s.CountAhead("a", "show", 1, 5, 9, 2, false))
	must(t, s.CountAhead("a", "show", 2, 1, 5, 1, true))
	next(1, 5)
	next(2, 5)
	must(t, s.CountAhead("a", "show", 2, 1, 4, 1, true)) // fewer episodes
	next(2, 4)
	must(t, s.UncountAhead("a"))
	next(2, 1)
	if all := s.Series(); len(all) != 1 {
		t.Fatalf("a season without a disc is listed: %+v", all)
	}
	// A disc was counted after it: that one's numbers stand.
	must(t, s.CountAhead("a", "show", 1, 5, 9, 2, false))
	must(t, s.CountAhead("b", "show", 1, 9, 13, 3, false))
	must(t, s.UncountAhead("a"))
	next(1, 13)
}

// What a person sets stands.
func TestCountAheadAndSetByAPerson(t *testing.T) {
	s, _, next := openAhead(t)
	must(t, s.CountAhead("a", "show", 1, 1, 5, 1, false))
	must(t, s.SetNextEpisode("show", 1, 3, 0))
	must(t, s.UncountAhead("a"))
	next(1, 3)
	must(t, s.Advance("show", 1, 2, 0))
	next(1, 3)
	must(t, s.Advance("show", 1, 7, 0))
	next(1, 7)
}

// Several discs of a season turn out to be of another one, in any order.
func TestCountAheadCorrectedInAnyOrder(t *testing.T) {
	for _, order := range [][]string{{"a", "b", "c"}, {"c", "b", "a"}, {"b", "a", "c"}, {"b", "c", "a"}} {
		s, _, next := openAhead(t)
		must(t, s.CountAhead("a", "show", 1, 1, 5, 1, false))
		must(t, s.CountAhead("b", "show", 1, 5, 9, 2, false))
		must(t, s.CountAhead("c", "show", 1, 9, 13, 3, false))
		for _, fp := range order {
			must(t, s.UncountAhead(fp))
		}
		next(1, 1)
		if all := s.Series(); len(all) != 0 {
			t.Fatalf("%v: the season is still listed: %+v", order, all)
		}
	}
}

// Two drives have read discs of a season at the same time, which both hold
// the same episodes.
func TestCountAheadTwice(t *testing.T) {
	s, _, next := openAhead(t)
	must(t, s.CountAhead("a", "show", 1, 1, 5, 1, false))
	must(t, s.CountAhead("b", "show", 1, 1, 5, 1, true))
	must(t, s.UncountAhead("a"))
	next(1, 5)
	must(t, s.UncountAhead("b"))
	next(1, 1)
}

func TestCountAheadShorterDisc(t *testing.T) {
	s, _, next := openAhead(t)
	must(t, s.CountAhead("a", "show", 1, 1, 5, 1, false))
	must(t, s.CountAhead("b", "show", 1, 5, 9, 2, false))
	must(t, s.CountAhead("a", "show", 1, 1, 4, 1, true))
	next(1, 9)
	must(t, s.UncountAhead("b"))
	next(1, 4)
}

// A copy is cancelled: its episodes are free again, unless a disc was counted
// after it.
func TestUncountLast(t *testing.T) {
	s, _, next := openAhead(t)
	must(t, s.CountAhead("a", "show", 1, 1, 5, 1, false))
	must(t, s.CountAhead("b", "show", 1, 5, 9, 2, false))
	must(t, s.UncountLast("a"))
	next(1, 9)
	if s.StartEpisode("a", "show", 1) != 1 {
		t.Fatal("a has lost its numbers")
	}
	must(t, s.UncountLast("b"))
	next(1, 5)
	must(t, s.UncountLast("a"))
	next(1, 1)
	must(t, s.UncountLast("c"))
}
