package web

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/pipeline"
	"github.com/sourcequality/media-ripper/internal/store"
)

func TestHandlers(t *testing.T) {
	cfg := config.Default()
	cfg.Output.Path = t.TempDir()
	cfg.Auth.Enabled = false // sign-in has its own tests
	cfg.Metadata.TMDBAPIKey = "sk-hidden-123"
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := pipeline.New(pipeline.Deps{Config: &cfg, Store: st})
	srv := httptest.NewServer((&Server{Manager: m, Store: st, Version: "test"}).Handler())
	defer srv.Close()

	get := func(path string) (int, string) {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		buf := make([]byte, 1<<16)
		n, _ := resp.Body.Read(buf)
		return resp.StatusCode, string(buf[:n])
	}
	if code, body := get("/"); code != 200 || !strings.Contains(body, "<title>Media Ripper</title>") {
		t.Fatalf("index: %d %s", code, body)
	}
	if code, body := get("/api/status"); code != 200 || !strings.Contains(body, `"version": "test"`) {
		t.Fatalf("status: %d %s", code, body)
	}
	if code, body := get("/api/config"); code != 200 || strings.Contains(body, "sk-hidden-123") || !strings.Contains(body, `"metadata.tmdb_api_key": true`) {
		t.Fatalf("config must be redacted: %d %s", code, body)
	}
	if code, body := get("/api/history"); code != 200 || strings.TrimSpace(body) != "[]" {
		t.Fatalf("history: %d %q", code, body)
	}
	if code, _ := get("/api/jobs/nope"); code != 404 {
		t.Fatalf("job 404: %d", code)
	}
	resp, _ := http.Post(srv.URL+"/api/drives/sr9/eject", "application/json", nil)
	if resp.StatusCode != 400 {
		t.Fatalf("eject unknown drive: %d", resp.StatusCode)
	}
	if code, _ := get("/healthz"); code != 200 {
		t.Fatalf("healthz: %d", code)
	}
}

