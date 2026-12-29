package postprocess

import (
	"fmt"
	"regexp"
	"strings"
)

// MkvmergeError is a run of mkvmerge that failed. Error is short, for people;
// Output is everything else it printed, for the log.
type MkvmergeError struct {
	Output string
	short  string
	err    error
}

func (e *MkvmergeError) Error() string { return e.short }
func (e *MkvmergeError) Unwrap() error { return e.err }

func mkvmergeFailed(err error, out string) *MkvmergeError {
	lines := mkvmergeLines(out)
	return &MkvmergeError{Output: strings.Join(lines, "\n"), short: mkvmergeShort(err.Error(), lines), err: err}
}

// mkvmergeShort says why a run failed: its own error if it printed one.
func mkvmergeShort(why string, lines []string) string {
	if said := marked(lines, "Error:"); said != "" {
		return "mkvmerge: " + said
	}
	if strings.HasPrefix(why, "signal: ") {
		return fmt.Sprintf("mkvmerge stopped (%s)", why)
	}
	return fmt.Sprintf("mkvmerge failed (%s)", why)
}

func mkvmergeWarnings(out string) string {
	if said := marked(mkvmergeLines(out), "Warning:"); said != "" {
		return said
	}
	return "finished with warnings"
}

var mkvmergeProgress = regexp.MustCompile(`^Progress: \d+%$`)

// mkvmergeLines are the lines of an output without the progress, which
// mkvmerge prints over itself.
func mkvmergeLines(out string) []string {
	var lines []string
	for _, l := range strings.FieldsFunc(out, func(r rune) bool { return r == '\n' || r == '\r' }) {
		if l = strings.TrimSpace(l); l != "" && !mkvmergeProgress.MatchString(l) {
			lines = append(lines, l)
		}
	}
	return lines
}

// marked joins the first lines that start with mark, without it.
func marked(lines []string, mark string) string {
	var said []string
	for _, l := range lines {
		if text, ok := strings.CutPrefix(l, mark); ok {
			said = append(said, strings.TrimSpace(text))
		}
	}
	if n := len(said) - 3; n > 0 {
		said = append(said[:3], fmt.Sprintf("%d more", n))
	}
	return strings.Join(said, "; ")
}

var oldMkvmergeError = regexp.MustCompile(`(?s)^(.*?)mkvmerge: (signal: [^:]+|exit status \d+): (.*Progress: \d+%.*)$`)

// ShortError shortens a message saved by a version up to 0.27 that ends with
// mkvmerge's output, progress included. Any other is returned as it is.
func ShortError(msg string) string {
	m := oldMkvmergeError.FindStringSubmatch(msg)
	if m == nil {
		return msg
	}
	return m[1] + mkvmergeShort(m[2], mkvmergeLines(strings.ReplaceAll(m[3], " | ", "\n")))
}
