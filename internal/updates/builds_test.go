package updates

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// program is what a build does here: it says its version.
func program(version string) string { return "#!/bin/sh\necho " + version + "\n" }

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func testDir(t *testing.T) Dir { return Dir{Path: t.TempDir()} }

// put stores a build as if it had been downloaded.
func put(t *testing.T, d Dir, version string) Build {
	t.Helper()
	b := Build{Version: version, File: "media-ripper-" + version, SHA256: sum(program(version))}
	if err := os.WriteFile(d.file(b), []byte(program(version)), 0o755); err != nil {
		t.Fatal(err)
	}
	return b
}

func use(t *testing.T, d Dir, b Build, running string) {
	t.Helper()
	if err := d.use(b, running); err != nil {
		t.Fatal(err)
	}
}

// picked is the version that runs when the installed program starts.
func picked(t *testing.T, d Dir, installed string, service bool) string {
	t.Helper()
	b, err := d.pick(installed, service)
	if err != nil {
		t.Fatal(err)
	}
	if b == nil {
		return installed
	}
	return b.Version
}

func files(t *testing.T, d Dir) string {
	t.Helper()
	entries, err := os.ReadDir(d.Path)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return strings.Join(names, " ")
}

func TestUpdateIsUsedAndConfirmed(t *testing.T) {
	d := testDir(t)
	if got := picked(t, d, "v1.0.0", true); got != "v1.0.0" {
		t.Fatalf("without updates %s runs", got)
	}
	use(t, d, put(t, d, "v1.1.0"), "v1.0.0")
	if got := picked(t, d, "v1.0.0", false); got != "v1.0.0" {
		t.Fatalf("a command runs %s, which has yet to prove itself", got)
	}
	if got := picked(t, d, "v1.0.0", true); got != "v1.1.0" || !d.trial("v1.1.0") {
		t.Fatalf("the service runs %s", got)
	}
	if err := d.confirm("v1.1.0"); err != nil {
		t.Fatal(err)
	}
	if n := d.takeNotice(); n == nil || *n != (Notice{Version: "v1.1.0"}) {
		t.Fatalf("notice %+v", n)
	}
	if n := d.takeNotice(); n != nil {
		t.Fatalf("told twice: %+v", n)
	}
	for range 2 * maxStarts {
		if got := picked(t, d, "v1.0.0", true); got != "v1.1.0" {
			t.Fatalf("a confirmed update is replaced by %s", got)
		}
	}
	if got := picked(t, d, "v1.0.0", false); got != "v1.1.0" {
		t.Fatalf("a command runs %s", got)
	}

	// The next one replaces it, and only the last two are kept.
	use(t, d, put(t, d, "v1.2.0"), "v1.1.0")
	_ = d.confirm("v1.2.0")
	use(t, d, put(t, d, "v1.3.0"), "v1.2.0")
	_ = d.confirm("v1.3.0")
	if got := files(t, d); got != "media-ripper-v1.2.0 media-ripper-v1.3.0 state.json" {
		t.Fatalf("left over: %s", got)
	}
}

func TestUpdateThatDoesNotStart(t *testing.T) {
	d := testDir(t)
	use(t, d, put(t, d, "v1.1.0"), "v1.0.0")
	picked(t, d, "v1.0.0", true)
	_ = d.confirm("v1.1.0")
	d.takeNotice()

	use(t, d, put(t, d, "v1.2.0"), "v1.1.0")
	for i := range maxStarts {
		if got := picked(t, d, "v1.0.0", true); got != "v1.2.0" {
			t.Fatalf("start %d runs %s", i+1, got)
		}
	}
	if got := picked(t, d, "v1.0.0", true); got != "v1.1.0" {
		t.Fatalf("after %d starts %s runs", maxStarts, got)
	}
	if !d.skips("v1.2.0") || d.trial("v1.1.0") {
		t.Fatal("the version that failed would be installed again")
	}
	if n := d.takeNotice(); n == nil || *n != (Notice{Version: "v1.2.0", Failed: true}) {
		t.Fatalf("notice %+v", n)
	}
	if !d.NewerRan("v1.1.0") || d.NewerRan("v1.2.0") {
		t.Fatal("the config file may have settings of v1.2.0")
	}

	// The first update of all: there the installed program takes over.
	d = testDir(t)
	use(t, d, put(t, d, "v1.1.0"), "v1.0.0")
	for range maxStarts {
		picked(t, d, "v1.0.0", true)
	}
	if got := picked(t, d, "v1.0.0", true); got != "v1.0.0" || !d.skips("v1.1.0") {
		t.Fatalf("%s runs", got)
	}
}

