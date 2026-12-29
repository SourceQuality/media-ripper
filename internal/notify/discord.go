package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/sourcequality/media-ripper/internal/panel"
)

// discordPermissions is View Channel (1<<10) + Send Messages (1<<11) +
// Embed Links (1<<14) + Attach Files (1<<15): all the bot needs to post its
// embeds and the display in them.
const discordPermissions = 1<<10 | 1<<11 | 1<<14 | 1<<15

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
	// Panel shows the player's display in the message, as a picture.
	Panel  bool
	Logger *slog.Logger
	// noPanel: Discord refused the picture (the bot may not attach files);
	// messages go without it until then.
	noPanel time.Time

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
	attachPanel := d.panel(ev)
	bot := d.BotToken != "" && d.ChannelID != ""
	if bot && d.Buttons && !ev.Final {
		if c := components(ev); c != nil {
			payload["components"] = c
		}
	}
	// asked is the message that says that a disc needs labels, until it has
	// them.
	asked := "label:" + ev.JobID
	switch ev.Type {
	case "started", "done", "part", "failed", "skipped":
		d.live(asked, "", true)
	case "progress":
		if ev.Final {
			d.live(asked, "", true)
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
		_, err := d.post(ctx, client, http.MethodPatch, id, payload, attachPanel)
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
			if _, err := d.post(ctx, client, http.MethodPatch, id, payload, attachPanel); err == nil {
				return nil
			}
		}
		if ev.Type == "interrupted" {
			return nil
		}
	}
	// A disc carried on after a restart keeps its message. That it needs
	// labels is posted all the same, once: an edit alerts nobody.
	if (ev.Type == "started" || ev.Type == "label") && ev.JobID != "" {
		if id := d.live(ev.JobID, "", false); id != "" && (ev.Type == "started" || d.live(asked, "", false) == id) {
			if _, err := d.post(ctx, client, http.MethodPatch, id, payload, attachPanel); err == nil {
				return nil
			}
		}
	}
	id, err := d.post(ctx, client, http.MethodPost, "", payload, attachPanel)
	// A disc's first message is kept up to date from then on: "started",
	// or "label" when it waits to be labelled first.
	if err == nil && (ev.Type == "started" || ev.Type == "label") && ev.JobID != "" && id != "" {
		d.live(ev.JobID, id, false)
		if ev.Type == "label" {
			d.live(asked, id, false)
		}
	}
	return err
}

// panel is the display to show for an event, nil for none.
func (d *Discord) panel(ev Event) *panel.State {
	d.mu.Lock()
	off := !d.Panel || (time.Now().Before(d.noPanel) && ev.Type != "test")
	d.mu.Unlock()
	if off {
		return nil
	}
	if ev.Type == "test" { // so the test also says whether pictures get through
		return &panel.State{Kind: "done", Word: "READY", Title: "Media Ripper", Percent: -1}
	}
	if ev.Panel == nil {
		return nil
	}
	p := *ev.Panel
	still := func(kind, word, tone string) { p.Kind, p.Word, p.Tone, p.Left = kind, word, tone, 0 }
	switch ev.Type {
	case "started":
	case "progress":
		if ev.Final {
			still("", "STOPPED", "")
		}
	case "label":
		still("label", "LABEL", "you")
		p.Percent = -1
	case "interrupted":
		still("", "PAUSED", "")
	case "review":
		still("label", "REVIEW", "you")
		p.Percent = -1
	case "part":
		still("label", "NEXT DISC", "you")
		p.Percent = -1
		if ev.NoneMissing {
			still("done", "DONE", "")
			p.Percent = 100
		}
	case "done":
		still("done", "DONE", "")
		p.Percent = 100
	case "failed":
		still("bad", "ERROR", "bad")
	default:
		return nil
	}
	return &p
}

// post is request with the display in the embed. A message matters more
// than its picture: when Discord refuses the picture, it goes without.
func (d *Discord) post(ctx context.Context, client *http.Client, method, messageID string, payload map[string]any, p *panel.State) (string, error) {
	if method == http.MethodPatch {
		payload["attachments"] = []any{} // the previous picture goes
	}
	if p == nil {
		return d.request(ctx, client, method, messageID, payload, nil)
	}
	pic, err := p.GIF()
	if err != nil {
		return d.request(ctx, client, method, messageID, payload, nil)
	}
	embed := payload["embeds"].([]any)[0].(map[string]any)
	embed["image"] = map[string]any{"url": "attachment://" + panelFile}
	payload["attachments"] = []any{map[string]any{"id": 0, "filename": panelFile, "description": p.Text()}}
	id, err := d.request(ctx, client, method, messageID, payload, pic)
	var refused discordError
	if !errors.As(err, &refused) || (refused.code != http.StatusForbidden && refused.code != http.StatusBadRequest && refused.code != http.StatusRequestEntityTooLarge) {
		return id, err
	}
	delete(embed, "image")
	delete(payload, "attachments")
	if method == http.MethodPatch {
		payload["attachments"] = []any{}
	}
	id, plainErr := d.request(ctx, client, method, messageID, payload, nil)
	if plainErr != nil {
		return id, plainErr
	}
	d.mu.Lock()
	d.noPanel = time.Now().Add(time.Hour)
	d.mu.Unlock()
	if d.Logger != nil {
		d.Logger.Warn("Discord refused the LCD panel image; the bot needs the Attach Files permission", "err", err)
	}
	if isTest, _ := embed["description"].(string); isTest == testText {
		return id, fmt.Errorf("sent without the LCD panel, the bot needs the Attach Files permission: %w", err)
	}
	return id, nil
}

