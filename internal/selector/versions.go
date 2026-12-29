package selector

import (
	"regexp"
	"time"
)

// Some discs hold an episode twice: with the opening titles and without. A
// library has one file for an episode, so one of the two is picked.
const (
	WithIntro = "with_intro"
	NoIntro   = "no_intro"
)

// sameLength is how far two versions of an episode may differ in length and
// still be alike, and introMax how much an intro adds at most. A title that is
// shorter by more than that lacks something else.
const (
	sameLength = 5 * time.Second
	introMax   = 3 * time.Minute
)

var (
	noIntroName   = regexp.MustCompile(`(?i)\b(no|without|w/o|minus)( the| an)? (intro(duction)?|opening|theme)\b`)
	withIntroName = regexp.MustCompile(`(?i)(\b(with|incl(uding|udes|\.)?)|w/)( the| an)? ?(intro(duction)?|opening|theme)\b`)
)

// VersionOf says which version of an episode a catalogue's name is about:
// WithIntro, NoIntro or "" when it does not say.
func VersionOf(name string) string {
	switch {
	case noIntroName.MatchString(name):
		return NoIntro
	case withIntroName.MatchString(name):
		return WithIntro
	}
	return ""
}

// Prefer reports whether a is to be taken over b, another version of the same
// episode, when want is wanted. Names decide where they tell the two apart,
// lengths where they don't.
func Prefer(a, b Pick, want string) bool {
	if ra, rb := versionRank(a, want), versionRank(b, want); ra != rb {
		return ra > rb
	}
	longer := a.Title.Duration - b.Title.Duration
	switch {
	case absDur(longer) <= sameLength:
		return better(a.Title, b.Title)
	case want == NoIntro && absDur(longer) <= introMax:
		return longer < 0
	}
	return longer > 0
}

func versionRank(p Pick, want string) int {
	switch VersionOf(p.EpisodeTitle) {
	case want:
		return 1
	case "":
		return 0
	}
	return -1
}
