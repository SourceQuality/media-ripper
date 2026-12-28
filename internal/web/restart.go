package web

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"time"
)

// Some settings only apply after a restart, which the settings page offers.
// It can wait until nothing is going on, as an update does.

// restartState is a restart that a person asked for, for the web page.
type restartState struct {
	// State is "busy" (nothing was done, a person has to choose), "waiting",
	// "restarting" or "failed".
	State string `json:"state"`
	Busy  string `json:"busy,omitempty"`
	Error string `json:"error,omitempty"`
	// URL is where the web page is after the restart, if that changes.
	URL string `json:"url,omitempty"`
}

var restartEvery = 2 * time.Second // tests

// restart starts the app again. While something is going on it needs to be
// told whether to restart anyway ("now") or to wait for it ("wait").
func (s *Server) restart(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Now  bool `json:"now"`
		Wait bool `json:"wait"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if s.Restart == nil {
		writeErr(w, http.StatusNotFound, errors.New("restart is not available"))
		return
	}
	if err := s.canStart(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	busy := s.Manager.Busy()
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.restarting.State == "restarting":
	case busy == "" || body.Now:
		s.restarting = restartState{State: "restarting"}
		go s.Restart(busy != "")
	case body.Wait:
		if s.restarting.State != "waiting" {
			go s.restartWhenIdle()
		}
		s.restarting = restartState{State: "waiting", Busy: busy}
	default:
		writeJSON(w, http.StatusOK, restartState{State: "busy", Busy: busy})
		return
	}
	writeJSON(w, http.StatusAccepted, s.restartLocked(r))
}

// cancelRestart ends the waiting for a restart.
func (s *Server) cancelRestart(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.restarting.State != "restarting" {
		s.restarting = restartState{}
	}
	writeJSON(w, http.StatusOK, s.restartLocked(r))
}

// restartWhenIdle restarts once nothing is going on, unless that is called
// off before.
func (s *Server) restartWhenIdle() {
	for {
		time.Sleep(restartEvery)
		busy := s.Manager.Busy()
		var err error
		if busy == "" {
			err = s.canStart()
		}
		s.mu.Lock()
		switch {
		case s.restarting.State != "waiting":
			s.mu.Unlock()
			return
		case busy != "":
			s.restarting.Busy = busy
			s.mu.Unlock()
			continue
		case err != nil:
			s.restarting = restartState{State: "failed", Error: err.Error()}
			s.mu.Unlock()
			return
		}
		s.restarting = restartState{State: "restarting"}
		s.mu.Unlock()
		s.Restart(false)
		return
	}
}

// canStart says why the app would not start with the saved settings.
func (s *Server) canStart() error {
	if s.CanStart == nil {
		return nil
	}
	return s.CanStart()
}

// restartLocked is the restart that was asked for, nil for none.
func (s *Server) restartLocked(r *http.Request) *restartState {
	if s.restarting.State == "" {
		return nil
	}
	out := s.restarting
	out.URL = s.nextURL(r)
	return &out
}

func (s *Server) restartView(r *http.Request) *restartState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.restartLocked(r)
}

// nextURL is the address of the web page after a restart, "" when it stays
// the same or cannot be known, as behind a proxy.
func (s *Server) nextURL(r *http.Request) string {
	local, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok {
		return ""
	}
	_, runs, err := net.SplitHostPort(local.String())
	if err != nil {
		return ""
	}
	host, port, err := net.SplitHostPort(r.Host)
	cfg := s.Manager.Config()
	_, next, err2 := net.SplitHostPort(cfg.Web.Listen)
	if err != nil || err2 != nil || port != runs || !cfg.Web.Enabled {
		return ""
	}
	https := cfg.Web.TLS != "off"
	if next == runs && https == (s.TLS != nil) {
		return ""
	}
	if https {
		return "https://" + net.JoinHostPort(host, next) + "/"
	}
	return "http://" + net.JoinHostPort(host, next) + "/"
}
