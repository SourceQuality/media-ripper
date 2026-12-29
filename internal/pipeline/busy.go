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
// title over, so an update waits until a restart goes unnoticed. It does not
// wait for Radarr and Sonarr: they go on importing meanwhile, and the next start
// waits for the same import.

// previewPaused is how long a preview that sends nothing still counts: it may
// be one that was paused in a forgotten tab.
var previewPaused = 10 * time.Minute

// lostFor is how long a drive that is away holds a restart back when
// something is to be done once it is there again.
var lostFor = 24 * time.Hour

// Begin marks something a person asked for as being done, until done is
// called.
func (m *Manager) Begin() (done func()) {
	m.asked.Add(1)
	m.used.Store(time.Now().UnixNano())
	return func() {
		m.used.Store(time.Now().UnixNano())
		m.asked.Add(-1)
	}
}

// Used is when a person last asked for something.
func (m *Manager) Used() time.Time { return time.Unix(0, m.used.Load()) }

// Finish waits until what a person asked for just before a restart is done.
func (m *Manager) Finish() {
	for {
		if m.asked.Load() == 0 && reviewMu.TryLock() {
			reviewMu.Unlock()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Busy says what a restart would interrupt or forget, "" for nothing.
func (m *Manager) Busy() string {
	// First: a request that ends now has left its traces for what follows.
	asked := m.asked.Load()
	m.mu.Lock()
	runners := append([]*runner(nil), m.runners...)
	copying, importing, joining := false, false, len(m.joining) > 0
	redelivering := m.redelivering.Load()
	atApp := map[string]bool{}
	for _, j := range m.finishing {
		var id string
		var stage Stage
		var waits, retried bool
		j.set(func(j *Job) { id, stage, waits, retried = j.ID, j.Stage, j.atApp, j.retried })
		switch {
		case stage != StageHandoff:
			copying = true
		case !waits:
			importing = true
		default:
			atApp[id] = true
			asked -= int32(m.answering[id])
			if retried { // the next kept rip can be copied after a restart too
				redelivering = false
			}
		}
	}
	for id := range m.claimed {
		importing = importing || !atApp[id]
	}
	reading := len(m.folderReading) > 0 ||
		len(m.fileReads)+len(m.previews) > 0 && time.Since(time.Unix(0, m.previewed.Load())) < previewPaused
	for _, r := range m.folderWanted {
		reading = reading || time.Since(r.at) <= time.Hour
	}
	m.mu.Unlock()
	for _, r := range runners {
		if why := r.doing(); why != "" {
			return why
		}
	}
	switch {
	case copying || redelivering:
		return "copying"
	case joining:
		return "joining discs"
	case importing || !reviewMu.TryLock():
		return "importing"
	}
	reviewMu.Unlock()
	switch {
	case reading:
		return "loading previews"
	case asked > 0:
		return "task running"
	}
	return ""
}

// doing is Busy for one drive.
func (r *runner) doing() string {
	if !r.idle() {
		// Its job may just have gone on without the drive (importApart).
		if job := r.current(); job != nil && job.Snapshot().Stage == StageLabelling {
			return "labels needed"
		}
		return "rip in progress"
	}
	retrying := r.m.retrying(r.key())
	r.mu.Lock()
	lost, away, inside, next := r.lastErr != "", time.Since(r.lostAt), r.lastState == drive.DiscOK, r.next
	if next != "" {
		away = min(away, time.Since(r.nextAt))
	}
	r.mu.Unlock()
	switch {
	case lost:
		// It is found again after a restart, but how often its disc has been
		// tried and what is to happen to the next one are not on disk.
		if !retrying && next == "" || away > lostFor || r.m.servedElsewhere(r) {
			return ""
		}
		return "drive not responding"
	case inside:
		// It would be taken for one that was just put in.
		return "disc in drive"
	case next != "":
		return "next disc mode set"
	case retrying:
		return "waiting for drive"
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