func TestPutConfig(t *testing.T) {
	cfg := config.Default()
	cfg.Output.Path = t.TempDir()
	cfg.Auth.Enabled = false // sign-in has its own tests
	cfg.Path = filepath.Join(t.TempDir(), "config.yaml")
	cfg.MakeMKV.Key = "KEEP-ME"
	st, _ := store.Open(t.TempDir())
	m := pipeline.New(pipeline.Deps{Config: &cfg, Store: st})
	srv := httptest.NewServer((&Server{Manager: m, Store: st, Version: "test"}).Handler())
	defer srv.Close()

	put := func(body string) (int, string) {
		req, _ := http.NewRequest(http.MethodPut, srv.URL+"/api/config", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	// Fetch, edit, send back.
	resp, _ := http.Get(srv.URL + "/api/config")
	var view struct {
		Config json.RawMessage `json:"config"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&view)
	resp.Body.Close()
	var edited map[string]any
	_ = json.Unmarshal(view.Config, &edited)
	edited["poll_interval"] = "7s"
	edited["drives"] = []string{"/dev/sr1"}
	edited["selection"].(map[string]any)["languages"] = []string{"eng"}
	edited["metadata"].(map[string]any)["tmdb_api_key"] = "NEW-TMDB"
	body, _ := json.Marshal(map[string]any{"config": edited, "clear_secrets": []string{"notify.ntfy_token"}})
	code, out := put(string(body))
	if code != 200 || !strings.Contains(out, `"drives"`) {
		t.Fatalf("put: %d %s", code, out)
	}
	got := m.Config()
	if got.PollInterval.D() != 7*time.Second || got.MakeMKV.Key != "KEEP-ME" || got.Metadata.TMDBAPIKey != "NEW-TMDB" || got.Selection.Languages[0] != "eng" {
		t.Fatalf("applied config: %+v", got)
	}
	if !strings.Contains(out, `"restart_required": [
  "drives"
 ]`) {
		t.Fatalf("restart list: %s", out)
	}
	raw, err := os.ReadFile(cfg.Path)
	if err != nil || !strings.Contains(string(raw), "poll_interval: 7s") || !strings.Contains(string(raw), "key: KEEP-ME") {
		t.Fatalf("saved file: %v\n%s", err, raw)
	}
	// Invalid input is rejected and nothing changes.
	edited["postprocess"].(map[string]any)["mode"] = "bogus"
	body, _ = json.Marshal(map[string]any{"config": edited})
	if code, out := put(string(body)); code != 400 || !strings.Contains(out, "postprocess.mode") {
		t.Fatalf("invalid: %d %s", code, out)
	}
	if m.Config().PostProcess.Mode != "remux" {
		t.Fatal("invalid config was applied")
	}
	// Unknown keys are rejected too.
	if code, _ := put(`{"config":{"output":{"path":"/x"},"nope":1}}`); code != 400 {
		t.Fatalf("unknown key accepted: %d", code)
	}
}

// The Discord token and webhook URL are secrets; the test button reports
// what Discord said.
func TestDiscordSettingsAndTest(t *testing.T) {
	var posts int
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts++
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message": "Unknown Webhook", "code": 10015}`))
	}))
	defer discord.Close()
	cfg := config.Default()
	cfg.Output.Path = t.TempDir()
	cfg.Auth.Enabled = false // sign-in has its own tests
	cfg.Notify.Discord.BotToken = "bot-token-secret"
	cfg.Notify.Discord.WebhookURL = discord.URL + "/api/webhooks/1/hook-secret"
	st, _ := store.Open(t.TempDir())
	m := pipeline.New(pipeline.Deps{Config: &cfg, Store: st})
	srv := httptest.NewServer((&Server{Manager: m, Store: st, Version: "test"}).Handler())
	defer srv.Close()

	resp, _ := http.Get(srv.URL + "/api/config")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	for _, leak := range []string{"bot-token-secret", "hook-secret"} {
		if strings.Contains(string(body), leak) {
			t.Fatalf("config leaks %q", leak)
		}
	}
	if !strings.Contains(string(body), `"notify.discord.bot_token": true`) || !strings.Contains(string(body), `"application_id": ""`) {
		t.Fatalf("config view: %s", body)
	}

	// No channel id, so the webhook is used; Discord refuses it.
	resp, _ = http.Post(srv.URL+"/api/notify/test", "application/json", nil)
	out, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(out), "Unknown Webhook") || posts != 1 {
		t.Fatalf("test: %d %s (posts %d)", resp.StatusCode, out, posts)
	}
}

// After a restart a job is only in the saved history; its detail still
// loads from there.
func TestJobFromHistoryAfterRestart(t *testing.T) {
	cfg := config.Default()
	cfg.Output.Path = t.TempDir()
	cfg.Auth.Enabled = false // sign-in has its own tests
	st, _ := store.Open(t.TempDir())
	if err := st.AppendHistory(map[string]any{"id": "20261003-203139-343", "label": "TWILIGHT_ZONE_SEASON1_DISC1", "stage": "done"}); err != nil {
		t.Fatal(err)
	}
	m := pipeline.New(pipeline.Deps{Config: &cfg, Store: st})
	srv := httptest.NewServer((&Server{Manager: m, Store: st, Version: "test"}).Handler())
	defer srv.Close()
	resp, _ := http.Get(srv.URL + "/api/jobs/20261003-203139-343")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "TWILIGHT_ZONE_SEASON1_DISC1") {
		t.Fatalf("history job: %d %s", resp.StatusCode, body)
	}
	resp, _ = http.Get(srv.URL + "/api/jobs/nope")
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("unknown job: %d", resp.StatusCode)
	}
}

