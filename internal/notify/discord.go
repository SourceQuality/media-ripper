package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// discordPermissions is View Channel (1<<10) + Send Messages (1<<11) +
// Embed Links (1<<14): all the bot needs to post its embeds.
const discordPermissions = 1<<10 | 1<<11 | 1<<14

// DiscordInviteURL is the link that adds application appID to a server
// with only the permissions media-ripper uses; empty without an appID.
func DiscordInviteURL(appID string) string {
	if appID == "" {
		return ""
	}
	q := url.Values{"client_id": {appID}, "scope": {"bot"}, "permissions": {fmt.Sprint(discordPermissions)}}
	return "https://discord.com/oauth2/authorize?" + q.Encode()
}

// Discord posts events to a channel, as a bot (token + channel) or through
// a channel webhook. Either is enough; with both, the bot is used.
type Discord struct {
	BotToken   string
	ChannelID  string
	WebhookURL string
	// Buttons adds actions (approve, discard, cancel, eject) to bot
	// messages; a running discordbot.Bot handles the presses.
	Buttons bool

	// Live keeps each job's live "Ripping" message, shared across config
	// changes and, with a file, across restarts. Nil keeps it in memory.
	Live *LiveMessages
	mu   sync.Mutex

	apiBase string // overridden in tests
}

func (d *Discord) enabled() bool {
	return d != nil && ((d.BotToken != "" && d.ChannelID != "") || d.WebhookURL != "")
}

func (d *Discord) send(ctx context.Context, client *http.Client, ev Event) error {
	payload := map[string]any{"embeds": []any{discordEmbed(ev)}, "allowed_mentions": map[string]any{"parse": []string{}}}
	bot := d.BotToken != "" && d.ChannelID != ""
	if bot && d.Buttons && !ev.Final {
		if c := components(ev); c != nil {
			payload["components"] = c
		}
	}
	// A disc's "Ripping" message is kept up to date in place.
	if ev.Type == "progress" {
		id := d.live(ev.JobID, "", ev.Final)
		if id == "" {
			return nil
		}
		if ev.Final {
			payload["components"] = []any{}
		}
		_, err := d.request(ctx, client, http.MethodPatch, id, payload)
		return err
	}
	// One message per disc: what happens to a disc after it started is
	// shown by editing its message, not by posting another.
	switch ev.Type {
	case "interrupted", "review", "part", "done", "failed":
		if id := d.live(ev.JobID, "", ev.Type == "done" || ev.Type == "part" || ev.Type == "failed"); id != "" && ev.JobID != "" {
			if _, ok := payload["components"]; !ok {
				payload["components"] = []any{} // the Cancel button goes
			}
			if _, err := d.request(ctx, client, http.MethodPatch, id, payload); err == nil {
				return nil
			}
		}
		if ev.Type == "interrupted" {
			return nil
		}
	}
	// A rip resumed after a restart keeps its message.
	if ev.Type == "started" && ev.JobID != "" {
		if id := d.live(ev.JobID, "", false); id != "" {
			if _, err := d.request(ctx, client, http.MethodPatch, id, payload); err == nil {
				return nil
			}
		}
	}
	id, err := d.request(ctx, client, http.MethodPost, "", payload)
	// A disc's first message is kept up to date from then on: "started",
	// or "label" when it waits to be labelled first.
	if err == nil && (ev.Type == "started" || ev.Type == "label") && ev.JobID != "" && id != "" {
		d.live(ev.JobID, id, false)
	}
	return err
}

// live remembers (id set) or looks up a job's live message; final forgets
// it after this last edit.
func (d *Discord) live(jobID, id string, final bool) string {
	d.mu.Lock()
	if d.Live == nil {
		d.Live = &LiveMessages{}
	}
	l := d.Live
	d.mu.Unlock()
	return l.use(jobID, id, final)
}

// LiveMessages maps job ids to their live Discord message, saved to File
// (when set) so a rip resumed after a restart edits the same message.
type LiveMessages struct {
	File string
	mu   sync.Mutex
	ids  map[string]string
}

func (l *LiveMessages) use(jobID, id string, final bool) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ids == nil {
		l.ids = map[string]string{}
		if l.File != "" {
			if data, err := os.ReadFile(l.File); err == nil {
				_ = json.Unmarshal(data, &l.ids)
			}
		}
	}
	got, changed := l.ids[jobID], false
	switch {
	case id != "":
		got, changed = id, l.ids[jobID] != id
		l.ids[jobID] = id
	case final && got != "":
		delete(l.ids, jobID)
		changed = true
	}
	if changed && l.File != "" {
		if data, err := json.Marshal(l.ids); err == nil {
			tmp := l.File + ".tmp"
			if os.WriteFile(tmp, data, 0o600) == nil {
				_ = os.Rename(tmp, l.File)
			}
		}
	}
	return got
}