func TestStoppedBeforeConfirmed(t *testing.T) {
	d := testDir(t)
	use(t, d, put(t, d, "v1.1.0"), "v1.0.0")
	for range 3 * maxStarts {
		if got := picked(t, d, "v1.0.0", true); got != "v1.1.0" {
			t.Fatalf("restarting by hand brought back %s", got)
		}
		d.Stopped("v1.1.0")
	}
}

func TestInstalledByHand(t *testing.T) {
	for _, installed := range []string{"v1.1.0", "v1.2.0"} {
		d := testDir(t)
		use(t, d, put(t, d, "v1.1.0"), "v1.0.0")
		_ = d.confirm("v1.1.0")
		if got := picked(t, d, installed, false); got != installed {
			t.Fatalf("%s runs instead of %s", got, installed)
		}
		if got := picked(t, d, installed, true); got != installed {
			t.Fatalf("%s runs instead of %s", got, installed)
		}
		if got := files(t, d); got != "state.json" {
			t.Fatalf("left over: %s", got)
		}
	}
	// A build without a version says nothing about which is newer: it was
	// put there on purpose.
	d := testDir(t)
	use(t, d, put(t, d, "v1.1.0"), "v1.0.0")
	if got := picked(t, d, "dev", true); got != "dev" {
		t.Fatalf("%s runs instead of a development build", got)
	}
}

