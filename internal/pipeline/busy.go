package pipeline

import (
	"context"
	"fmt"
	"time"

	"github.com/sourcequality/media-ripper/internal/drive"
	"github.com/sourcequality/media-ripper/internal/notify"
	"github.com/sourcequality/media-ripper/internal/updates"
)

// An update restarts the service. A rip would survive that, but starts its
// title over, so an update waits until a restart goes unnoticed.

// Begin marks something a person asked for as being done, until done is
// called.
func (m *Manager) Begin() (done func()) {
	m.asked.Add(1)
	return func() { m.asked.Add(-1) }
}

// Busy says what a restart would interrupt or forget, "" for nothing.
func (m *Manager) Busy() string {
	m.mu.Lock()
	runners := append([]*runner(nil), m.runners...)
	finishing, joining := len(m.finishing) > 0, len(m.joining) > 0
	reading := len(m.fileReads) > 0 || len(m.previews) > 0 || len(m.folderReading) > 0
	for _, r := range m.folderWanted {
		reading = reading || time.Since(r.at) <= time.Hour
	}
	m.mu.Unlock()
	for _, r := range runners {
		if why := r.busy(); why != "" {
			return why
		}
	}
	switch {
	case finishing || m.redelivering.Load():
		return "copying"
	case joining:
		return "joining discs"
	case !reviewMu.TryLock():
		return "importing"
	}
	reviewMu.Unlock()
	switch {
	case reading:
		return "reading files"
	case m.asked.Load() > 0:
		return "working"
	}
	return ""
}

func (r *runner) busy() string {
	if !r.idle() {
		if job := r.current().Snapshot(); job.Stage == StageLabelling {
			return "disc waiting for labels"
		}
		return "disc in progress"
	}
	r.mu.Lock()
	opened, lost, inside, next := r.drv != nil, r.lastErr != "", r.lastState == drive.DiscOK, r.next
	r.mu.Unlock()
	switch {
	case !opened:
		return "" // it was not there at the start; the next one tries again
	case lost:
		// A drive that is set by name is only looked for at the start.
		if r.m.servedElsewhere(r) {
			return ""
		}
		return "drive not responding"
	case inside:
		// It would be taken for one that was just put in.
		return "disc in drive"
	case next != "":
		return "choice made for the next disc"
	}
	return ""
}

// TellUpdate notifies people of an update.
func (m *Manager) TellUpdate(running string, n updates.Notice) {
	ev := notify.Event{Type: "updated", Title: "Updated to " + n.Version, Summary: "Media Ripper " + n.Version + " is running."}
	if repo := m.Config().Updates.Repo; repo != "" {
		ev.URL = "https://github.com/" + repo + "/releases/tag/" + n.Version
	}
	if n.Failed {
		ev.Type, ev.Title = "update_failed", "Update to "+n.Version+" failed"
		ev.Summary = fmt.Sprintf("%s did not start. %s is running again.", n.Version, running)
	}
	m.rt.Load().notifier.Send(context.Background(), ev)
}