// request posts a new message (messageID empty) or edits one, as the bot
// or through the webhook, and returns the message id.
func (d *Discord) request(ctx context.Context, client *http.Client, method, messageID string, payload map[string]any) (string, error) {
	var target string
	bot := d.BotToken != "" && d.ChannelID != ""
	if bot {
		base := d.apiBase
		if base == "" {
			base = "https://discord.com/api/v10"
		}
		target = base + "/channels/" + url.PathEscape(d.ChannelID) + "/messages"
		if messageID != "" {
			target += "/" + url.PathEscape(messageID)
		}
	} else {
		u, err := url.Parse(d.WebhookURL)
		if err != nil {
			return "", err
		}
		if messageID != "" {
			u.Path = strings.TrimSuffix(u.Path, "/") + "/messages/" + url.PathEscape(messageID)
		} else {
			payload["username"] = "media-ripper"
			q := u.Query()
			q.Set("wait", "true") // so Discord returns the message and its id
			u.RawQuery = q.Encode()
		}
		target = u.String()
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	if bot {
		req.Header.Set("Authorization", "Bot "+d.BotToken)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "media-ripper (https://github.com/sourcequality/media-ripper)")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("discord: %s: %s", resp.Status, strings.TrimSpace(string(data)))
	}
	var msg struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(data, &msg)
	return msg.ID, nil
}

// Embed colours.
const (
	colorBlue   = 0x4f63ff
	colorGreen  = 0x15803d
	colorAmber  = 0xb45309
	colorRed    = 0xb91c1c
	colorGrey   = 0x6b7280
	maxEmbedTxt = 1000 // Discord caps a field value at 1024 characters
)

func discordEmbed(ev Event) map[string]any {
	name := ev.Title
	if name == "" {
		name = ev.Label
	}
	if name == "" {
		name = "Disc"
	}
	e := map[string]any{}
	var fields []map[string]any
	field := func(n, v string, inline bool) {
		if v != "" {
			fields = append(fields, map[string]any{"name": n, "value": clip(v), "inline": inline})
		}
	}
	switch ev.Type {
	case "started":
		e["title"], e["color"] = "Ripping: "+name, colorBlue
		e["description"] = ev.Match
		field(itemsHeading(ev.Items), strings.Join(ev.Items, "\n"), false)
	case "progress":
		e["title"], e["color"] = "Ripping: "+name, colorBlue
		if ev.Final {
			e["title"], e["color"] = name, colorGrey
		}
		desc := ev.Match
		if ev.Summary != "" {
			desc = strings.TrimSpace(desc + "\n**" + ev.Summary + "**")
		}
		e["description"] = desc
		field(itemsHeading(ev.Items), strings.Join(ev.Items, "\n"), false)
	case "ready":
		e["title"], e["color"] = "Ready for the next disc", colorGreen
		e["description"] = fmt.Sprintf("**%s** is ripped and the tray is open. Copying and import carry on in the background.", name)
		if ev.Summary != "" {
			e["description"] = ev.Summary
		}
	case "label":
		e["title"], e["color"] = "✋ Label the titles: "+name, colorAmber
		e["description"] = strings.TrimSpace(ev.Match + "\nThe disc waits in the drive: open media-ripper to label its titles (with previews), then rip it, keep it for TheDiscDB, or eject it.")
		field(itemsHeading(ev.Items), strings.Join(ev.Items, "\n"), false)
	case "interrupted":
		e["title"], e["color"] = "Paused: "+name, colorGrey
		e["description"] = strings.TrimSpace(ev.Match + "\n**" + ev.Summary + "**")
		field(itemsHeading(ev.Items), strings.Join(ev.Items, "\n"), false)
	case "done":
		e["title"] = "✅ Done: " + name
		e["color"] = colorGreen
		if len(ev.Warnings) > 0 {
			e["title"], e["color"] = "⚠️ Done with warnings: "+name, colorAmber
		}
		e["description"] = strings.TrimSpace(ev.Match + fmt.Sprintf("\n**%d file(s) delivered in %s.**", len(ev.Outputs), ev.Elapsed))
		if len(ev.Outputs) == 0 && ev.Summary != "" { // kept for TheDiscDB only
			e["description"] = strings.TrimSpace(ev.Match + "\n**" + ev.Summary + "**")
		}
		field(itemsHeading(ev.Items), strings.Join(ev.Items, "\n"), false)
		field("Warnings", strings.Join(ev.Warnings, "\n"), false)
	case "review":
		e["title"], e["color"] = "Waiting for review: "+name, colorAmber
		e["description"] = ev.Match + "\nThe files are in staging. Approve or correct the titles in the web UI's Review section; nothing is imported until then."
		field(itemsHeading(ev.Items), strings.Join(ev.Items, "\n"), false)
	case "part":
		e["title"], e["color"] = "💿 Waiting for the next disc: "+name, colorBlue
		e["description"] = strings.TrimSpace(ev.Match + "\n**" + ev.Summary + "**")
		field(itemsHeading(ev.Items), strings.Join(ev.Items, "\n"), false)
		field("Warnings", strings.Join(ev.Warnings, "\n"), false)
	case "failed":
		e["title"], e["color"] = "❌ Failed: "+name, colorRed
		e["description"] = ev.Error
		field(itemsHeading(ev.Items), strings.Join(ev.Items, "\n"), false)
	case "skipped":
		e["title"], e["color"] = "Skipped: "+name, colorGrey
		e["description"] = ev.Error
	case "drive_lost":
		e["title"], e["color"] = "Drive not responding", colorRed
		e["description"] = strings.TrimSpace(ev.DriveName + "\n" + ev.Summary)
	case "drive_back":
		e["title"], e["color"] = "Drive is back", colorGreen
		e["description"] = strings.TrimSpace(ev.DriveName + "\n" + ev.Summary)
	case "expiring":
		e["title"], e["color"] = "⚠️ Kept rip expiring: "+name, colorAmber
		e["description"] = ev.Summary
	case "storage":
		if ev.Match == "recovered" {
			e["title"], e["color"] = "Library storage is back", colorGreen
			e["description"] = fmt.Sprintf("`%s` answers again; delivery carries on.", ev.Title)
		} else {
			e["title"], e["color"] = "Library storage is "+ev.Match, colorRed
			e["description"] = fmt.Sprintf("`%s`: %s. Ripping continues; delivery waits for the share.", ev.Title, ev.Error)
		}
	case "makemkv_key":
		e["title"], e["color"] = "🔑 "+name, colorAmber
		e["description"] = ev.Summary + "\n[Open the MakeMKV forum post](" + ev.URL + ")"
	case "updated", "update_failed":
		e["title"], e["color"] = ev.Title, colorGreen
		if ev.Type == "update_failed" {
			e["color"] = colorRed
		}
		e["description"] = ev.Summary
		if ev.URL != "" {
			e["description"] = strings.TrimSpace(ev.Summary + "\n[Release notes](" + ev.URL + ")")
		}
	case "test":
		e["title"], e["color"] = "media-ripper is connected", colorBlue
		e["description"] = "Notifications for this ripper will be posted here."
	default:
		e["title"], e["color"] = name, colorGrey
	}
	field("Drive", ev.DriveName, true)
	if ev.Label != "" && ev.Label != name {
		field("Disc label", "`"+ev.Label+"`", true)
	}
	if len(fields) > 0 {
		e["fields"] = fields
	}
	if !ev.Time.IsZero() {
		e["timestamp"] = ev.Time.UTC().Format(time.RFC3339)
	}
	return e
}

