package postprocess

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const chatter = "'/a - part2.mkv' track 35: Using the output module for the format 'HDMV PGS'.\nThe file '/joined.mkv' has been opened for writing.\n"

// What mkvmerge prints while it works does not belong in the message, only in
// the log.
func TestMkvmergeErrorIsShort(t *testing.T) {
	progress := "Progress: 0%\rProgress: 1%\rProgress: 2%\r"
	for _, c := range []struct{ why, out, want string }{
		{"signal: terminated", chatter + progress, "mkvmerge stopped (signal: terminated)"},
		{"exit status 2", chatter + progress + "\nError: The track 1 cannot be appended.\n", "mkvmerge: The track 1 cannot be appended."},
		{"exit status 2", chatter, "mkvmerge failed (exit status 2)"},
		{"exit status 2", "Error: a\nError: b\nError: c\nError: d\nError: e\n", "mkvmerge: a; b; c; 2 more"},
	} {
		cause := errors.New(c.why)
		err := mkvmergeFailed(cause, c.out)
		if err.Error() != c.want || !errors.Is(err, cause) {
			t.Errorf("%s: %q, want %q", c.why, err, c.want)
		}
		if strings.Contains(err.Output, "Progress") || strings.Contains(c.out, "part2") && !strings.Contains(err.Output, "part2") {
			t.Errorf("output for the log: %q", err.Output)
		}
	}
}

// Errors saved by earlier versions are shortened.
func TestShortError(t *testing.T) {
	old := "mkvmerge: signal: terminated: " + strings.ReplaceAll(strings.TrimSpace(chatter), "\n", " | ") + " | Progress: 0%\rProgress: 1%\rProgress: 45%"
	for msg, want := range map[string]string{
		old: "mkvmerge stopped (signal: terminated)",
		"mkvmerge: exit status 2: Progress: 0% | Error: No space left": "mkvmerge: No space left",
		"joining Long Film (2001) failed: " + old:                      "joining Long Film (2001) failed: mkvmerge stopped (signal: terminated)",
		"mkvmerge: exit status 2: unknown words":                       "mkvmerge: exit status 2: unknown words",
		"mkvmerge: No space left":                                      "mkvmerge: No space left",
		"no progress for 30 minutes":                                   "no progress for 30 minutes",
		"file of disc 1 missing (/x), rip that disc again":             "file of disc 1 missing (/x), rip that disc again",
	} {
		if got := ShortError(msg); got != want {
			t.Errorf("%q: %q, want %q", msg, got, want)
		}
	}
}

// A run that ends with a signal, as when somebody stops it by hand.
func TestJoinStoppedFromOutside(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
if [ "$1" = -J ]; then
  echo '{"tracks":[{"id":0,"type":"video","properties":{"codec_id":"V"}},{"id":1,"type":"audio","properties":{"codec_id":"A"}}]}'
  exit 0
fi
printf 'The file has been opened for writing.\nProgress: 0%%\rProgress: 45%%\r'
kill -TERM $$
`
	if err := os.WriteFile(filepath.Join(dir, "mkvmerge"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	var in []string
	for _, n := range []string{"a.mkv", "b.mkv"} {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		in = append(in, p)
	}
	_, err := Join(context.Background(), in, filepath.Join(dir, "out.mkv"), "", 0, nil)
	if err == nil || err.Error() != "mkvmerge stopped (signal: terminated)" {
		t.Fatalf("err = %v", err)
	}
}
