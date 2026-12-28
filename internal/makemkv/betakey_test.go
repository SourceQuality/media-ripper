package makemkv

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testBetaKey = "T-abcDEF0123456789_abcDEF0123456789@abcDEF0123456789_abcDEF01234567"

// The forum's markup, as of December 2026.
const forumPage = `<html><head><title>MakeMKV is free while in beta</title></head><body><div class="content">As stated on a main page all features of MakeMKV are free while program is in beta.<br>
<br>
The current beta key is <div class="codebox"><p>Code: <a href="#" onclick="selectCode(this); return false;">Select all</a></p><pre><code>` + testBetaKey + `</code></pre></div> and is valid until end of January 2027. Please check back for updated key on this page.</div></body></html>`

func TestParseBetaKey(t *testing.T) {
	for name, tc := range map[string]struct{ page, key, until string }{
		"forum":     {forumPage, testBetaKey, "2027-01-31"},
		"leap year": {strings.Replace(forumPage, "January 2027", "February\n2028", 1), testBetaKey, "2028-02-29"},
		"december":  {strings.Replace(forumPage, "January 2027", "December 2026", 1), testBetaKey, "2026-12-31"},
		"no date":   {strings.Replace(forumPage, "end of January 2027", "further notice", 1), testBetaKey, ""},
		"bad month": {strings.Replace(forumPage, "January", "Smarch", 1), testBetaKey, ""},
	} {
		got, err := parseBetaKey(tc.page)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		until := ""
		if !got.ValidUntil.IsZero() {
			until = got.ValidUntil.Format("2006-01-02")
		}
		if got.Key != tc.key || until != tc.until {
			t.Errorf("%s: got %q until %q", name, got.Key, until)
		}
	}
	for _, page := range []string{"", "<html>Just a moment...</html>", "valid until end of January 2027", "T-shirt"} {
		if k, err := parseBetaKey(page); err == nil {
			t.Errorf("%q: found %+v", page, k)
		}
	}
}

func TestFetchBetaKey(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.UserAgent(), "media-ripper") {
			t.Errorf("user agent = %q", r.UserAgent())
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(forumPage))
	}))
	defer srv.Close()
	if k, err := FetchBetaKey(context.Background(), nil, srv.URL); err != nil || k.Key != testBetaKey {
		t.Fatalf("got %+v, %v", k, err)
	}
	status = http.StatusForbidden
	if _, err := FetchBetaKey(context.Background(), nil, srv.URL); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("a refused page must be an error, got %v", err)
	}
}

func TestStoredKey(t *testing.T) {
	dir := t.TempDir()
	if k, err := StoredKey(dir); err != nil || k != "" {
		t.Fatalf("no file: %q, %v", k, err)
	}
	if err := WriteSettings(dir, testBetaKey, ""); err != nil {
		t.Fatal(err)
	}
	if k, _ := StoredKey(dir); k != testBetaKey {
		t.Fatalf("written key = %q", k)
	}
	// Written by hand, without quotes.
	if err := os.WriteFile(filepath.Join(dir, "settings.conf"), []byte("app_Key = M-registered\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if k, _ := StoredKey(dir); k != "M-registered" || IsBetaKey(k) {
		t.Fatalf("hand-written key = %q", k)
	}
}
