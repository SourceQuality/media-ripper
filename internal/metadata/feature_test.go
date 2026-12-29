package metadata

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

type shelf struct{ items []ArrItem }

func (s shelf) Lookup(context.Context, string) ([]ArrItem, error) { return s.items, nil }
func (s shelf) SeasonEpisodes(context.Context, ArrItem, int) ([]Episode, error) {
	return nil, nil
}

func minutes(n ...int) (out []time.Duration) {
	for _, m := range n {
		out = append(out, time.Duration(m)*time.Minute)
	}
	return out
}

// A disc with a movie on it is not a TV show only because the names are alike.
func TestMovieDiscIsNoShow(t *testing.T) {
	min := time.Minute
	movies := []ArrItem{
		{Title: "Harry Potter and the Philosopher's Stone", Year: 2001, Runtime: 152 * min, TMDBID: 671},
		{Title: "Harry Potter and the Chamber of Secrets", Year: 2002, Runtime: 161 * min, TMDBID: 672},
	}
	matrix := []ArrItem{{Title: "The Matrix", Year: 1999, Runtime: 136 * min}, {Title: "The Matrix Revolutions", Year: 2003, Runtime: 129 * min}}
	league := []ArrItem{{Title: "Justice League", Year: 2017, Runtime: 120 * min}, {Title: "Zack Snyder's Justice League", Year: 2021, Runtime: 242 * min}}
	potter := DiscHints{Feature: 9656 * time.Second, Titles: minutes(5, 161, 8, 9, 16, 17, 16, 2, 3), Year: 2007}
	for name, c := range map[string]struct {
		label  string
		disc   DiscHints
		movies []ArrItem
		show   ArrItem
		want   string // "" is unidentified
	}{
		"show after the disc":        {"HARRY_POTTER_2", potter, movies, ArrItem{Title: "Harry Potter", Year: 2026, Runtime: 16 * min}, movies[1].Title},
		"show of unknown length":     {"HARRY_POTTER_2", DiscHints{Feature: potter.Feature, Titles: potter.Titles}, movies, ArrItem{Title: "Harry Potter"}, movies[1].Title},
		"no movie found":             {"HP5_PHOENIX", DiscHints{Feature: 138 * min, Titles: minutes(138, 12, 9)}, nil, ArrItem{Title: "The Phoenix", Runtime: 45 * min}, ""},
		"episodes and a long one":    {"FIREFLY", DiscHints{Feature: 86 * min, Titles: minutes(86, 44, 43, 44)}, nil, ArrItem{Title: "Firefly", Runtime: 45 * min}, "Firefly"},
		"one episode as long":        {"SHERLOCK", DiscHints{Feature: 88 * min, Titles: minutes(88, 30)}, nil, ArrItem{Title: "Sherlock", Runtime: 90 * min}, "Sherlock"},
		"the label gives the season": {"FIREFLY_S1_D1", DiscHints{Feature: 86 * min, Titles: minutes(86)}, nil, ArrItem{Title: "Firefly"}, "Firefly"},
		"double pilot":               {"FIREFLY_1", DiscHints{Feature: 86 * min, Titles: minutes(86, 44)}, nil, ArrItem{Title: "Firefly", Runtime: 45 * min}, "Firefly"},
		"its very name":              {"BATTLESTAR", DiscHints{Feature: 183 * min, Titles: minutes(183)}, nil, ArrItem{Title: "Battlestar", Runtime: 90 * min}, "Battlestar"},
		"sequel of that length":      {"THE_MATRIX", DiscHints{Feature: 131 * min, Titles: minutes(131)}, matrix, ArrItem{Title: "Other"}, "The Matrix"},
		"wrong clock":                {"THE_MATRIX", DiscHints{Feature: 136 * min, Titles: minutes(136), Year: 1996}, matrix, ArrItem{Title: "Other"}, "The Matrix"},
		"length alone":               {"HP5_PHOENIX_YR5", DiscHints{Feature: 138 * min, Titles: minutes(138)}, []ArrItem{{Title: "Rise of a Phoenix", Year: 2005, Runtime: 137 * min}}, ArrItem{Title: "Other"}, ""},
		"year on the label":          {"JUSTICE_LEAGUE_SNYDER_2020", DiscHints{Feature: 100 * min, Titles: minutes(100)}, league, ArrItem{Title: "Other"}, "Zack Snyder's Justice League"},
		"no feature":                 {"FIREFLY", DiscHints{Titles: minutes(44, 43, 44)}, nil, ArrItem{Title: "Firefly"}, "Firefly"},
	} {
		p := &ArrProvider{Radarr: shelf{c.movies}, Sonarr: shelf{[]ArrItem{c.show}}}
		id, err := p.Identify(context.Background(), ParseLabel(c.label), c.disc)
		if err != nil || id.Title != c.want {
			t.Errorf("arr, %s: %v %+v", name, err, id)
		}
		if id.Title == movies[1].Title && id.Confidence >= 0.6 {
			t.Errorf("%s: sure of the name: %.2f", name, id.Confidence)
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			answer := func(v any) { _ = json.NewEncoder(w).Encode(v) }
			type m = map[string]any
			switch {
			case r.URL.Path == "/search/movie":
				list := []m{}
				for i, x := range c.movies {
					list = append(list, m{"id": i + 1, "title": x.Title, "release_date": strconv.Itoa(x.Year) + "-01-01"})
				}
				answer(m{"results": list})
			case r.URL.Path == "/search/tv":
				answer(m{"results": []m{{"id": 1, "name": c.show.Title, "first_air_date": strconv.Itoa(c.show.Year) + "-01-01"}}})
			case strings.HasPrefix(r.URL.Path, "/movie/"):
				i, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/movie/"))
				answer(m{"id": i, "title": c.movies[i-1].Title, "runtime": int(c.movies[i-1].Runtime / min)})
			case r.URL.Path == "/tv/1":
				answer(m{"id": 1, "name": c.show.Title})
			case r.URL.Path == "/tv/1/season/1" && c.show.Runtime > 0:
				answer(m{"episodes": []m{{"episode_number": 1, "runtime": int(c.show.Runtime / min)}}})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		tm := NewTMDB("k", "", time.Second)
		tm.BaseURL = srv.URL
		id, err = tm.Identify(context.Background(), ParseLabel(c.label), c.disc)
		srv.Close()
		if err != nil || id.Title != c.want {
			t.Errorf("tmdb, %s: %v %+v", name, err, id)
		}
	}
}

func TestPossessive(t *testing.T) {
	for label, title := range map[string]string{"SCHINDLERS_LIST": "Schindler's List", "OCEANS_ELEVEN": "Ocean’s Eleven"} {
		if s := Similarity(ParseLabel(label).Query, title); s != 1 {
			t.Errorf("%s: %.2f", label, s)
		}
	}
}
