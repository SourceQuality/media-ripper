package main

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sourcequality/media-ripper/internal/config"
)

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
		{"free port", func(c *config.Config) { c.Web.Listen = "127.0.0.1:0" }, ""},
		{"no such address", func(c *config.Config) { c.Web.Listen = "192.0.2.1:1" }, "listen"},
		{"no such address, same port", func(c *config.Config) { c.Web.Listen = "192.0.2.1:" + port }, "listen"},
		{"no address", func(c *config.Config) { c.Web.Listen = "8080" }, "port"},
		{"HTTPS off", func(c *config.Config) { c.Web.TLS = "off" }, ""},
		{"missing certificate", func(c *config.Config) { c.Web.TLS, c.Web.TLSCert, c.Web.TLSKey = "files", "/none.crt", "/none.key" }, "certificate"},
		{"web UI off", func(c *config.Config) { c.Web.Enabled, c.Web.Listen = false, "192.0.2.1:1" }, ""},
		{"workspace is a file", func(c *config.Config) { c.Workspace = "/dev/null/x" }, "workspace"},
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
