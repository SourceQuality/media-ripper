package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"image/gif"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sourcequality/media-ripper/internal/panel"
)

type sent struct {
	method string
	pic    bool
	alt    string
	body   map[string]any
}

// panelServer is a Discord that takes pictures, or refuses them.
func panelServer(t *testing.T, refuse bool) (*Discord, *[]sent) {
	var got []sent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := sent{method: r.Method}
		if typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); typ == "multipart/form-data" {
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Error(err)
			}
			_ = json.Unmarshal([]byte(r.FormValue("payload_json")), &s.body)
			f, h, err := r.FormFile("files[0]")
			if err != nil || h.Filename != "panel.gif" {
				t.Errorf("file = %v, %v", h, err)
				return
			}
			data, _ := io.ReadAll(f)
			_, err = gif.DecodeAll(bytes.NewReader(data))
			s.pic = err == nil
			a := s.body["attachments"].([]any)[0].(map[string]any)
			s.alt, _ = a["description"].(string)
			if a["id"] != 0.0 || a["filename"] != "panel.gif" {
				t.Errorf("attachment = %v", a)
			}
			if url := embedOf(s)["image"].(map[string]any)["url"]; url != "attachment://panel.gif" {
				t.Errorf("image = %v", url)
			}
		} else {
			_ = json.NewDecoder(r.Body).Decode(&s.body)
		}
		got = append(got, s)
		if refuse && s.pic {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message": "Missing Permissions", "code": 50013}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"m1"}`))
	}))
	t.Cleanup(srv.Close)
	return &Discord{BotToken: "tok", ChannelID: "c", Panel: true, apiBase: srv.URL}, &got
}

func embedOf(s sent) map[string]any { return s.body["embeds"].([]any)[0].(map[string]any) }

func TestPanelInMessages(t *testing.T) {
	d, got := panelServer(t, false)
	n, ctx := &Notifier{Discord: d}, context.Background()
	show := &panel.State{Kind: "read", Word: "READING", Title: "Heat (1995)", Percent: 43}
	for _, typ := range []string{"started", "progress", "done", "skipped"} {
		n.Send(ctx, Event{Type: typ, JobID: "j", Title: "Heat (1995)", Panel: show})
	}
	var log []string
	for _, s := range *got {
		log = append(log, s.method+" "+s.alt)
	}
	if want := "POST Reading 43%, Heat (1995)|PATCH Reading 43%, Heat (1995)|PATCH Done 100%, Heat (1995)|POST "; strings.Join(log, "|") != want {
		t.Fatalf("sent %q", log)
	}
	if show.Word != "READING" {
		t.Fatal("the event's display was changed")
	}
	// Turned off while a disc runs: the next edit takes the picture away.
	d.live("k", "m2", false)
	d.Panel = false
	n.Send(ctx, Event{Type: "progress", JobID: "k", Title: "x", Panel: show})
	if last := (*got)[4]; last.pic || len(last.body["attachments"].([]any)) != 0 || embedOf(last)["image"] != nil {
		t.Fatalf("edit without a display = %v", last.body)
	}
}

// Without the permission to attach files, messages still arrive.
func TestPanelRefused(t *testing.T) {
	d, got := panelServer(t, true)
	n, ctx := &Notifier{Discord: d}, context.Background()
	show := &panel.State{Kind: "read", Word: "READING", Percent: 1}
	if !n.Deliver(ctx, Event{Type: "started", JobID: "j", Title: "x", Panel: show}) {
		t.Fatal("message lost")
	}
	n.Send(ctx, Event{Type: "progress", JobID: "j", Title: "x", Panel: show})
	if len(*got) != 3 || !(*got)[0].pic || (*got)[1].pic || (*got)[2].pic || embedOf((*got)[1])["image"] != nil {
		t.Fatalf("sent %v", *got)
	}
	// The test button tries the picture again and says what is missing.
	if err := n.Test(ctx); err == nil || !strings.Contains(err.Error(), "Attach Files") {
		t.Fatalf("test = %v", err)
	}
	if last := (*got)[len(*got)-1]; last.pic || embedOf(last)["title"] != "Media Ripper connected" {
		t.Fatalf("test message = %v", last.body)
	}
}
