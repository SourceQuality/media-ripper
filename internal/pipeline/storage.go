package pipeline

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sourcequality/media-ripper/internal/notify"
)

// StorageStatus is the health of the library folder, which is often a
// network share: delivery stalls quietly when it goes away or crawls.
type StorageStatus struct {
	Path      string    `json:"path"`
	State     string    `json:"state"` // ok | slow | unreachable | error
	LatencyMS int64     `json:"latency_ms"`
	FreeBytes int64     `json:"free_bytes,omitempty"`
	Error     string    `json:"error,omitempty"`
	CheckedAt time.Time `json:"checked_at"`
}

// OK reports whether delivery can be expected to work.
func (s StorageStatus) OK() bool { return s.State == "ok" || s.State == "slow" }

var (
	storageInterval = time.Minute
	storageTimeout  = 20 * time.Second
	storageSlow     = 5 * time.Second
	// storageAlertAfter is how long probes must keep failing before anyone
	// is told. A big copy can delay a probe past storageTimeout while the
	// share is fine; a real outage lasts.
	storageAlertAfter = 10 * time.Minute
)

// storageMonitor probes the library folder by writing and removing a small
// file. A probe stuck on an unresponsive NFS server is never stacked: the
// next round reports it as unreachable until it returns.
type storageMonitor struct {
	mu       sync.Mutex
	status   StorageStatus
	inFlight bool
	// downSince is when probes started failing; alerted, that a notice went out.
	downSince time.Time
	alerted   bool
	// hanging counts the looks at the library that were given up on.
	hanging atomic.Int32
}

func (s *storageMonitor) get() StorageStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// libraryWait is how long a web page waits for a look at the library, and
// libraryCheckWait how long an import or a check does: disks may have to spin
// up first.
var (
	libraryWait      = 2 * time.Second
	libraryCheckWait = 30 * time.Second
	libraryPoll      = 50 * time.Millisecond
)

// lookAtLibrary runs a look at files in the library for the web UI and
// reports whether it ended. On a network share that is down it only ends when
// the share is back: the page does without what it would find, and no other
// look is begun before that.
func (m *Manager) lookAtLibrary(look func()) bool {
	return m.storage.hanging.Load() == 0 && m.lookWithin(libraryWait, look)
}

// lookWithin is lookAtLibrary with another limit, within which it also waits
// for an earlier look that hangs. What look sets must not be used when it did
// not end, as it may still do so.
func (m *Manager) lookWithin(limit time.Duration, look func()) bool {
	hanging, end := &m.storage.hanging, time.After(limit)
	for hanging.Load() > 0 {
		select {
		case <-end:
			return false
		case <-time.After(libraryPoll):
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		look()
	}()
	select {
	case <-done:
		return true
	case <-end:
		hanging.Add(1)
		go func() {
			<-done
			hanging.Add(-1)
		}()
		return false
	}
}

func (m *Manager) watchStorage(ctx context.Context) {
	t := time.NewTicker(storageInterval)
	defer t.Stop()
	for {
		m.checkStorage(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (m *Manager) checkStorage(ctx context.Context) {
	cfg := m.Config()
	path := cfg.Output.Path
	st := &m.storage
	st.mu.Lock()
	if st.inFlight {
		st.mu.Unlock()
		m.setStorage(StorageStatus{Path: path, State: "unreachable", Error: fmt.Sprintf("no response for %s", storageInterval), CheckedAt: time.Now()})
		return
	}
	st.inFlight = true
	st.mu.Unlock()

	done := make(chan StorageStatus, 1)
	go func() {
		res := probeStorage(path)
		st.mu.Lock()
		st.inFlight = false
		st.mu.Unlock()
		done <- res
	}()
	select {
	case res := <-done:
		m.setStorage(res)
	case <-time.After(storageTimeout):
		m.setStorage(StorageStatus{Path: path, State: "unreachable", Error: fmt.Sprintf("no response within %s", storageTimeout), CheckedAt: time.Now()})
	case <-ctx.Done():
	}
}

func probeStorage(path string) StorageStatus {
	start := time.Now()
	res := StorageStatus{Path: path, CheckedAt: start}
	err := func() error {
		if err := os.MkdirAll(path, 0o775); err != nil {
			return err
		}
		f, err := os.CreateTemp(path, ".media-ripper-probe-*")
		if err != nil {
			return err
		}
		name := f.Name()
		_, werr := f.Write([]byte("ok"))
		serr := f.Sync()
		cerr := f.Close()
		rerr := os.Remove(name)
		for _, e := range []error{werr, serr, cerr, rerr} {
			if e != nil {
				return e
			}
		}
		return nil
	}()
	res.LatencyMS = time.Since(start).Milliseconds()
	switch {
	case err != nil:
		res.State, res.Error = "error", err.Error()
	case time.Since(start) > storageSlow:
		res.State = "slow"
	default:
		res.State = "ok"
	}
	if free, _, err := diskSpace(path); err == nil {
		res.FreeBytes = free
	}
	return res
}

// setStorage records a probe result. A share that stays unusable is
// announced, and its return only if that went out, so a share that drops out
// mid-evening is noticed without a notice for every slow moment.
func (m *Manager) setStorage(next StorageStatus) {
	now := time.Now()
	st := &m.storage
	st.mu.Lock()
	prev := st.status
	st.status = next
	var alert, back bool
	if next.OK() {
		back = st.alerted
		st.downSince, st.alerted = time.Time{}, false
	} else {
		if st.downSince.IsZero() {
			st.downSince = now
		}
		if !st.alerted && now.Sub(st.downSince) >= storageAlertAfter {
			st.alerted, alert = true, true
		}
	}
	st.mu.Unlock()
	if next.OK() && !prev.OK() {
		m.mu.Lock()
		ctx := m.runCtx
		m.mu.Unlock()
		if ctx != nil {
			m.running.Add(1)
			go func() {
				defer m.running.Done()
				m.retryFailedDeliveries(ctx)
			}()
		}
	}
	switch {
	case !next.OK() && (prev.State == "" || prev.OK()):
		m.log.Warn("library storage", "path", next.Path, "state", next.State, "err", next.Error)
	case next.OK() && prev.State != "" && !prev.OK():
		m.log.Info("library storage recovered", "path", next.Path, "latency_ms", next.LatencyMS)
	}
	ev := notify.Event{Type: "storage", Title: next.Path, Error: next.Error}
	switch {
	case alert:
		ev.Match = next.State
	case back:
		ev.Match = "recovered"
	default:
		return
	}
	m.rt.Load().notifier.Send(context.Background(), ev)
}
