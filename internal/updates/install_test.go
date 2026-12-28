package updates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeGitHub publishes one release.
type fakeGitHub struct {
	*httptest.Server
	mu        sync.Mutex
	tag, file string
	asset     map[string]any
	downloads atomic.Int32
}

func github(t *testing.T, tag string) *fakeGitHub {
	g := &fakeGitHub{}
	g.publish(tag)
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		switch r.URL.Path {
		case "/repos/o/r/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": g.tag, "html_url": "https://github.com/o/r/releases/tag/" + g.tag,
				"assets": []any{map[string]any{"id": 1, "name": "config.example.yaml"}, g.asset}})
		case "/repos/o/r/releases/assets/7":
			if r.Header.Get("Accept") != "application/octet-stream" {
				t.Errorf("asked for %q", r.Header.Get("Accept"))
			}
			g.downloads.Add(1)
			_, _ = w.Write([]byte(g.file))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(g.Close)
	return g
}

func (g *fakeGitHub) publish(tag string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tag, g.file = tag, program(tag)
	g.asset = map[string]any{"id": 7, "name": assetName(), "state": "uploaded", "size": len(g.file), "digest": "sha256:" + sum(g.file)}
}

func quickly(t *testing.T) {
	old := []time.Duration{checkEvery, retryAfter, busyEvery, quietFor, healthyAfter}
	checkEvery, retryAfter, busyEvery, quietFor, healthyAfter = 20*time.Millisecond, 20*time.Millisecond, 5*time.Millisecond, 30*time.Millisecond, 30*time.Millisecond
	t.Cleanup(func() {
		checkEvery, retryAfter, busyEvery, quietFor, healthyAfter = old[0], old[1], old[2], old[3], old[4]
	})
}

type watched struct {
	*Watcher
	set       atomic.Pointer[Settings]
	busy      atomic.Pointer[string]
	restarted chan struct{}
	told      chan Notice
}

func (w *watched) setBusy(s string) { w.busy.Store(&s) }

func watch(t *testing.T, g *fakeGitHub, d Dir, current string) *watched {
	w := &watched{restarted: make(chan struct{}, 1), told: make(chan Notice, 1)}
	w.set.Store(&Settings{Check: true, Auto: true, Repo: "o/r"})
	w.setBusy("")
	w.Watcher = &Watcher{Current: current, APIBase: g.URL, Dir: d,
		Settings: func() Settings { return *w.set.Load() },
		Busy:     func() string { return *w.busy.Load() },
		Restart:  func() { w.restarted <- struct{}{} },
		Tell:     func(n Notice) { w.told <- n }}
	return w
}

func (w *watched) start(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); w.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
}

func (w *watched) waitRestart(t *testing.T) {
	t.Helper()
	select {
	case <-w.restarted:
	case <-time.After(5 * time.Second):
		t.Fatalf("no restart: %+v", w.Status())
	}
}

// waitStatus waits until ok accepts the status, nil included.
func (w *watched) waitStatus(t *testing.T, what string, ok func(s *Status) bool) *Status {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(2 * time.Millisecond) {
		s := w.Status()
		if ok(s) {
			return s
		}
		if time.Now().After(end) {
			t.Fatalf("%s: %+v", what, s)
		}
	}
}