func TestReviewEndpoints(t *testing.T) {
	cfg := config.Default()
	cfg.Output.Path = t.TempDir()
	cfg.Auth.Enabled = false // sign-in has its own tests
	st, _ := store.Open(t.TempDir())
	_ = st.SaveReview("20261003-230000-001", map[string]any{"id": "20261003-230000-001", "label": "TWILIGHT_ZONE_SEASON1_DISC3", "stage": "review"})
	m := pipeline.New(pipeline.Deps{Config: &cfg, Store: st})
	srv := httptest.NewServer((&Server{Manager: m, Store: st, Version: "test"}).Handler())
	defer srv.Close()

	resp, _ := http.Get(srv.URL + "/api/reviews")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "TWILIGHT_ZONE_SEASON1_DISC3") {
		t.Fatalf("reviews: %d %s", resp.StatusCode, body)
	}
	resp, _ = http.Post(srv.URL+"/api/reviews/nope/approve", "application/json", nil)
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("approve unknown: %d", resp.StatusCode)
	}
	resp, _ = http.Get(srv.URL + "/api/lookup?kind=tv&q=Friends")
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(body), "Sonarr is not configured") {
		t.Fatalf("lookup without sonarr: %d %s", resp.StatusCode, body)
	}
	resp, _ = http.Post(srv.URL+"/api/reviews/20261003-230000-001/discard", "application/json", nil)
	resp.Body.Close()
	if resp.StatusCode != 200 || len(st.Reviews()) != 0 {
		t.Fatalf("discard: %d, %d left", resp.StatusCode, len(st.Reviews()))
	}
}

func TestMetricsAndStats(t *testing.T) {
	cfg := config.Default()
	cfg.Output.Path = t.TempDir()
	cfg.Auth.Enabled = false // sign-in has its own tests
	st, _ := store.Open(t.TempDir())
	_ = st.AppendHistory(map[string]any{"id": "a", "stage": "done", "elapsed": "1h0m0s", "catalog_matched": 8, "catalog_compared": 8,
		"outputs": []any{map[string]any{"path": "x", "size": 4_000_000_000, "duration": int64(1500e9), "import": "imported"}, map[string]any{"path": "y", "size": 1_000_000_000, "duration": int64(1500e9)}}})
	_ = st.AppendHistory(map[string]any{"id": "b", "stage": "cancelled"})
	_ = st.SaveReview("c", map[string]any{"id": "c", "stage": "review"})
	m := pipeline.New(pipeline.Deps{Config: &cfg, Store: st})
	srv := httptest.NewServer((&Server{Manager: m, Store: st, Version: "v0.6.0"}).Handler())
	defer srv.Close()

	resp, _ := http.Get(srv.URL + "/metrics")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	out := string(body)
	for _, want := range []string{
		`media_ripper_build_info{version="v0.6.0"} 1`,
		`media_ripper_discs_total{stage="done"} 1`,
		`media_ripper_discs_total{stage="cancelled"} 1`,
		`media_ripper_titles_delivered_total 2`,
		`media_ripper_titles_imported_total 1`,
		`media_ripper_delivered_bytes_total 5000000000`,
		`media_ripper_delivered_video_seconds_total 3000`,
		`media_ripper_discs_verified_total 1`,
		`media_ripper_reviews_pending 1`,
		"# TYPE media_ripper_delivered_bytes_total counter",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("metrics lack %q:\n%s", want, out)
		}
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain; version=0.0.4") {
		t.Errorf("content type %q", ct)
	}
}

// Discs that are copied without their drive count for it, together with the
// one it reads: two samples with the same labels are not valid.
func TestActivitySpeeds(t *testing.T) {
	act := func(kind string, speed float64) []pipeline.Activity {
		return []pipeline.Activity{{Kind: kind, Speed: speed}}
	}
	read := pipeline.Job{ID: "c", Drive: "/dev/sr0", Stage: pipeline.StageRipping, Activities: append(act("rip", 30), act("copy", 1)...)}
	got := activitySpeeds(pipeline.Snapshot{
		Drives: []pipeline.DriveStatus{{Path: "/dev/sr0", Job: &read}, {Path: "/dev/sr1"}},
		Finishing: []pipeline.Job{
			{ID: "a", Drive: "/dev/sr0", Stage: pipeline.StageDelivering, Activities: act("copy", 20)},
			{ID: "b", Drive: "/dev/sr1", Stage: pipeline.StagePostProcess, Activities: act("remux", 200)},
		},
	})
	want := map[activityKey]float64{{"/dev/sr0", "rip"}: 30, {"/dev/sr0", "copy"}: 21, {"/dev/sr1", "remux"}: 200}
	if !maps.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
}