func itemsHeading(items []string) string {
	if len(items) == 1 {
		return "Title"
	}
	return fmt.Sprintf("Titles (%d)", len(items))
}

func clip(s string) string {
	if len(s) <= maxEmbedTxt {
		return s
	}
	cut := strings.LastIndex(s[:maxEmbedTxt], "\n")
	if cut < 0 {
		cut = maxEmbedTxt
	}
	return s[:cut] + "\n…"
}

// components are the buttons for an event. Their custom ids are read by
// the bot: "mr:<action>:<job id or drive>".
func components(ev Event) []any {
	button := func(style int, label, id string) map[string]any {
		return map[string]any{"type": 2, "style": style, "label": label, "custom_id": id}
	}
	var row []any
	// A wrong title is fixed by saying which kind it is, then picking it
	// from that app's search.
	title := func() {
		if ev.TitleFixable && ev.JobID != "" {
			row = append(row, button(2, "It's a movie", "mr:title:movie:"+ev.JobID), button(2, "It's a TV show", "mr:title:tv:"+ev.JobID))
		}
	}
	switch {
	case ev.Type == "review" && ev.JobID != "":
		row = []any{button(3, "Approve & import", "mr:approve:"+ev.JobID), button(4, "Discard", "mr:discard:"+ev.JobID)}
		title()
	case ev.Type == "done" && ev.JobID != "":
		if ev.ImportFailed {
			row = []any{button(1, "Retry import", "mr:retry:"+ev.JobID)}
		}
		title()
	case ev.Type == "part" && ev.JobID != "":
		title()
	case ev.Type == "started" && ev.JobID != "":
		row = []any{button(2, "Cancel", "mr:cancel:"+ev.JobID)}
		title()
	case ev.Type == "failed" && ev.Drive != "":
		if ev.RetryDelivery && ev.JobID != "" {
			row = append(row, button(1, "Retry delivery", "mr:redeliver:"+ev.JobID))
		}
		row = append(row, button(2, "Eject", "mr:eject:"+strings.TrimPrefix(ev.Drive, "/dev/")))
	case ev.Type == "expiring" && ev.RetryDelivery && ev.JobID != "":
		row = []any{button(1, "Retry delivery", "mr:redeliver:"+ev.JobID)}
	}
	if row == nil {
		return nil
	}
	return []any{map[string]any{"type": 1, "components": row}}
}