const (
	panelFile = "panel.gif"
	testText  = "Test notification"
)

// discordError is an answer other than success.
type discordError struct {
	code int
	text string
}

func (e discordError) Error() string { return e.text }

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
// or through the webhook, with a picture if there is one, and returns the
// message id.
func (d *Discord) request(ctx context.Context, client *http.Client, method, messageID string, payload map[string]any, pic []byte) (string, error) {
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
	contentType := "application/json"
	if pic != nil {
		var b bytes.Buffer
		w := multipart.NewWriter(&b)
		part := func(name, typ string, data []byte) { // writing to memory does not fail
			f, _ := w.CreatePart(textproto.MIMEHeader{"Content-Disposition": {"form-data; " + name}, "Content-Type": {typ}})
			_, _ = f.Write(data)
		}
		part(`name="payload_json"`, contentType, body)
		part(`name="files[0]"; filename="`+panelFile+`"`, "image/gif", pic)
		_ = w.Close()
		body, contentType = b.Bytes(), w.FormDataContentType()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	if bot {
		req.Header.Set("Authorization", "Bot "+d.BotToken)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("User-Agent", "media-ripper (https://github.com/sourcequality/media-ripper)")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 300 {
		return "", discordError{resp.StatusCode, fmt.Sprintf("discord: %s: %s", resp.Status, strings.TrimSpace(string(data)))}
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
		e["title"], e["color"] = "Insert next disc", colorGreen
		e["description"] = fmt.Sprintf("**%s** ripped.", name)
		if ev.Summary != "" {
			e["description"] = ev.Summary
		}
	case "label":
		e["title"], e["color"] = "🏷️ Labels needed: "+name, colorAmber
		e["description"] = strings.TrimSpace(ev.Match + "\nLabel the titles in Media Ripper to start ripping.")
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
		e["description"] = strings.TrimSpace(ev.Match + fmt.Sprintf("\n**%d file(s) copied in %s**", len(ev.Outputs), ev.Elapsed))
		if len(ev.Outputs) == 0 && ev.Summary != "" { // kept for TheDiscDB only
			e["description"] = strings.TrimSpace(ev.Match + "\n**" + ev.Summary + "**")
		}
		field(itemsHeading(ev.Items), strings.Join(ev.Items, "\n"), false)
		field("Warnings", strings.Join(ev.Warnings, "\n"), false)
	case "review":
		e["title"], e["color"] = "Review needed: "+name, colorAmber
		e["description"] = ev.Match + "\nNot imported yet. Review in Media Ripper."
		field(itemsHeading(ev.Items), strings.Join(ev.Items, "\n"), false)
	case "part":
		e["title"], e["color"] = "💿 Next disc needed: "+name, colorBlue
		if ev.NoneMissing {
			e["title"] = "💿 Disc ripped: " + name
		}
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
		e["title"], e["color"] = "Drive reconnected", colorGreen
		e["description"] = strings.TrimSpace(ev.DriveName + "\n" + ev.Summary)
	case "expiring":
		e["title"], e["color"] = "⚠️ Unfinished rip expiring: "+name, colorAmber
		e["description"] = ev.Summary
	case "storage":
		if ev.Match == "recovered" {
			e["title"], e["color"] = "Library online", colorGreen
			e["description"] = fmt.Sprintf("`%s` is available again. Copying resumed.", ev.Title)
		} else {
			e["title"], e["color"] = "Library "+ev.Match, colorRed
			e["description"] = fmt.Sprintf("`%s`: %s. Copying paused.", ev.Title, ev.Error)
		}
	case "makemkv_key":
		e["title"], e["color"] = "🔑 "+name, colorAmber
		e["description"] = ev.Summary + "\n[MakeMKV forum](" + ev.URL + ")"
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
		e["title"], e["color"] = "Media Ripper connected", colorBlue
		e["description"] = testText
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
			row = append(row, button(2, "Set as movie", "mr:title:movie:"+ev.JobID), button(2, "Set as TV show", "mr:title:tv:"+ev.JobID))
		}
	}
	switch {
	case ev.Type == "review" && ev.JobID != "":
		row = []any{button(3, "Import", "mr:approve:"+ev.JobID), button(4, "Discard", "mr:discard:"+ev.JobID)}
		title()
	case ev.Type == "done" && ev.JobID != "":
		if ev.ImportFailed && !ev.InLibrary {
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
			row = append(row, button(1, "Retry copy", "mr:redeliver:"+ev.JobID))
		}
		row = append(row, button(2, "Eject", "mr:eject:"+strings.TrimPrefix(ev.Drive, "/dev/")))
	case ev.Type == "expiring" && ev.RetryDelivery && ev.JobID != "":
		row = []any{button(1, "Retry copy", "mr:redeliver:"+ev.JobID)}
	}
	if row == nil {
		return nil
	}
	return []any{map[string]any{"type": 1, "components": row}}
}
