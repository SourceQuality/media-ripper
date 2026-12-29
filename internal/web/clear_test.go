package web

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/sourcequality/media-ripper/internal/pipeline"
)

func TestClearHistory(t *testing.T) {
	st, do := testServer(t, nil)
	for id, stage := range map[string]pipeline.Stage{"bad": pipeline.StageFailed, "good": pipeline.StageDone} {
		if err := st.AppendHistory(map[string]any{"id": id, "stage": stage}); err != nil {
			t.Fatal(err)
		}
	}
	_, before := do("GET", "/api/status?lean=1", "")
	for _, body := range []string{"", "{}", `{"ids":[]}`, "[]"} {
		if code, out := do("POST", "/api/history/clear", body); code != 400 {
			t.Fatalf("%q: %d %s", body, code, out)
		}
	}
	if code, body := do("POST", "/api/history/clear", `{"ids":["bad","good","nope"]}`); code != 200 || !strings.Contains(body, `"cleared": 1`) || !strings.Contains(body, `"kept": 1`) {
		t.Fatalf("clear: %d %s", code, body)
	}
	if code, body := do("POST", "/api/history/clear/files", `{"ids":["good"]}`); code != 200 || !strings.Contains(body, `"files": []`) {
		t.Fatalf("files: %d %s", code, body)
	}
	if _, body := do("GET", "/api/history", ""); strings.Contains(body, `"bad"`) || !strings.Contains(body, `"good"`) {
		t.Fatalf("history: %s", body)
	}
	stamp := func(body string) string {
		var v struct{ History string }
		if err := json.Unmarshal([]byte(body), &v); err != nil || v.History == "" {
			t.Fatalf("no history stamp: %v %s", err, body)
		}
		return v.History
	}
	if _, after := do("GET", "/api/status?lean=1", ""); stamp(after) == stamp(before) {
		t.Fatal("other pages are not told that the history changed")
	}
	if code, _ := do("GET", "/api/jobs/bad", ""); code != 404 {
		t.Fatalf("cleared disc: %d", code)
	}
}
