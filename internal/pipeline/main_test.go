package pipeline

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// TestMain gives the tests a throwaway home directory. Applying a config
// writes MakeMKV's settings.conf under $HOME/.MakeMKV, and a test config
// with a dummy key once replaced the real key of whoever ran the tests.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "media-ripper-test-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Setenv("HOME", home)
	// The fakes move files at once; the real wait covers NFS caching.
	heldWait, heldPoll = 2*time.Second, 20*time.Millisecond
	// Most failures here have nothing to do with the drive; no need to wait.
	driveWatchEvery, driveFailGrace, ejectRetryEvery = 10*time.Millisecond, 300*time.Millisecond, 10*time.Millisecond
	driveLostAfter, ejectWait = 50*time.Millisecond, 2*time.Second
	driveSettle = 100 * time.Millisecond
	scanRetryWait, ripRetryWait = 200*time.Millisecond, 200*time.Millisecond
	hotplugEvery, labelTick = 30*time.Millisecond, 50*time.Millisecond
	// An app that fails an import is retried at once, not after minutes.
	handoffRetryWaits = []time.Duration{time.Millisecond, time.Millisecond}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}
