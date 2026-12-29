package pipeline

import (
	"strings"
	"time"

	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/panel"
)

// display is what the drive's player shows for a job, the same as the web
// UI's Drives page (now.js).
func display(s Job) *panel.State {
	p := &panel.State{Title: displayTitleSnap(s), Percent: -1, Lamps: lamps(s)}
	joining := strings.Contains(s.Message, "joining")
	for _, a := range s.Activities {
		joining = joining || a.Kind == "join"
	}
	switch s.Stage {
	case StageQueued, StageScanning:
		p.Kind, p.Word = "load", "LOADING"
	case StageIdentifying, StageSelecting:
		p.Kind, p.Word = "find", "FINDING"
	case StageLabelling:
		p.Kind, p.Word, p.Tone = "label", "LABEL", "you"
	case StageRipping:
		p.Kind, p.Word, p.Percent, p.Left = "read", "READING", s.Overall, readLeft(s)
		if s.WaitingSpace {
			p.Kind, p.Word, p.Left = "queue", "QUEUED", 0
		}
	case StagePostProcess, StageDelivering, StageHandoff:
		p.Percent = 100
		switch {
		case s.Stage == StageHandoff:
			p.Kind, p.Word = "find", "IMPORTING"
		case joining:
			p.Kind, p.Word = "join", "JOINING"
		case s.WaitingSpace:
			p.Kind, p.Word = "queue", "QUEUED"
		case s.Stage == StagePostProcess:
			p.Kind, p.Word = "copy", "PROCESSING"
		case strings.Contains(s.Message, "waiting"):
			p.Kind, p.Word = "queue", "QUEUED"
		default:
			p.Kind, p.Word = "copy", "COPYING"
		}
	}
	return p
}

// readLeft is how long the disc is still needed at the current speed, 0
// when that is not known.
func readLeft(s Job) time.Duration {
	at := func(left int64, speed float64) time.Duration {
		if speed <= 0 || left <= 0 {
			return 0
		}
		return time.Duration(float64(left) / speed * float64(time.Second))
	}
	acts := map[string]Activity{}
	for _, a := range s.Activities {
		acts[a.Kind] = a
	}
	if b, ok := acts["backup"]; ok {
		return at(b.Total-b.Done, b.Speed)
	}
	rip := acts["rip"]
	if s.Selection == nil || rip.Total == 0 {
		return 0
	}
	left := rip.Total - rip.Done
	for _, p := range s.Selection.Picks[min(max(s.Current, 1), len(s.Selection.Picks)):] { // the titles after this one
		if p.Title.SizeBytes == 0 {
			return 0
		}
		left += p.Title.SizeBytes
	}
	return at(left, rip.Speed)
}

// lamps are the words lit on the display.
func lamps(s Job) []string {
	var on []string
	switch typ := strings.ToLower(s.DiscType); {
	case strings.Contains(typ, "dvd"):
		on = append(on, "DVD")
	case strings.Contains(typ, "blu"), strings.Contains(typ, "bd"):
		on = append(on, "BD")
	}
	if s.Selection != nil {
		for _, p := range s.Selection.Picks {
			if v := p.Title.Video(); v != nil && (strings.Contains(v.VideoSize, "2160") || strings.Contains(v.VideoSize, "3840")) {
				on = append(on, "4K")
				break
			}
		}
	}
	if s.Identity != nil {
		switch s.Identity.Kind {
		case metadata.KindMovie:
			on = append(on, "MOVIE")
		case metadata.KindTV:
			on = append(on, "TV")
		}
	}
	if s.HashMatched || (s.CatalogMatched > 0 && s.CatalogMatched == s.CatalogCompared) || (s.Identity != nil && s.Identity.Source == sourceManual) {
		on = append(on, "VERIFIED")
	}
	return on
}
