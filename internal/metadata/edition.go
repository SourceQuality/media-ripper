package metadata

import (
	"regexp"
	"strings"
)

// An edition is a cut of a movie that has a name of its own: "Final Cut",
// "Extended Edition". TMDB and Radarr know the movie, not its cuts, so the
// edition is kept apart from the title. What only says how a disc was sold
// ("Special Edition", "Steelbook") is not one.

const editionSep = `[\s_.]*`

var (
	// reCut is an edition of several words, which can be anywhere after the
	// title; reBareCut one of a single word, which has to end the name.
	reCut = regexp.MustCompile(`(?i)\b(?:the[\s_.]+)?((?:(?:extended|unrated|uncut|ultimate)[\s_.]+)?(?:` +
		`workprint|(?:final|rogue|assembly|ultimate|producer['’\s_]?s?)` + editionSep + `cut` +
		`|director['’\s_]?s?['’]?` + editionSep + `(?:cut|edition|version)` +
		`|(?:extended|theatrical|unrated|uncut|uncensored)` + editionSep + `(?:cut|edition|version)))\b`)
	reBareCut = regexp.MustCompile(`(?i)\b(extended|theatrical|unrated|uncut|redux)[\s\])]*$`)
	// reNotCut are movies whose own title ends like an edition.
	reNotCut   = regexp.MustCompile(`(?i)urban[\s_.]+legends?[\s_.:-]+final|longer[\s_.,&-]+(?:and[\s_.]+)?uncut`)
	reDirector = regexp.MustCompile(`(?i)\b(director|producer)['’\s]?s?['’]?\b`)
	reCutWord  = regexp.MustCompile(`(?i)([a-z])(cut|edition|version)$`)
)

// SplitEdition takes the edition out of a movie's name: "Blade Runner: The
// Final Cut" is "Blade Runner" and "Final Cut". A name without one, or that
// is nothing else ("The Final Cut"), comes back as it is.
func SplitEdition(name string) (title, edition string) {
	if reNotCut.MatchString(name) {
		return name, ""
	}
	for _, re := range []*regexp.Regexp{reCut, reBareCut} {
		at := re.FindStringSubmatchIndex(name)
		if at == nil {
			continue
		}
		before := strings.TrimRight(name[:at[0]], " _.:,-–—([")
		if normalize(strings.ReplaceAll(before, "_", " ")) == "" {
			continue
		}
		after := strings.TrimLeft(name[at[1]:], " _.:,-–—)]")
		return strings.TrimSpace(before + " " + after), editionName(name[at[2]:at[3]])
	}
	return name, ""
}

// EditionIn finds the edition in what a catalogue calls a title of a movie,
// which can be the edition alone.
func EditionIn(name, movie string) string {
	if normalize(name) == normalize(movie) {
		return ""
	}
	_, edition := SplitEdition("x " + name)
	return edition
}

func editionName(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r == '_' || r == '.' || r == ' ' || r == '\t' }), " ")
	s = reDirector.ReplaceAllString(s, "${1}'s ")
	if !strings.HasSuffix(strings.ToLower(s), "uncut") {
		s = reCutWord.ReplaceAllString(s, "$1 $2") // FINALCUT
	}
	return TitleCase(s)
}

// maxEdition bounds an edition's name, which is part of a file name.
const maxEdition = 60

// CleanEdition tidies an edition typed by a person. Braces would end the
// {edition-…} tag of a file name.
func CleanEdition(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune("{}", r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxEdition {
		s = strings.TrimSpace(string(r[:maxEdition]))
	}
	return s
}

// SameEdition compares two names of an edition as people write them: "The
// Final Cut" is "Final Cut", "Extended" is "Extended Edition".
func SameEdition(a, b string) bool {
	plain := func(s string) string {
		s = normalize(strings.NewReplacer("'", "", "’", "").Replace(s))
		for _, end := range []string{" cut", " edition", " version"} {
			s = strings.TrimSuffix(s, end)
		}
		return s
	}
	return plain(a) == plain(b)
}
