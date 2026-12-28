package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/updates"
)

// The port in use is free again after a restart, but only this app's.
func TestCanListen(t *testing.T) {
	own, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer own.Close()
	now := own.Addr().String()
	_, port, _ := net.SplitHostPort(now)
	try := func(addr, now, want string) {
		t.Helper()
		if err := canListen(addr, now); (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s instead of %s: %v, want %q", addr, now, err, want)
		}
	}
	try(now, now, "")
	try(":"+port, now, "")
	try("0.0.0.0:"+port, now, "")
	try("127.0.0.2:"+port, now, "")
	try("192.0.2.1:"+port, now, "assign")
	try("192.0.2.1:"+port, ":"+port, "assign")
	try("127.0.0.1:"+port, ":"+port, "")
	try(now, "", "in use")
	try("", now, "port missing")
	try(":", now, "port missing")
	try("127.0.0.1:0", now, "port missing")

	other, err := net.Listen("tcp", "127.0.0.2:"+port)
	if err != nil {
		t.Skip(err)
	}
	defer other.Close()
	try(now, now, "")
	try(":"+port, now, "in use")
	try("0.0.0.0:"+port, now, "in use")
	try("127.0.0.2:"+port, now, "in use")
}

func freeAddr(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// A restart from the web UI must not end in an app that does not come up.
func TestCanStart(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	inUse := taken.Addr().String()
	_, port, _ := net.SplitHostPort(inUse)
	running := config.Default()
	running.Web.Listen = inUse // this process is the app that uses it

	cases := []struct {
		name   string
		change func(c *config.Config)
		want   string // "" for one that starts
	}{
		{"nothing changed", func(*config.Config) {}, ""},
		{"all addresses, same port", func(c *config.Config) { c.Web.Listen = ":" + port }, ""},
		{"free port", func(c *config.Config) { c.Web.Listen = freeAddr(t) }, ""},
		{"no port", func(c *config.Config) { c.Web.Listen = "" }, "port missing"},
		{"no such address", func(c *config.Config) { c.Web.Listen = "192.0.2.1:1" }, "listen"},
		{"no such address, same port", func(c *config.Config) { c.Web.Listen = "192.0.2.1:" + port }, "listen"},
		{"no address", func(c *config.Config) { c.Web.Listen = "8080" }, "port"},
		{"HTTPS off", func(c *config.Config) { c.Web.TLS = "off" }, ""},
		{"missing certificate", func(c *config.Config) { c.Web.TLS, c.Web.TLSCert, c.Web.TLSKey = "files", "/none.crt", "/none.key" }, "certificate"},
		{"web UI off", func(c *config.Config) { c.Web.Enabled, c.Web.Listen = false, "192.0.2.1:1" }, ""},
		{"workspace is a file", func(c *config.Config) { c.Workspace = "/dev/null/x" }, "workspace"},
		{"no folder for rips", func(c *config.Config) {
			_ = os.MkdirAll(c.StateDir(), 0o755)
			_ = os.Symlink("/none/rips", c.RipDir())
		}, "workspace"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			next := config.Default()
			next.Output.Path, next.Workspace, next.Web.Listen = dir, filepath.Join(dir, "work"), inUse
			c.change(&next)
			path := filepath.Join(dir, "config.yaml")
			if err := next.Save(path); err != nil {
				t.Fatal(err)
			}
			err := canStart(path, &running)
			if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
		})
	}

	// The port of another program.
	other := config.Default()
	other.Web.Listen = ":1"
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("output:\n  path: "+dir+"\nworkspace: "+dir+"/work\nweb:\n  listen: "+inUse+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := canStart(path, &other); err == nil || !strings.Contains(err.Error(), "in use") {
		t.Fatalf("a port in use: %v", err)
	}
	if err := os.WriteFile(path, []byte("output: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := canStart(path, &other); err == nil {
		t.Fatal("a broken config file")
	}
}

// daemon runs the app with settings of its own until the test ends.
func daemon(t *testing.T, change func(c *config.Config)) (url string, ended <-chan error) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	cfg := config.Default()
	cfg.Output.Path, cfg.Workspace = filepath.Join(dir, "library"), filepath.Join(dir, "work")
	cfg.Web.Listen, cfg.Web.TLS, cfg.Auth.Enabled = freeAddr(t), "off", false
	cfg.Drives, cfg.Updates.Check = []string{filepath.Join(dir, "drive")}, false
	cfg.MakeMKV.Binary, cfg.MakeMKV.CheckKey = "true", false
	cfg.Metadata.Provider, cfg.Metadata.TheDiscDB.Enabled = "none", false
	change(&cfg)
	path := filepath.Join(dir, "config.yaml")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- runDaemon(path, updates.Process{Installed: "/none"}) }()
	return "http://" + cfg.Web.Listen, done
}

