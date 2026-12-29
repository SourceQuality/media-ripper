package postprocess

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// slowJoin puts a mkvmerge in the PATH that writes a little every 100 ms, as
// often as writes says, and then does what end says.
func slowJoin(t *testing.T, writes, end string) (inputs []string, output string) {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
if [ "$1" = -J ]; then
  echo '{"tracks":[{"id":0,"type":"video","properties":{"codec_id":"V"}},{"id":1,"type":"audio","properties":{"codec_id":"A"}}]}'
  exit 0
fi
: > "$2"
for i in $(seq ` + writes + `); do echo more >> "$2"; sleep 0.1; done
` + end + "\n"
	if err := os.WriteFile(filepath.Join(dir, "mkvmerge"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	for _, n := range []string{"1.mkv", "2.mkv"} {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, []byte("disc"), 0o644); err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, p)
	}
	return inputs, filepath.Join(dir, "joined.mkv")
}

func setStall(t *testing.T, d time.Duration) {
	old := joinStall
	joinStall = d
	t.Cleanup(func() { joinStall = old })
}

// The output's size is read once a second, so the stall is longer than that.

func TestJoinGoesOnPastTheTimeoutWhileItWrites(t *testing.T) {
	setStall(t, 2*time.Second)
	in, out := slowJoin(t, "40", "exit 0")
	start := time.Now()
	if _, err := Join(context.Background(), in, out, "Film", 500*time.Millisecond, nil); err != nil {
		t.Fatalf("after %s: %v", time.Since(start), err)
	}
	if st, err := os.Stat(out); err != nil || st.Size() != 40*5 {
		t.Fatalf("output: %v %v", st, err)
	}
}

func TestJoinThatHangsIsStopped(t *testing.T) {
	setStall(t, 2*time.Second)
	in, out := slowJoin(t, "5", "exec sleep 60")
	start := time.Now()
	_, err := Join(context.Background(), in, out, "Film", 500*time.Millisecond, nil)
	if err == nil || !strings.Contains(err.Error(), "no progress for") {
		t.Fatalf("err = %v", err)
	}
	if took := time.Since(start); took < 2*time.Second || took > 20*time.Second {
		t.Fatalf("stopped after %s", took)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("unfinished file left behind: %v", err)
	}
	for _, p := range in {
		if _, err := os.Stat(p); err != nil {
			t.Fatal(err)
		}
	}
}

// Before the timeout is over, a pause is not looked at.
func TestJoinMayPauseBeforeTheTimeout(t *testing.T) {
	setStall(t, 200*time.Millisecond)
	in, out := slowJoin(t, "1", "sleep 2; exit 0")
	if _, err := Join(context.Background(), in, out, "Film", time.Minute, nil); err != nil {
		t.Fatal(err)
	}
}

func TestJoinStopsWithTheService(t *testing.T) {
	in, out := slowJoin(t, "1", "exec sleep 60")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(500*time.Millisecond, cancel)
	if _, err := Join(ctx, in, out, "Film", time.Hour, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}