func (w *watched) stays(t *testing.T, what string) {
	t.Helper()
	select {
	case <-w.restarted:
		t.Fatal("restarted: " + what)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestUpdatesByItself(t *testing.T) {
	quickly(t)
	g, d := github(t, "v1.1.0"), testDir(t)
	w := watch(t, g, d, "v1.0.0")
	w.setBusy("rip in progress")
	w.start(t)
	s := w.waitStatus(t, "waiting for the rip", func(s *Status) bool { return s != nil && s.State == Waiting })
	if s.Busy != "rip in progress" || !s.Auto || !s.CanInstall || s.Tag != "v1.1.0" {
		t.Fatalf("status %+v", s)
	}
	w.stays(t, "a disc is in progress")
	if got := picked(t, d, "v1.0.0", true); got != "v1.0.0" {
		t.Fatalf("a restart during the rip would run %s", got)
	}
	w.setBusy("")
	w.waitRestart(t)
	if got := w.Status().State; got != Restarting {
		t.Fatalf("state %s", got)
	}
	if n := g.downloads.Load(); n != 1 {
		t.Fatalf("downloaded %d times", n)
	}
	if got := picked(t, d, "v1.0.0", true); got != "v1.1.0" {
		t.Fatalf("%s runs after the restart", got)
	}

	// The new version tells once it has stayed up.
	w = watch(t, g, d, "v1.1.0")
	w.start(t)
	select {
	case n := <-w.told:
		if n != (Notice{Version: "v1.1.0"}) || d.trial("v1.1.0") {
			t.Fatalf("told %+v", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing told")
	}
	if w.Status() != nil {
		t.Fatalf("status %+v", w.Status())
	}
	w.stays(t, "it is up to date")
}

func TestUpdateOnlyWhenAsked(t *testing.T) {
	quickly(t)
	quietFor = time.Hour // a person does not wait for it
	g, d := github(t, "v1.1.0"), testDir(t)
	w := watch(t, g, d, "v1.0.0")
	w.set.Store(&Settings{Check: true, Repo: "o/r"})
	if err := w.Install(); err == nil {
		t.Fatal("nothing to install yet")
	}
	w.start(t)
	s := w.waitStatus(t, "finding it", func(s *Status) bool { return s != nil })
	if s.State != Available || s.Auto || !s.CanInstall {
		t.Fatalf("status %+v", s)
	}
	w.stays(t, "nobody asked for it")
	if g.downloads.Load() != 0 {
		t.Fatal("downloaded without being asked")
	}
	if err := w.Install(); err != nil {
		t.Fatal(err)
	}
	w.waitRestart(t)
}

func TestSettingsApplyAtOnce(t *testing.T) {
	quickly(t)
	checkEvery, retryAfter = time.Hour, time.Hour
	w := watch(t, github(t, "v1.1.0"), testDir(t), "v1.0.0")
	w.set.Store(&Settings{Auto: true, Repo: "o/r"})
	w.start(t)
	w.stays(t, "checking is off")
	if w.Check(context.Background()) == nil || w.Status() != nil {
		t.Fatal("checking is off")
	}
	w.set.Store(&Settings{Check: true, Auto: true, Repo: "o/r"})
	w.waitRestart(t)
}

func TestVersionThatFailedIsNotInstalledAgain(t *testing.T) {
	quickly(t)
	g, d := github(t, "v1.1.0"), testDir(t)
	use(t, d, put(t, d, "v1.1.0"), "v1.0.0")
	for range maxStarts + 1 {
		picked(t, d, "v1.0.0", true)
	}
	w := watch(t, g, d, "v1.0.0")
	w.start(t)
	if n := <-w.told; n != (Notice{Version: "v1.1.0", Failed: true}) {
		t.Fatalf("told %+v", n)
	}
	s := w.waitStatus(t, "finding it", func(s *Status) bool { return s != nil })
	if s.Auto || !s.CanInstall {
		t.Fatalf("status %+v", s)
	}
	w.stays(t, "it has failed before")
	g.publish("v1.1.1")
	w.waitRestart(t)
	if got := picked(t, d, "v1.0.0", true); got != "v1.1.1" {
		t.Fatalf("%s runs", got)
	}
}

func TestNewerReleaseWhileWaiting(t *testing.T) {
	quickly(t)
	g, d := github(t, "v1.1.0"), testDir(t)
	w := watch(t, g, d, "v1.0.0")
	w.setBusy("disc in drive")
	w.start(t)
	w.waitStatus(t, "waiting", func(s *Status) bool { return s != nil && s.State == Waiting })
	g.publish("v1.2.0")
	w.waitStatus(t, "waiting with the newer one", func(s *Status) bool { return s.State == Waiting && s.Tag == "v1.2.0" })
	w.setBusy("")
	w.waitRestart(t)
	if got := picked(t, d, "v1.0.0", true); got != "v1.2.0" {
		t.Fatalf("%s runs", got)
	}
}

func TestBadDownloadsAreNotUsed(t *testing.T) {
	cases := map[string]struct {
		change func(g *fakeGitHub)
		want   string
	}{
		"other content":  {func(g *fakeGitHub) { g.file = strings.Replace(g.file, "echo", "Echo", 1) }, "checksum"},
		"cut short":      {func(g *fakeGitHub) { g.file = g.file[:9] }, "bytes"},
		"too long":       {func(g *fakeGitHub) { g.file += "more" }, "bytes"},
		"other version":  {func(g *fakeGitHub) { g.set(program("v9.9.9")) }, "v9.9.9"},
		"does not run":   {func(g *fakeGitHub) { g.set("#!/bin/sh\nexit 3\n") }, "does not run"},
		"not a program":  {func(g *fakeGitHub) { g.set("\x7fELF nonsense") }, "does not run"},
		"asset missing":  {func(g *fakeGitHub) { g.asset["id"] = 8 }, "404"},
		"no such file":   {func(g *fakeGitHub) { g.asset["name"] = "media-ripper-plan9-mips" }, "has no " + assetName()},
		"half uploaded":  {func(g *fakeGitHub) { g.asset["state"] = "starter" }, "has no " + assetName()},
		"no checksum":    {func(g *fakeGitHub) { g.asset["digest"] = nil }, "no checksum"},
		"far too large":  {func(g *fakeGitHub) { g.asset["size"] = maxBuildSize + 1 }, "size"},
		"odd tag":        {func(g *fakeGitHub) { g.tag = "v1.1.0-rc1/../x" }, "version name"},
		"checksum is ..": {func(g *fakeGitHub) { g.asset["digest"] = "sha256:../../x" }, "checksum"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			g, d := github(t, "v1.1.0"), testDir(t)
			c.change(g)
			w := watch(t, g, d, "v1.0.0")
			ctx := context.Background()
			r, err := w.Latest(ctx, w.Settings())
			if err != nil {
				t.Fatal(err)
			}
			if _, err = w.fetch(ctx, r); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
			if got := files(t, d); got != "" {
				t.Fatalf("left over: %s", got)
			}
		})
	}
}

func (g *fakeGitHub) set(content string) {
	g.file = content
	g.asset["size"], g.asset["digest"] = len(content), "sha256:"+sum(content)
}

func TestFailedDownloadIsShownAndRetried(t *testing.T) {
	quickly(t)
	retryAfter = 100 * time.Millisecond
	g, d := github(t, "v1.1.0"), testDir(t)
	good := g.file
	g.file = "nothing"
	w := watch(t, g, d, "v1.0.0")
	w.start(t)
	s := w.waitStatus(t, "the error", func(s *Status) bool { return s != nil && s.Error != "" })
	if s.State != Available || !strings.Contains(s.Error, "bytes") {
		t.Fatalf("status %+v", s)
	}
	g.mu.Lock()
	g.file = good
	g.mu.Unlock()
	w.waitRestart(t)
}

func TestDownloadIsKeptOverARestart(t *testing.T) {
	g, d := github(t, "v1.1.0"), testDir(t)
	for range 2 {
		w := watch(t, g, d, "v1.0.0")
		r, err := w.Latest(context.Background(), w.Settings())
		if err != nil {
			t.Fatal(err)
		}
		b, err := w.fetch(context.Background(), r)
		if err != nil || b.Version != "v1.1.0" {
			t.Fatalf("%+v, %v", b, err)
		}
	}
	if n := g.downloads.Load(); n != 1 {
		t.Fatalf("downloaded %d times", n)
	}
}

func TestOnlyShownWithoutARestart(t *testing.T) {
	quickly(t)
	g := github(t, "v1.1.0")
	for name, change := range map[string]func(w *watched){
		"no restart":   func(w *watched) { w.Restart = nil },
		"no directory": func(w *watched) { w.Dir = Dir{} },
	} {
		t.Run(name, func(t *testing.T) {
			w := watch(t, g, testDir(t), "v1.0.0")
			change(w)
			w.start(t)
			s := w.waitStatus(t, "finding it", func(s *Status) bool { return s != nil })
			if s.CanInstall || s.Auto || w.Install() == nil {
				t.Fatalf("status %+v", s)
			}
		})
	}
	if g.downloads.Load() != 0 {
		t.Fatal("downloaded")
	}
}

func TestSettingsThatWouldNotStart(t *testing.T) {
	quickly(t)
	g, d := github(t, "v1.1.0"), testDir(t)
	w := watch(t, g, d, "v1.0.0")
	var port atomic.Bool
	w.Ready = func() error {
		if !port.Load() {
			return errors.New("listen :80: permission denied")
		}
		return nil
	}
	w.start(t)
	w.waitStatus(t, "the reason", func(s *Status) bool { return s != nil && strings.Contains(s.Error, "permission denied") })
	w.stays(t, "it would not start")
	port.Store(true)
	w.waitRestart(t)
}

func TestSharedDirectoryIsNotUsed(t *testing.T) {
	g, d := github(t, "v1.1.0"), testDir(t)
	if err := os.Chmod(d.Path, 0o777); err != nil {
		t.Fatal(err)
	}
	w := watch(t, g, d, "v1.0.0")
	r, err := w.Latest(context.Background(), w.Settings())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.fetch(context.Background(), r); err == nil || g.downloads.Load() != 0 {
		t.Fatalf("%v, downloaded %d times", err, g.downloads.Load())
	}
}

func TestCannotSwitch(t *testing.T) {
	quickly(t)
	g, d := github(t, "v1.1.0"), testDir(t)
	if err := os.Mkdir(d.stateFile(), 0o700); err != nil { // saving fails
		t.Fatal(err)
	}
	w := watch(t, g, d, "v1.0.0")
	w.start(t)
	w.waitStatus(t, "the error", func(s *Status) bool { return s != nil && s.Error != "" })
	w.stays(t, "the update could not be put in place")
}

// A release of a repository that the settings no longer name is not installed.
func TestRepositoryChanged(t *testing.T) {
	quickly(t)
	checkEvery, retryAfter = time.Hour, time.Hour
	for _, repo := range []string{"", "o/gone"} {
		w := watch(t, github(t, "v1.1.0"), testDir(t), "v1.0.0")
		w.setBusy("disc in drive")
		w.start(t)
		w.waitStatus(t, "waiting", func(s *Status) bool { return s != nil && s.State == Waiting })
		w.set.Store(&Settings{Check: true, Auto: true, Repo: repo})
		if s := w.Status(); s != nil {
			t.Fatalf("repository %q: %+v", repo, s)
		}
		w.setBusy("")
		w.stays(t, "it is from the repository before")
		if err := w.Check(context.Background()); err == nil {
			t.Fatalf("repository %q: checked", repo)
		}
	}
}

// The same version published again is downloaded again.
func TestReleasePublishedAgain(t *testing.T) {
	quickly(t)
	g, d := github(t, "v1.1.0"), testDir(t)
	w := watch(t, g, d, "v1.0.0")
	w.setBusy("disc in drive")
	w.start(t)
	w.waitStatus(t, "waiting", func(s *Status) bool { return s != nil && s.State == Waiting })
	g.mu.Lock()
	g.set(program("v1.1.0") + "# better\n")
	want := sum(g.file)
	g.mu.Unlock()
	for end := time.Now().Add(5 * time.Second); g.downloads.Load() < 2; time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not downloaded again")
		}
	}
	w.setBusy("")
	w.waitRestart(t)
	if b, err := d.pick("v1.0.0", true); err != nil || b.SHA256 != want {
		t.Fatalf("%+v, %v", b, err)
	}
}

// The quiet time counts from when a person last did something, unless they
// ask for the update.
func TestNotWhileSomebodyUsesTheApp(t *testing.T) {
	quickly(t)
	w := watch(t, github(t, "v1.1.0"), testDir(t), "v1.0.0")
	var using atomic.Bool
	using.Store(true)
	left := time.Now()
	w.Used = func() time.Time {
		if using.Load() {
			return time.Now()
		}
		return left
	}
	w.start(t)
	w.waitStatus(t, "waiting", func(s *Status) bool { return s != nil && s.State == Waiting && s.Busy == "" })
	w.stays(t, "somebody uses it")
	using.Store(false)
	w.waitRestart(t)

	w = watch(t, github(t, "v1.1.0"), testDir(t), "v1.0.0")
	w.Used = time.Now
	w.start(t)
	w.waitStatus(t, "waiting", func(s *Status) bool { return s != nil && s.State == Waiting })
	if err := w.Install(); err != nil {
		t.Fatal(err)
	}
	w.waitRestart(t)
}

// An app that restarts for another reason starts the update that waits.
func TestRestartWhileAnUpdateWaits(t *testing.T) {
	quickly(t)
	for _, asked := range []bool{false, true} {
		g, d := github(t, "v1.1.0"), testDir(t)
		use(t, d, put(t, d, "v1.0.5"), "v1.0.0")
		w := watch(t, g, d, "v1.0.5")
		w.setBusy("rip in progress")
		w.set.Store(&Settings{Check: true, Auto: !asked, Repo: "o/r"})
		w.start(t)
		if asked {
			w.waitStatus(t, "finding it", func(s *Status) bool { return s != nil })
			w.UseReady()
			if got := picked(t, d, "v1.0.0", true); got != "v1.0.5" {
				t.Fatalf("%s runs, and nobody asked for it", got)
			}
			if err := w.Install(); err != nil {
				t.Fatal(err)
			}
		}
		w.waitStatus(t, "waiting", func(s *Status) bool { return s != nil && s.State == Waiting })
		w.UseReady()
		w.UseReady() // as when both restart at the same time
		if s, err := d.load(); err != nil || s.Current.Version != "v1.1.0" || s.Previous == nil || s.Previous.Version != "v1.0.5" {
			t.Fatalf("asked %v: %+v, %v", asked, s, err)
		}
	}
}

func TestErrorsLeaveOutTheSignedAddress(t *testing.T) {
	g := github(t, "v1.1.0")
	to := httptest.NewServer(http.RedirectHandler("http://127.0.0.1:1/file?sig=SECRET", http.StatusFound))
	defer to.Close()
	w := watch(t, g, testDir(t), "v1.0.0")
	r, err := w.Latest(context.Background(), w.Settings())
	if err != nil {
		t.Fatal(err)
	}
	w.APIBase = to.URL
	_, err1 := w.fetch(context.Background(), r)
	_, err2 := w.Latest(context.Background(), w.Settings())
	for _, err := range []error{err1, err2} {
		if err == nil || strings.Contains(err.Error(), "SECRET") || !strings.Contains(err.Error(), "refused") {
			t.Fatalf("got %v", err)
		}
	}
}

func ExampleStatus() {
	j, _ := json.Marshal(&Status{Release: Release{Tag: "v1.1.0", URL: "https://github.com/o/r"}, State: Waiting, Auto: true, CanInstall: true, Busy: "disc in drive"})
	fmt.Println(string(j))
	// Output: {"tag":"v1.1.0","url":"https://github.com/o/r","state":"waiting","auto":true,"can_install":true,"busy":"disc in drive"}
}