func TestDamagedUpdate(t *testing.T) {
	d := testDir(t)
	first, second := put(t, d, "v1.1.0"), put(t, d, "v1.2.0")
	use(t, d, first, "v1.0.0")
	_ = d.confirm("v1.1.0")
	use(t, d, second, "v1.1.0")
	_ = d.confirm("v1.2.0")

	if err := os.WriteFile(d.file(second), []byte("#!/bin/sh\necho v1.2.0 "), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := d.pick("v1.0.0", false); err == nil {
		t.Fatal("a command does not say why the update is not used")
	}
	if got := picked(t, d, "v1.0.0", true); got != "v1.1.0" || d.skips("v1.2.0") {
		t.Fatalf("%s runs", got)
	}
	if err := os.Remove(d.file(first)); err != nil {
		t.Fatal(err)
	}
	if got := picked(t, d, "v1.0.0", true); got != "v1.0.0" {
		t.Fatalf("%s runs", got)
	}

	if err := os.WriteFile(d.stateFile(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := d.pick("v1.0.0", true); b != nil || err == nil {
		t.Fatalf("unreadable state: %v, %v", b, err)
	}
	// The next update puts it right.
	use(t, d, first, "v1.0.0")
	put(t, d, "v1.1.0")
	if got := picked(t, d, "v1.0.0", true); got != "v1.1.0" {
		t.Fatalf("%s runs", got)
	}
}

func TestOthersCannotChangeWhatRuns(t *testing.T) {
	d := testDir(t)
	b := put(t, d, "v1.1.0")
	use(t, d, b, "v1.0.0")
	_ = d.confirm("v1.1.0")
	if err := os.Chmod(d.file(b), 0o777); err != nil {
		t.Fatal(err)
	}
	if got, _ := d.pick("v1.0.0", false); got != nil {
		t.Fatal("a program that everyone can change is run")
	}
	if os.Geteuid() != 0 {
		t.Skip("giving files away needs root")
	}
	_ = os.Chmod(d.file(b), 0o755)
	if err := os.Chown(d.file(b), 12345, 12345); err != nil {
		t.Skip(err)
	}
	for _, service := range []bool{false, true} {
		if got, err := d.pick("v1.0.0", service); got != nil || !errors.Is(err, errNotOurs) {
			t.Fatalf("another user's program is run: %v, %v", got, err)
		}
	}
	if _, _, err := d.RollBack("v1.0.0"); !errors.Is(err, errNotOurs) {
		t.Fatalf("rollback as another user: %v", err)
	}
	if err := os.Chown(d.file(b), os.Geteuid(), -1); err != nil {
		t.Fatal(err)
	}
	if got := picked(t, d, "v1.0.0", true); got != "v1.1.0" {
		t.Fatalf("starting it as another user undid the update: %s runs", got)
	}
}

func TestRollBack(t *testing.T) {
	d := testDir(t)
	if _, _, err := d.RollBack("v1.0.0"); err == nil {
		t.Fatal("nothing to undo")
	}
	use(t, d, put(t, d, "v1.1.0"), "v1.0.0")
	_ = d.confirm("v1.1.0")
	use(t, d, put(t, d, "v1.2.0"), "v1.1.0")
	_ = d.confirm("v1.2.0")

	if from, to, err := d.RollBack("v1.0.0"); from != "v1.2.0" || to != "v1.1.0" || err != nil {
		t.Fatalf("%s to %s, %v", from, to, err)
	}
	if got := picked(t, d, "v1.0.0", true); got != "v1.1.0" || !d.skips("v1.2.0") {
		t.Fatalf("%s runs", got)
	}
	if from, to, err := d.RollBack("v1.0.0"); from != "v1.1.0" || to != "v1.0.0" || err != nil {
		t.Fatalf("%s to %s, %v", from, to, err)
	}
	if got := picked(t, d, "v1.0.0", true); got != "v1.0.0" {
		t.Fatalf("%s runs", got)
	}
}

func TestNoPlaceForUpdates(t *testing.T) {
	var d Dir
	if got := picked(t, d, "v1.0.0", true); got != "v1.0.0" || d.trial("v1.0.0") || d.NewerRan("v1.0.0") || d.takeNotice() != nil {
		t.Fatal("no directory means no updates")
	}
}

// startAs makes this process look like one that was started as path, and
// records what it would become.
func startAs(t *testing.T, env ...string) *struct {
	path string
	env  []string
} {
	t.Helper()
	t.Setenv(launcherEnv, "")
	t.Setenv(updatedEnv, "")
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
	got := &struct {
		path string
		env  []string
	}{}
	old := execProcess
	execProcess = func(path string, _ []string, env []string) error {
		got.path, got.env = path, env
		return errors.New("still here")
	}
	t.Cleanup(func() { execProcess = old })
	return got
}

func TestLaunch(t *testing.T) {
	d := testDir(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	next := startAs(t)
	p, err := d.Launch("v1.0.0", true)
	if err != nil || next.path != "" || p != (Process{Installed: self}) {
		t.Fatalf("no update: %+v, %v, became %q", p, err, next.path)
	}

	b := put(t, d, "v1.1.0")
	use(t, d, b, "v1.0.0")
	next = startAs(t, updatedEnv+"=1")
	if _, err := d.Launch("v1.0.0", true); err == nil {
		t.Fatal("a failed start of the update is not reported")
	}
	if next.path != filepath.Join(d.Path, "media-ripper-v1.1.0") {
		t.Fatalf("became %q", next.path)
	}
	env := strings.Join(next.env, "\n")
	if !strings.Contains(env, launcherEnv+"="+self) || !strings.Contains(env, updatedEnv+"=1") {
		t.Fatalf("environment: %s", env)
	}

	// The update itself: it does not look for another, and knows what to
	// start again.
	next = startAs(t, launcherEnv+"=/usr/local/bin/media-ripper", updatedEnv+"=1")
	p, err = d.Launch("v1.1.0", true)
	if err != nil || next.path != "" || p != (Process{Installed: "/usr/local/bin/media-ripper", Updated: true}) {
		t.Fatalf("the update: %+v, %v, became %q", p, err, next.path)
	}
	if os.Getenv(launcherEnv)+os.Getenv(updatedEnv) != "" {
		t.Fatal("the programs it starts would get its environment")
	}
	if p.Restart() == nil || next.path != "/usr/local/bin/media-ripper" || !strings.Contains(strings.Join(next.env, "\n"), updatedEnv+"=1") {
		t.Fatalf("restart became %q", next.path)
	}
}

// What was left behind stays behind, however many versions one goes back.
func TestSkippedVersionsStaySkipped(t *testing.T) {
	d := testDir(t)
	use(t, d, put(t, d, "v1.1.0"), "v1.0.0")
	if err := d.confirm("v1.1.0"); err != nil {
		t.Fatal(err)
	}
	use(t, d, put(t, d, "v1.2.0"), "v1.1.0")
	for range maxStarts + 1 {
		picked(t, d, "v1.0.0", true)
	}
	if n := d.takeNotice(); n == nil || n.Version != "v1.2.0" || !n.Failed {
		t.Fatalf("told %+v", n)
	}
	if _, to, err := d.RollBack("v1.0.0"); err != nil || to != "v1.0.0" {
		t.Fatalf("%s, %v", to, err)
	}
	for version, want := range map[string]bool{"v1.1.0": true, "v1.2.0": true, "v1.2.1": false} {
		if d.skips(version) != want {
			t.Errorf("%s skipped: %v", version, !want)
		}
	}
	if (Dir{Path: t.TempDir()}).skips("v1.0.0") {
		t.Error("skipped without a reason")
	}
}

// The installed program was replaced by the version of the update that runs,
// and the next update does not start.
func TestInstalledByHandAfterAFailure(t *testing.T) {
	d := testDir(t)
	use(t, d, put(t, d, "v1.1.0"), "v1.0.0")
	if err := d.confirm("v1.1.0"); err != nil {
		t.Fatal(err)
	}
	use(t, d, put(t, d, "v1.2.0"), "v1.1.0")
	for range maxStarts {
		picked(t, d, "v1.1.0", true)
	}
	if got := picked(t, d, "v1.1.0", true); got != "v1.1.0" {
		t.Fatalf("%s runs", got)
	}
	if !d.skips("v1.2.0") {
		t.Error("it would be installed again")
	}
	if n := d.takeNotice(); n == nil || !n.Failed {
		t.Errorf("told %+v", n)
	}
}

func TestNewerRan(t *testing.T) {
	d := testDir(t)
	if d.NewerRan("v1.0.0") {
		t.Fatal("nothing else ran")
	}
	use(t, d, put(t, d, "v1.1.0"), "v1.0.0")
	if !d.NewerRan("v1.0.0") || d.NewerRan("v1.1.0") {
		t.Fatal("v1.1.0 ran")
	}
	if err := os.WriteFile(d.stateFile(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !d.NewerRan("v1.0.0") {
		t.Fatal("it cannot be known, so the config file must be read leniently")
	}
}

func TestStuck(t *testing.T) {
	for stat, want := range map[string]bool{
		"": false, "12 (media-ripper) S 1 12": false, "12 (media-ripper) D 1 12": true,
		"12 (a) D 1) R 1 12": false, "12 (a) S 1) D 1 12": true,
	} {
		if stuck(stat, "blk_execute_rq") != want {
			t.Errorf("%q: %v", stat, !want)
		}
		if stuck(stat, "rpc_wait_bit_killable") {
			t.Errorf("%q: stuck in a wait that can be ended", stat)
		}
	}
	if !stuck("12 (media-ripper) S 1 12", "request_wait_answer") {
		t.Error("a FUSE file system that does not answer is missed")
	}
	for try := 0; Stuck() != 0; try++ { // reading a file can take a moment
		if try == 100 {
			t.Fatal("this test is stuck")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
