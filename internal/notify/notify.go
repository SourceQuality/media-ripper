// Package notify sends short completion and failure notices.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/sourcequality/media-ripper/internal/panel"
)

// Notifier posts events to the configured endpoints. Both are optional.
type Notifier struct {
	WebhookURL string
	NtfyURL    string
	NtfyToken  string
	Discord    *Discord
	// Owner, when set, gets the technical events and failure details, and
	// Discord gets plain messages for whoever is feeding the drive.
	Owner  *Discord
	Client *http.Client
	Logger *slog.Logger
}

// Event is what gets sent.
type Event struct {
	Type  string `json:"type"` // started | label | ready | done | failed | skipped | review | part | storage | expiring | drive_lost | drive_back | makemkv_key | updated | update_failed | test
	JobID string `json:"job_id,omitempty"`
	Drive string `json:"drive"`
	// DriveName is the drive model, e.g. "HL-DT-ST BD-RE BU40N".
	DriveName string `json:"drive_name,omitempty"`
	// Match says how the disc was identified, e.g. "TheDiscDB: …".
	Match string `json:"match,omitempty"`
	// Items are the titles being ripped, e.g. "S01E08 Time Enough at Last".
	Items []string `json:"items,omitempty"`
	// Summary is the overall state for progress updates ("Ripping 3 of 8").
	Summary string `json:"summary,omitempty"`
	// Final marks the last progress update of a job: buttons go away.
	Final bool `json:"final,omitempty"`
	// NoneMissing marks a part of a film (type part) whose other discs are
	// ripped or being ripped: none is to be put in next.
	NoneMissing bool `json:"none_missing,omitempty"`
	// ImportFailed marks a finished disc with files Radarr/Sonarr did not
	// import: its message offers a retry.
	ImportFailed bool `json:"import_failed,omitempty"`
	// InLibrary says they were only not imported because the library has
	// files as good, which a retry does not change: a person has to choose.
	InLibrary bool `json:"in_library,omitempty"`
	// RetryDelivery marks a job whose rip is kept and can be delivered
	// without the disc: its message offers that.
	RetryDelivery bool `json:"retry_delivery,omitempty"`
	// TitleFixable marks a disc whose title a person can still correct:
	// its message offers "Wrong title?".
	TitleFixable bool     `json:"title_fixable,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
	Label        string   `json:"label,omitempty"`
	Title        string   `json:"title,omitempty"`
	Outputs      []string `json:"outputs,omitempty"`
	Error        string   `json:"error,omitempty"`
	Elapsed      string   `json:"elapsed,omitempty"`
	// URL is where to go about it, e.g. the forum post with the new key.
	URL string `json:"url,omitempty"`
	// Panel is the player's display at this moment, for Discord.
	Panel *panel.State `json:"-"`
	Time  time.Time    `json:"time"`
}

// Send delivers the event; failures are logged, never fatal.
func (n *Notifier) Send(ctx context.Context, ev Event) {
	_, _ = n.send(ctx, ev)
}

// Deliver is Send for an event that has to get through: it reports whether
// at least one target took it, so that the caller can try again.
func (n *Notifier) Deliver(ctx context.Context, ev Event) bool {
	taken, _ := n.send(ctx, ev)
	return taken > 0
}

// Test sends a test event and reports the first failure, for the
// settings page.
func (n *Notifier) Test(ctx context.Context) error {
	if n == nil || (n.WebhookURL == "" && n.NtfyURL == "" && !n.Discord.enabled() && !n.Owner.enabled()) {
		return errors.New("no notifications configured")
	}
	_, err := n.send(ctx, Event{Type: "test", Title: "Test"})
	return err
}

// send returns how many targets took the event, and why others did not.
func (n *Notifier) send(ctx context.Context, ev Event) (taken int, err error) {
	if n == nil || (n.WebhookURL == "" && n.NtfyURL == "" && !n.Discord.enabled() && !n.Owner.enabled()) {
		return 0, nil
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	client := n.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var errs []error
	report := func(target string, err error) {
		if err == nil {
			taken++
			return
		}
		errs = append(errs, fmt.Errorf("%s: %w", target, err))
		if n.Logger != nil {
			n.Logger.Warn("notify failed", "target", target, "err", err)
		}
	}
	if ev.Type == "progress" || ev.Type == "interrupted" {
		// Progress only updates Discord's live message in place; for the
		// webhook and ntfy it would be a flood. A restart pause is shown
		// there too, and needs no alert.
		if n.Discord.enabled() {
			report("discord", n.Discord.send(ctx, client, ev))
		}
		return taken, errors.Join(errs...)
	}
	if n.WebhookURL != "" {
		body, _ := json.Marshal(ev)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.WebhookURL, bytes.NewReader(body))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
			err = n.do(client, req)
		}
		report("webhook", err)
	}
	if n.NtfyURL != "" {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.NtfyURL, strings.NewReader(ntfyBody(ev)))
		if err == nil {
			req.Header.Set("Title", ntfyTitle(ev))
			req.Header.Set("Tags", ntfyTag(ev))
			if ev.Type == "failed" {
				req.Header.Set("Priority", "high")
			}
			if ev.URL != "" {
				req.Header.Set("Click", ev.URL)
			}
			if n.NtfyToken != "" {
				req.Header.Set("Authorization", "Bearer "+n.NtfyToken)
			}
			err = n.do(client, req)
		}
		report("ntfy", err)
	}
	forDrive, forOwner := n.route(ev)
	if forDrive != nil && n.Discord.enabled() {
		report("discord", n.Discord.send(ctx, client, *forDrive))
	}
	if forOwner != nil {
		report("discord owner", n.Owner.send(ctx, client, *forOwner))
	}
	return taken, errors.Join(errs...)
}

// route splits an event between the main Discord channel and the owner's.
// Without an owner target everything goes to the main channel.
func (n *Notifier) route(ev Event) (forDrive, forOwner *Event) {
	if !n.Owner.enabled() {
		return &ev, nil
	}
	switch ev.Type {
	case "storage", "expiring", "drive_lost", "drive_back", "makemkv_key", "updated", "update_failed":
		return nil, &ev
	case "review", "test":
		return &ev, &ev
	case "part":
		if len(ev.Warnings) == 0 {
			return &ev, nil
		}
		return &ev, &ev
	case "failed":
		plain := ev
		plain.RetryDelivery = false
		plain.Error = "Reinsert the disc to retry."
		if ev.RetryDelivery {
			plain.Error = "Copying to the library failed. Retrying automatically."
		}
		return &plain, &ev
	case "done":
		if !ev.ImportFailed && ev.Error == "" && len(ev.Warnings) == 0 {
			return &ev, nil
		}
		plain := ev
		plain.ImportFailed, plain.Error, plain.Warnings = false, "", nil
		return &plain, &ev
	}
	return &ev, nil
}

func (n *Notifier) do(client *http.Client, req *http.Request) error {
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("rejected: %s", resp.Status)
	}
	return nil
}

func ntfyTitle(ev Event) string {
	name := ev.Title
	if name == "" {
		name = ev.Label
	}
	switch ev.Type {
	case "done":
		return "Ripped: " + name
	case "failed":
		return "Failed: " + name
	case "started":
		return "Ripping: " + name
	case "skipped":
		return "Skipped: " + name
	case "ready":
		return "Insert next disc"
	case "review":
		return "Review needed: " + name
	case "part":
		if ev.NoneMissing {
			return "Disc ripped: " + name
		}
		return "Next disc needed: " + name
	case "label":
		return "Labels needed: " + name
	case "drive_lost":
		return "Drive not responding"
	case "drive_back":
		return "Drive reconnected"
	case "storage":
		if ev.Match == "recovered" {
			return "Library online"
		}
		return "Library " + ev.Match
	case "test":
		return "Media Ripper test"
	}
	return name
}

func ntfyBody(ev Event) string {
	switch ev.Type {
	case "done":
		if len(ev.Outputs) == 1 {
			return ev.Outputs[0]
		}
		return fmt.Sprintf("%d files, %s", len(ev.Outputs), ev.Elapsed)
	case "failed":
		return ev.Error
	case "part":
		return ev.Summary
	case "makemkv_key":
		return ev.Summary + "\n" + ev.URL
	case "updated", "update_failed":
		return ev.Summary
	}
	return ev.Drive
}

func ntfyTag(ev Event) string {
	switch ev.Type {
	case "done":
		return "white_check_mark"
	case "failed":
		return "x"
	case "started":
		return "cd"
	}
	return "information_source"
}