// code is the status of an answer, 0 for none.
func code(method, url string) int {
	req, _ := http.NewRequest(method, url, nil)
	res, err := (&http.Client{Timeout: time.Second}).Do(req)
	if err != nil {
		return 0
	}
	_ = res.Body.Close()
	return res.StatusCode
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not in time: " + what)
		}
	}
}

// The web UI and the drives are there before MakeMKV has answered.
func TestWebStartsFirst(t *testing.T) {
	slow := filepath.Join(t.TempDir(), "makemkvcon")
	if err := os.WriteFile(slow, []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	url, ended := daemon(t, func(c *config.Config) { c.MakeMKV.Binary = slow })
	eventually(t, "a drive", func() bool {
		res, err := http.Get(url + "/api/status")
		if err != nil {
			return false
		}
		defer res.Body.Close()
		var st struct{ Drives []any }
		return json.NewDecoder(res.Body).Decode(&st) == nil && len(st.Drives) == 1
	})
	if got := code("POST", url+"/api/restart"); got != http.StatusAccepted {
		t.Fatalf("restart: %d", got)
	}
	select {
	case err := <-ended:
		if !errors.Is(err, errRestart) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no restart")
	}
}

// The web UI answers until the app is about to start again, but starts
// nothing new.
func TestWebStopsLast(t *testing.T) {
	var stuck atomic.Int32
	stuck.Store(1)
	stuckThreads = func() int { return int(stuck.Load()) }
	t.Cleanup(func() { stuckThreads = updates.Stuck })
	url, ended := daemon(t, func(*config.Config) {})
	eventually(t, "status", func() bool { return code("GET", url+"/api/status") == http.StatusOK })
	if got := code("POST", url+"/api/imports/check"); got == http.StatusServiceUnavailable {
		t.Fatal("refused before the restart")
	}
	if got := code("POST", url+"/api/restart"); got != http.StatusAccepted {
		t.Fatalf("restart: %d", got)
	}
	eventually(t, "changes to be refused", func() bool { return code("POST", url+"/api/imports/check") == http.StatusServiceUnavailable })
	time.Sleep(300 * time.Millisecond) // the rest has long stopped
	if got := code("GET", url+"/api/status"); got != http.StatusOK {
		t.Fatalf("status during the restart: %d", got)
	}
	select {
	case err := <-ended:
		t.Fatalf("ended with a drive that does not answer: %v", err)
	default:
	}
	stuck.Store(0)
	if err := <-ended; !errors.Is(err, errRestart) {
		t.Fatal(err)
	}
	if got := code("GET", url+"/healthz"); got != 0 {
		t.Fatalf("still up: %d", got)
	}
}

// A start that ends with an error has failed, and still counts as one.
func TestFailedStartCounts(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	_, ended := daemon(t, func(c *config.Config) {
		c.Web.Listen = taken.Addr().String()
		home, _ := os.UserHomeDir()
		dir := filepath.Join(home, ".media-ripper", "updates")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		state := fmt.Sprintf(`{"current": {"version": %q}, "starts": 1}`, version)
		if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(state), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	if err := <-ended; err == nil {
		t.Fatal("started without its port")
	}
	time.Sleep(100 * time.Millisecond)
	data, err := os.ReadFile(filepath.Join(updatesDir().Path, "state.json"))
	if err != nil || !strings.Contains(string(data), `"starts": 1`) {
		t.Fatalf("%s %v", data, err)
	}
}

// Told to stop, the web UI goes at once.
func TestStop(t *testing.T) {
	url, ended := daemon(t, func(*config.Config) {})
	eventually(t, "status", func() bool { return code("GET", url+"/api/status") == http.StatusOK })
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	eventually(t, "the web UI to stop", func() bool { return code("GET", url+"/healthz") == 0 })
}
