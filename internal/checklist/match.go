package checklist

import (
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// Entry is a film or show of the library, for matching.
type Entry struct {
	// Titles are the names it goes by, the main one first.
	Titles []string
	Year   int
	// OtherYear is a second release year, when there is one.
	OtherYear int
}

// Match says which entry a row is.
type Match struct {
	At int // index of the entry, -1 when none is certain
	// Maybe are entries of the same title that it could be, when none is
	// certain, and Like ones whose title is only much like it.
	Maybe, Like []int
}

// TV reports whether the row is a show: its year is a range, or its title
// names seasons.
func (r Row) TV() bool {
	t := r.unwrapped()
	return r.Years() || seasonsNamed.MatchString(t) || seriesNamed.MatchString(t)
}

// Years reports whether the row's year is a range, which only a show has.
func (r Row) Years() bool { return yearRange.MatchString(r.Year) }

// unwrapped is the title without notes about the packaging behind the seasons
// it names, and with those as numbers: "Some Show: The Second Season
// (Steelbook)" is "Some Show: The Season 2". Other titles stay as they are.
func (r Row) unwrapped() string {
	t := r.Title
	for i, n := range seasonWords {
		t = n.ReplaceAllString(t, "Season "+strconv.Itoa(i+1))
	}
	for {
		if seasonsNamed.MatchString(t) || wholeShow.MatchString(t) {
			return t
		}
		short := edition.ReplaceAllString(lastBrackets.ReplaceAllString(t, ""), "")
		if short == t {
			return r.Title
		}
		t = short
	}
}

// Key identifies the row in what a person said about it. It leaves out the
// row number, which changes when the sheet is sorted.
func (r Row) Key() string {
	return strings.ToLower(strings.Join(strings.Fields(r.Title), " ") + "|" + r.Year)
}

// FirstYear is the row's year, or a show's first one; 0 when there is none.
func (r Row) FirstYear() int {
	y, _ := strconv.Atoi(firstYear.FindString(r.Year))
	return y
}

var (
	firstYear    = regexp.MustCompile(`\b\d{4}`)
	yearRange    = regexp.MustCompile(`^\d{4}\s*[-–—]\s*(\d{2}|\d{4})?$`)
	seasonsNamed = regexp.MustCompile(`(?i)[\s:,(–-]+(?:the\s+)?(?:complete\s+)?seasons?\s+(\d+(?:\s*(?:[-–—,&]|to|and)\s*\d+)*)\)?\s*$`)
	seasonPart   = regexp.MustCompile(`(\d+)(?:\s*(?:[-–—]|to)\s*(\d+))?`)
	seriesNamed  = regexp.MustCompile(`(?i)[\s:,(–-]complete\s+(?:series|show)\)?\s*$`)
	wholeShow    = regexp.MustCompile(`(?i)[\s:,(–-]+(?:the\s+)?complete\s+(?:series|collection|show)\)?\s*$`)
	edition      = regexp.MustCompile(`(?i)(?:\s*[:–—-]\s+(?:[^:–—-]|[–—-]\S)*\b(?:edition|steelbook|box ?set))+\s*$`)
	lastBrackets = regexp.MustCompile(`\s*[(\[][^()\[\]]*[)\]]\s*$`)
	brackets     = regexp.MustCompile(`\s*[(\[]([^()\[\]]*)[)\]]\s*`)
	entryYear    = regexp.MustCompile(`\s*\((?:19|20)\d{2}\)\s*$`)
)

// seasonWords find "First Season" and "Season One", and so on up to ten.
var seasonWords = func() (out []*regexp.Regexp) {
	for _, w := range []string{"first|one", "second|two", "third|three", "fourth|four", "fifth|five", "sixth|six", "seventh|seven", "eighth|eight", "ninth|nine", "tenth|ten"} {
		nth, n, _ := strings.Cut(w, "|")
		out = append(out, regexp.MustCompile(`(?i)\b(?:`+nth+`\s+season|season\s+`+n+`)\b`))
	}
	return out
}()

// Seasons are the seasons the row names ("Seasons 1-3"), nil when it names
// none.
func (r Row) Seasons() []int {
	m := seasonsNamed.FindStringSubmatch(r.unwrapped())
	if m == nil {
		return nil
	}
	var out []int
	for _, p := range seasonPart.FindAllStringSubmatch(m[1], -1) {
		from, _ := strconv.Atoi(p[1])
		to := from
		if p[2] != "" {
			to, _ = strconv.Atoi(p[2])
		}
		for n := from; n <= to && len(out) < 100; n++ {
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	sort.Ints(out)
	return out
}

// names are what a row's title may be called in the library, the most
// literal first. The ones after sure are only parts of it, which say enough
// together with the exact year and not without.
func (r Row) names() (list []string, sure int) {
	add := func(s string) {
		if s = strings.Trim(s, " :,-–"); s != "" && !slices.Contains(list, s) {
			list = append(list, s)
		}
	}
	title := wholeShow.ReplaceAllString(seasonsNamed.ReplaceAllString(r.unwrapped(), ""), "")
	plain := strings.TrimSpace(brackets.ReplaceAllString(title, " "))
	for _, t := range []string{r.Title, title, plain} {
		add(t)
		add(edition.ReplaceAllString(t, ""))
		add(turnRound(t))
	}
	sure = len(list)
	for _, m := range brackets.FindAllStringSubmatch(title, -1) {
		add(m[1]) // often the original title
	}
	if before, after, ok := strings.Cut(plain, ": "); ok {
		add(after)
		add(before)
	}
	return list, sure
}

// turnRound puts "Island of Cats, Rise of the" the right way round.
func turnRound(s string) string {
	i := strings.LastIndex(s, ",")
	if i < 0 {
		return s
	}
	tail := strings.Fields(s[i+1:])
	if len(tail) == 0 || len(tail) > 4 || !slices.Contains([]string{"the", "a", "an", "of"}, strings.ToLower(tail[len(tail)-1])) {
		return s
	}
	return strings.Join(tail, " ") + " " + s[:i]
}

// Index finds entries by title.
type Index struct {
	entries []Entry
	exact   map[string][]int
	loose   map[string][]int // without "the", "a" and "an"
	words   []map[string]bool
}

// NewIndex prepares the library's films, or its shows, for matching.
func NewIndex(entries []Entry) *Index {
	ix := &Index{entries: entries, exact: map[string][]int{}, loose: map[string][]int{}, words: make([]map[string]bool, len(entries))}
	put := func(m map[string][]int, k string, i int) {
		if k != "" && !slices.Contains(m[k], i) {
			m[k] = append(m[k], i)
		}
	}
	for i, e := range entries {
		ix.words[i] = map[string]bool{}
		for n, t := range e.Titles {
			// Sonarr writes the year into some titles: "Dynasty (2017)".
			for _, s := range []string{t, entryYear.ReplaceAllString(t, "")} {
				put(ix.exact, squash(s, true), i)
				put(ix.loose, squash(s, false), i)
			}
			if n == 0 {
				for _, w := range words(t) {
					if !articles[w] {
						ix.words[i][w] = true
					}
				}
			}
		}
	}
	return ix
}

// Find says which entry a row is. A title alone is not enough when the years
// disagree: remakes share it.
func (ix *Index) Find(r Row) Match {
	names, sure := r.names()
	from := r.FirstYear()
	in := func(i int) bool {
		e := ix.entries[i]
		return from != 0 && (e.Year == from || e.OtherYear == from)
	}
	near := func(i int) bool {
		y := ix.entries[i].Year
		if from == 0 || y == 0 || (y >= from-1 && y <= from+1) {
			return true
		}
		// A set of later seasons carries their years, not the show's first.
		// A first season does not: that is another show of the same name.
		s := r.Seasons()
		return y < from && s != nil && s[0] > 1
	}
	for _, group := range [][]string{names[:sure], names[sure:]} {
		for _, by := range []struct {
			titles  map[string][]int
			article bool
		}{{ix.exact, true}, {ix.loose, false}} {
			for _, n := range group {
				if hits := only(by.titles[squash(n, by.article)], in); len(hits) == 1 {
					return Match{At: hits[0]}
				} else if len(hits) > 1 {
					return Match{At: -1, Maybe: hits}
				}
			}
		}
	}
	// The year is off by one when a film was shown at a festival first.
	for _, n := range names[:sure] {
		if hits := ix.exact[squash(n, true)]; len(hits) == 1 && near(hits[0]) {
			return Match{At: hits[0]}
		}
	}
	m := Match{At: -1}
	for _, n := range names[:sure] {
		for _, i := range ix.loose[squash(n, false)] {
			if !slices.Contains(m.Maybe, i) {
				m.Maybe = append(m.Maybe, i)
			}
		}
	}
	if m.Maybe == nil {
		m.Like = ix.like(names[:sure], from)
	}
	return m
}

// Has reports whether an entry has exactly this title and year.
func (ix *Index) Has(title string, year int) bool {
	return year != 0 && slices.ContainsFunc(ix.exact[squash(title, true)], func(i int) bool {
		return ix.entries[i].Year == year || ix.entries[i].OtherYear == year
	})
}

// like lists entries from about the same year that share most of the words of
// a title, the closest first.
func (ix *Index) like(names []string, from int) []int {
	const most = 4
	type scored struct {
		at    int
		score float64
	}
	split := make([][]string, len(names))
	for i, n := range names {
		split[i] = words(n)
	}
	var found []scored
	for i, e := range ix.entries {
		if from != 0 && e.Year != 0 && (e.Year < from-1 || e.Year > from+1) {
			continue
		}
		best := 0.0
		for _, n := range split {
			best = max(best, overlap(n, ix.words[i]))
		}
		if best >= 0.6 {
			found = append(found, scored{i, best})
		}
	}
	sort.SliceStable(found, func(a, b int) bool { return found[a].score > found[b].score })
	var out []int
	for _, s := range found[:min(len(found), most)] {
		out = append(out, s.at)
	}
	return out
}

// overlap is the share of words two titles have in common (0 to 1).
func overlap(a []string, b map[string]bool) float64 {
	n, common := 0, 0
	seen := map[string]bool{}
	for _, w := range a {
		if articles[w] || seen[w] {
			continue
		}
		seen[w] = true
		n++
		if b[w] {
			common++
		}
	}
	if n+len(b) == 0 {
		return 0
	}
	return 2 * float64(common) / float64(n+len(b))
}

func only(list []int, ok func(int) bool) []int {
	var out []int
	for _, i := range list {
		if ok(i) {
			out = append(out, i)
		}
	}
	return out
}

var articles = map[string]bool{"the": true, "a": true, "an": true}

// squash reduces a title to what two spellings of it share: no case, accents,
// punctuation or spaces ("Spider-Man", "Spiderman").
func squash(s string, article bool) string {
	var b strings.Builder
	list := words(s)
	for _, w := range list {
		if article || !articles[w] || len(list) == 1 {
			b.WriteString(w)
		}
	}
	return b.String()
}

var (
	accents = strings.NewReplacer(pairs("a", "àáâãäåāăą", "c", "çćč", "d", "ďđð", "e", "èéêëēęěė", "g", "ğģ", "i", "ìíîïīıį", "l", "łľļ", "n", "ñńňņ",
		"o", "òóôõöøōő", "r", "řŕ", "s", "śšşș", "t", "ťțţ", "u", "ùúûüūůűų", "y", "ýÿ", "z", "źžż", "ae", "æ", "oe", "œ", "ss", "ß", "th", "þ")...)
	sameWord = map[string]string{"ii": "2", "iii": "3", "iv": "4", "v": "5", "vi": "6", "vii": "7", "viii": "8", "ix": "9", "volume": "vol", "versus": "vs", "colour": "color", "colours": "colors"}
)

func pairs(to ...string) []string {
	var out []string
	for i := 0; i+1 < len(to); i += 2 {
		for _, r := range to[i+1] {
			out = append(out, string(r), to[i])
		}
	}
	return out
}

func words(s string) []string {
	s = accents.Replace(strings.ToLower(s))
	s = strings.ReplaceAll(s, "&", " and ")
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsNumber(r):
			b.WriteRune(r)
		case r == '\'' || r == '’' || r == '‘' || r == '`' || unicode.Is(unicode.Mn, r) && r < 0x370:
			// Dropped: "World's" and "Worlds", and accents written apart.
		case unicode.Is(unicode.M, r):
			b.WriteRune(r) // vowel signs, which other scripts need
		default:
			b.WriteByte(' ')
		}
	}
	list := strings.Fields(b.String())
	for i, w := range list {
		if x, ok := sameWord[w]; ok {
			list[i] = x
		}
	}
	return list
}

// Search finds entries for a person to pick from: those with a word starting
// with each word of q, in the order of the library.
func (ix *Index) Search(q string, most int) []int {
	want := words(q)
	if len(want) == 0 {
		return nil
	}
	var out []int
	for i, e := range ix.entries {
		if slices.ContainsFunc(e.Titles, func(t string) bool {
			have := words(t)
			for _, w := range want {
				if !slices.ContainsFunc(have, func(h string) bool { return strings.HasPrefix(h, w) }) {
					return false
				}
			}
			return true
		}) {
			if out = append(out, i); len(out) == most {
				break
			}
		}
	}
	return out
}
