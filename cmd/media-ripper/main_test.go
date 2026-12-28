package main

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sourcequality/media-ripper/internal/config"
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
