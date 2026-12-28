package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/pipeline"
	"github.com/sourcequality/media-ripper/internal/store"
)

func init() { restartEvery = 5 * time.Millisecond }

type restartTest struct {
	*testing.T
	m         *pipeline.Manager
	srv       *httptest.Server
	server    *Server
	restarted chan bool
	refuse    atomic.Pointer[error]
}

func newRestartTest(t *testing.T) *restartTest {
	cfg := config.Default()
	cfg.Output.Path, cfg.Workspace, cfg.Auth.Enabled = t.TempDir(), t.TempDir(), false
	cfg.Path = filepath.Join(t.TempDir(), "config.yaml")
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt := &restartTest{T: t, m: pipeline.New(pipeline.Deps{Config: &cfg, Store: st}), restarted: make(chan bool, 9)}
	rt.server = &Server{Manager: rt.m, Store: st, Version: "test", Restart: func(now bool) { rt.restarted <- now },
		CanStart: func() error {
			if e := rt.refuse.Load(); e != nil {
				return *e
			}
			return nil
		}}
	rt.srv = httptest.NewServer(rt.server.Handler())
	t.Cleanup(rt.srv.Close)
	return rt
}

func (rt *restartTest) do(method, path, body string) (int, map[string]any) {
	rt.Helper()
	req, _ := http.NewRequest(method, rt.srv.URL+path, strings.NewReader(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		rt.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return resp.StatusCode, out
}

func (rt *restartTest) restarts(want bool) {
	rt.Helper()
	limit := 5 * time.Second
	if !want {
		limit = 50 * time.Millisecond
	}
	select {
	case now := <-rt.restarted:
		if !want {
			rt.Fatal("restarted")
		}
		if busy := rt.m.Busy() != ""; now != busy {
			rt.Fatalf("told now %v while busy %v", now, busy)
		}
	case <-time.After(limit):
		if want {
			rt.Fatal("no restart")
		}
	}
}

func TestRestartWhenIdle(t *testing.T) {
	rt := newRestartTest(t)
	if _, st := rt.do("GET", "/api/status?lean=1", ""); st["restart"] != nil {
		t.Fatalf("status: %v", st["restart"])
	}
	if code, r := rt.do("POST", "/api/restart", ""); code != 202 || r["state"] != "restarting" || r["next_url"] != "https://127.0.0.1:8080/" {
		t.Fatalf("%d %v", code, r)
	}
	rt.restarts(true)
	// Pressed twice.
	if code, r := rt.do("POST", "/api/restart", `{"now":true}`); code != 202 || r["state"] != "restarting" {
		t.Fatalf("%d %v", code, r)
	}
	rt.restarts(false)
}

func TestRestartWhileBusy(t *testing.T) {
	rt := newRestartTest(t)
	done := rt.m.Begin()
	if code, r := rt.do("POST", "/api/restart", "{}"); code != 200 || r["state"] != "busy" || r["busy"] != "task running" {
		t.Fatalf("%d %v", code, r)
	}
	rt.restarts(false)
	if _, st := rt.do("GET", "/api/status?lean=1", ""); st["restart"] != nil {
		t.Fatalf("status: %v", st["restart"])
	}

	// Wait, change one's mind, wait again.
	for range 2 {
		if code, r := rt.do("POST", "/api/restart", `{"wait":true}`); code != 202 || r["state"] != "waiting" {
			t.Fatalf("%d %v", code, r)
		}
		if _, st := rt.do("GET", "/api/status?lean=1", ""); st["restart"].(map[string]any)["busy"] != "task running" {
			t.Fatalf("status: %v", st["restart"])
		}
		rt.restarts(false)
		if code, _ := rt.do("DELETE", "/api/restart", ""); code != 200 {
			t.Fatal(code)
		}
	}
	done()
	rt.restarts(false)

	done = rt.m.Begin()
	rt.do("POST", "/api/restart", `{"wait":true}`)
	done()
	rt.restarts(true)
	rt.restarts(false) // once
}

func TestRestartAnyway(t *testing.T) {
	rt := newRestartTest(t)
	defer rt.m.Begin()()
	rt.do("POST", "/api/restart", `{"wait":true}`)
	if code, r := rt.do("POST", "/api/restart", `{"now":true}`); code != 202 || r["state"] != "restarting" {
		t.Fatalf("%d %v", code, r)
	}
	rt.restarts(true)
	rt.restarts(false)
}

func TestRestartWithSettingsThatDoNotStart(t *testing.T) {
	rt := newRestartTest(t)
	why := errors.New("listen :80: permission denied")
	rt.refuse.Store(&why)
	if code, r := rt.do("POST", "/api/restart", `{"now":true}`); code != 400 || r["error"] != why.Error() {
		t.Fatalf("%d %v", code, r)
	}
	rt.refuse.Store(nil)
	done := rt.m.Begin()
	rt.do("POST", "/api/restart", `{"wait":true}`)
	rt.refuse.Store(&why)
	done()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		_, st := rt.do("GET", "/api/status?lean=1", "")
		if r, _ := st["restart"].(map[string]any); r["state"] == "failed" && r["error"] == why.Error() {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("status: %v", st["restart"])
		}
	}
	rt.restarts(false)

	// It may work with other settings.
	cfg, _ := json.Marshal(map[string]any{"config": rt.m.Config()})
	if code, r := rt.do("PUT", "/api/config", string(cfg)); code != 200 {
		t.Fatalf("%d %v", code, r)
	}
	_, st := rt.do("GET", "/api/status?lean=1", "")
	if st["restart"] != nil || st["next_url"] != "https://127.0.0.1:8080/" {
		t.Fatalf("after a save: %v, %v", st["restart"], st["next_url"])
	}
	rt.server.Restart = nil
	if code, _ := rt.do("POST", "/api/restart", ""); code != 404 {
		t.Fatal(code)
	}
}

func TestAddressAfterRestart(t *testing.T) {
	for _, c := range []struct {
		listen, tls string
		enabled     bool
		runsTLS     bool
		host, want  string
		port        int // that it runs on, 0 for 8080
	}{
		{"0.0.0.0:8080", "off", true, false, "nas:8080", "", 0},
		{":9090", "off", true, false, "nas:8080", "http://nas:9090/", 0},
		{":8080", "auto", true, false, "nas:8080", "https://nas:8080/", 0},
		{":8080", "off", true, true, "nas:8080", "http://nas:8080/?http", 0},
		{":8443", "files", true, true, "[fd00::1]:8080", "https://[fd00::1]:8443/", 0},
		{":9090", "auto", true, true, "rip.example.com", "", 0}, // a proxy
		{":9090", "auto", true, true, "nas:443", "", 0},
		{":9090", "off", false, false, "nas:8080", "", 0},
		{":8443", "auto", true, true, "nas", "https://nas:8443/", 443},
		{":443", "auto", true, false, "[fd00::1]", "https://[fd00::1]:443/", 80},
		{":80", "off", true, false, "nas", "", 80},
		{":http-alt", "off", true, false, "nas:8080", "", 0}, // the same port by its name
		{":https", "auto", true, false, "nas:8080", "https://nas:443/", 0},
		{"", "auto", true, false, "nas:8080", "", 0},
	} {
		cfg := config.Default()
		cfg.Output.Path, cfg.Workspace = t.TempDir(), t.TempDir()
		cfg.Web.Listen, cfg.Web.TLS, cfg.Web.Enabled = c.listen, c.tls, c.enabled
		st, err := store.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		s := &Server{Manager: pipeline.New(pipeline.Deps{Config: &cfg, Store: st})}
		if c.runsTLS {
			s.TLS = &TLSInfo{}
		}
		r := httptest.NewRequest("GET", "/api/status", nil)
		r.Host = c.host
		if got := s.nextURL(r); got != "" {
			t.Fatalf("without a local address: %q", got)
		}
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.IPv4(10, 0, 0, 5), Port: cmp.Or(c.port, 8080)}))
		if got := s.nextURL(r); got != c.want {
			t.Errorf("%+v: got %q", c, got)
		}
	}
}
