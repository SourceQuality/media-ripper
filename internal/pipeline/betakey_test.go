package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/notify"
	"github.com/sourcequality/media-ripper/internal/store"
)

func TestKeyNotice(t *testing.T) {
	now := time.Date(2027, 1, 24, 23, 30, 0, 0, time.FixedZone("EST", -5*3600))
	mine := func(until, latest, latestUntil string) store.BetaKeys {
		return store.BetaKeys{Latest: latest, Until: map[string]string{"mine": until, latest: latestUntil}}
	}
	old := func(b store.BetaKeys) store.BetaKeys { b.Old = map[string]bool{"mine": true}; return b }
	for name, tc := range map[string]struct {
		known store.BetaKeys
		level string
		say   []string // in the title or the detail
	}{
		"plenty of time":          {mine("2027-02-28", "mine", "2027-02-28"), "", nil},
		"eight days":              {mine("2027-02-01", "mine", "2027-02-01"), "", nil},
		"new key long before":     {mine("2027-02-28", "next", "2027-03-31"), "", nil},
		"a week":                  {mine("2027-01-31", "mine", "2027-01-31"), "soon", []string{"expires in 7 days", "31 January 2027", "NO NEXT"}},
		"a week, new one there":   {mine("2027-01-31", "next", "2027-02-28"), "soon+new", []string{"in 7 days", "New key available, valid until 28 February 2027"}},
		"tomorrow":                {mine("2027-01-25", "mine", "2027-01-25"), "soon", []string{"tomorrow"}},
		"last day":                {mine("2027-01-24", "mine", "2027-01-24"), "soon", []string{"today"}},
		"day after":               {mine("2027-01-23", "mine", "2027-01-23"), "expired", []string{"expired", "NO NEXT"}},
		"run out, new one there":  {mine("2026-12-31", "next", "2027-02-28"), "expired+new", []string{"expired", "28 February 2027"}},
		"run out, forum is later": {mine("2026-11-30", "next", "2026-12-31"), "expired", []string{"NO NEXT"}},
		"new one has no date":     {mine("2027-01-24", "next", ""), "soon+new", []string{"New key available."}},
		"replaced on the forum":   {old(mine("", "next", "2027-02-28")), "outdated+new", []string{"outdated", "28 February 2027"}},
		"replaced, forum is late": {old(mine("", "next", "2027-01-23")), "outdated", []string{"outdated", "NO NEXT"}},
		"on the forum again":      {old(mine("2027-03-31", "mine", "2027-03-31")), "", nil},
		"just put in":             {mine("", "next", "2027-02-28"), "", nil},
		"nothing known":           {store.BetaKeys{}, "", nil},
		"no date on the forum":    {mine("", "mine", ""), "", nil},
	} {
		n := keyNotice(now, "mine", tc.known, "NO NEXT")
		if tc.level == "" {
			if n != nil {
				t.Errorf("%s: unexpected notice %+v", name, n)
			}
			continue
		}
		if n == nil || n.level != tc.level || n.URL != makemkv.BetaKeyURL || n.Newer != strings.HasSuffix(tc.level, "+new") {
			t.Errorf("%s: got %+v, want %s", name, n, tc.level)
			continue
		}
		for _, s := range tc.say {
			if !strings.Contains(n.Title+"\n"+n.Detail, s) {
				t.Errorf("%s: %q is not in %q, %q", name, s, n.Title, n.Detail)
			}
		}
	}
}

// Days are calendar days, also across a change to summer time.
func TestDaysLeftAcrossClockChange(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	if n, _ := daysLeft(time.Date(2027, 3, 13, 0, 5, 0, 0, ny), "2027-03-15"); n != 2 {
		t.Fatalf("spring: %d", n)
	}
	if n, _ := daysLeft(time.Date(2027, 11, 6, 23, 55, 0, 0, ny), "2027-11-08"); n != 2 {
		t.Fatalf("autumn: %d", n)
	}
}

func betaKeyFor(c string) string { return "T-" + strings.Repeat(c, 66) }

// fakeForum is the forum post and a webhook that collects the notices.
type fakeForum struct {
	mu      sync.Mutex
	key     string
	until   time.Time // a day in the last month it works
	status  int
	deaf    bool // the webhook refuses
	reads   int
	notices []notify.Event
}

func (f *fakeForum) set(key string, until time.Time, status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.key, f.until, f.status = key, until, status
}

func (f *fakeForum) seen() (int, []notify.Event) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads, append([]notify.Event(nil), f.notices...)
}

func (f *fakeForum) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Method == http.MethodPost {
		if f.deaf {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		data, _ := io.ReadAll(r.Body)
		var ev notify.Event
		_ = json.Unmarshal(data, &ev)
		f.notices = append(f.notices, ev)
		return
	}
	f.reads++
	w.WriteHeader(f.status)
	fmt.Fprintf(w, "The current beta key is <pre><code>%s</code></pre> and is valid until end of %s.", f.key, f.until.Format("January 2006"))
}

func setupBetaKey(t *testing.T, key string) (*env, *fakeForum) {
	t.Helper()
	e := setup(t, movieInfo, fakeProvider{friends()})
	f := &fakeForum{status: http.StatusOK}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	was := betaKeyURL
	betaKeyURL = srv.URL
	t.Cleanup(func() { betaKeyURL = was })
	e.m.deps.Notifier = &notify.Notifier{WebhookURL: srv.URL}
	e.useKey(key)
	return e, f
}

// useKey saves a key the way the settings page does.
func (e *env) useKey(key string) {
	next := *e.m.Config()
	next.MakeMKV.SettingsDir = e.cfg.Workspace + "/makemkv"
	next.MakeMKV.Key = key
	e.m.SetConfig(&next)
}

// A key's life: known from the forum, about to run out, replaced there,
// and replaced here. Each stage is announced once, also after a restart.
func TestBetaKeyRunsOut(t *testing.T) {
	ctx := context.Background()
	old, next := betaKeyFor("a"), betaKeyFor("b")
	e, f := setupBetaKey(t, old)
	now := time.Now()
	f.set(old, now.AddDate(0, 3, 0), http.StatusOK)
	e.m.checkBetaKey(ctx)
	if n := e.m.BetaKey(); n != nil {
		t.Fatalf("notice for a fresh key: %+v", n)
	}
	if detail, warn := e.m.betaKeyState(); warn || !strings.Contains(detail, "valid until") {
		t.Fatalf("setup check: %q, warn %v", detail, warn)
	}

	// Three days left; the forum still shows the same key.
	last := func(key, day string) {
		k := e.st.BetaKeys()
		k.Until[keyID(key)] = day
		if err := e.st.SaveBetaKeys(k); err != nil {
			t.Fatal(err)
		}
	}
	last(old, now.AddDate(0, 0, 3).Format(betaKeyDay))
	e.m.announceBetaKey()
	e.m.announceBetaKey()
	_, got := f.seen()
	if len(got) != 1 || !strings.Contains(got[0].Summary, "No new key on the MakeMKV forum yet") || got[0].Type != "makemkv_key" || !strings.Contains(got[0].Title, "in 3 days") || got[0].URL != makemkv.BetaKeyURL {
		t.Fatalf("notices = %+v", got)
	}

	// The next key is posted; the service restarts and reads the forum.
	f.set(next, now.AddDate(0, 3, 0), http.StatusOK)
	st, err := store.Open(e.m.Config().StateDir())
	if err != nil {
		t.Fatal(err)
	}
	e.m.deps.Store, e.st = st, st
	e.m.beta.triedAt = time.Time{}
	e.m.checkBetaKey(ctx)
	e.m.checkBetaKey(ctx)
	reads, got := f.seen()
	if reads != 2 {
		t.Fatalf("the forum was read %d times", reads)
	}
	if len(got) != 2 || !strings.Contains(got[1].Summary, "New key available, valid until") || !strings.Contains(got[1].Summary, "Settings, MakeMKV") {
		t.Fatalf("notices = %+v", got)
	}
	if n := e.m.BetaKey(); n == nil || !n.Newer || !n.InSettings {
		t.Fatalf("notice = %+v", n)
	}

	// The new key goes in: nothing is left to do, and nothing to read.
	e.useKey(next)
	if n := e.m.BetaKey(); n != nil {
		t.Fatalf("notice after the new key went in: %+v", n)
	}
	e.m.checkBetaKey(ctx)
	if reads, got := f.seen(); reads != 2 || len(got) != 2 {
		t.Fatalf("%d reads, notices %+v", reads, got)
	}
}

// A key the forum does not show is an old one, but only when the forum was
// read after the key went in: it could be newer than what was read before.
func TestBetaKeyThatIsNotOnTheForum(t *testing.T) {
	ctx := context.Background()
	e, f := setupBetaKey(t, betaKeyFor("a"))
	f.set(betaKeyFor("b"), time.Now().AddDate(0, 2, 0), http.StatusOK)
	if n := e.m.BetaKey(); n != nil {
		t.Fatalf("notice before the forum was read: %+v", n)
	}
	e.m.checkBetaKey(ctx)
	if n := e.m.BetaKey(); n == nil || n.level != "outdated+new" {
		t.Fatalf("notice = %+v", n)
	}
	// A key posted a moment ago.
	f.set(betaKeyFor("c"), time.Now().AddDate(0, 4, 0), http.StatusOK)
	e.useKey(betaKeyFor("c"))
	if n := e.m.BetaKey(); n != nil {
		t.Fatalf("notice for a key newer than the last look: %+v", n)
	}
	e.m.checkBetaKey(ctx)
	if n := e.m.BetaKey(); n != nil {
		t.Fatalf("notice for the current key: %+v", n)
	}
	if reads, _ := f.seen(); reads != 2 {
		t.Fatalf("%d reads", reads)
	}
}

// A key that was already old when the forum was first read stays old when
// the forum's own key runs out before the next one is posted.
func TestOldBetaKeyStaysOld(t *testing.T) {
	ctx := context.Background()
	e, f := setupBetaKey(t, betaKeyFor("a"))
	f.set(betaKeyFor("b"), time.Now(), http.StatusOK)
	e.m.checkBetaKey(ctx)
	k := e.st.BetaKeys()
	k.Until[k.Latest] = time.Now().AddDate(0, 0, -1).Format(betaKeyDay)
	if err := e.st.SaveBetaKeys(k); err != nil {
		t.Fatal(err)
	}
	if n := e.m.BetaKey(); n == nil || n.level != "outdated" || !strings.Contains(n.Detail, "No new key on the MakeMKV forum yet") {
		t.Fatalf("notice = %+v", n)
	}
	f.set(betaKeyFor("c"), time.Now().AddDate(0, 2, 0), http.StatusOK)
	e.m.beta.triedAt = time.Time{}
	e.m.checkBetaKey(ctx)
	if n := e.m.BetaKey(); n == nil || n.level != "outdated+new" {
		t.Fatalf("notice = %+v", n)
	}
}

// A forum that cannot be read is not asked again at once. Nothing is claimed
// about what it shows, and the setup check says what went wrong.
func TestBetaKeyForumRefuses(t *testing.T) {
	ctx := context.Background()
	e, f := setupBetaKey(t, betaKeyFor("a"))
	f.set("", time.Now(), http.StatusForbidden)
	e.m.checkBetaKey(ctx)
	e.m.checkBetaKey(ctx)
	if reads, got := f.seen(); reads != 1 || len(got) != 0 {
		t.Fatalf("%d reads, notices %+v", reads, got)
	}
	if detail, warn := e.m.betaKeyState(); !warn || !strings.Contains(detail, "403") {
		t.Fatalf("setup check: %q, warn %v", detail, warn)
	}
	// Its last day is known from before.
	for days, title := range map[int]string{90: "", 3: "in 3 days", -2: "expired"} {
		k := e.st.BetaKeys()
		k.Until[keyID(betaKeyFor("a"))] = time.Now().AddDate(0, 0, days).Format(betaKeyDay)
		if err := e.st.SaveBetaKeys(k); err != nil {
			t.Fatal(err)
		}
		if detail, warn := e.m.betaKeyState(); !warn || !strings.Contains(detail, "403") || !strings.Contains(detail, title) {
			t.Errorf("%d days, setup check: %q, warn %v", days, detail, warn)
		}
		if n := e.m.BetaKey(); (n == nil) != (title == "") || n != nil && (strings.Contains(n.Detail, "yet") || !strings.Contains(n.Detail, "could not be reached")) {
			t.Errorf("%d days: notice %+v", days, n)
		}
	}
}

// A notice nobody got is sent again; one that arrived is not.
func TestBetaKeyNoticeIsTriedAgain(t *testing.T) {
	ctx := context.Background()
	e, f := setupBetaKey(t, betaKeyFor("a"))
	f.set(betaKeyFor("b"), time.Now().AddDate(0, 2, 0), http.StatusOK)
	hook := e.m.deps.Notifier
	e.m.deps.Notifier = &notify.Notifier{} // no target set up yet
	e.useKey(betaKeyFor("a"))
	e.m.checkBetaKey(ctx)
	e.m.deps.Notifier = hook
	e.useKey(betaKeyFor("a"))
	f.deaf = true
	e.m.checkBetaKey(ctx)
	if _, got := f.seen(); len(got) != 0 {
		t.Fatalf("notices = %+v", got)
	}
	f.deaf = false
	e.m.checkBetaKey(ctx)
	e.m.checkBetaKey(ctx)
	if _, got := f.seen(); len(got) != 1 {
		t.Fatalf("notices = %+v", got)
	}
}

// Registration keys do not run out, and the check can be turned off.
func TestBetaKeyNotLookedUp(t *testing.T) {
	ctx := context.Background()
	e, f := setupBetaKey(t, "M-"+strings.Repeat("a", 66))
	f.set(betaKeyFor("b"), time.Now().AddDate(0, 2, 0), http.StatusOK)
	e.m.checkBetaKey(ctx)
	e.useKey(betaKeyFor("a"))
	off := *e.m.Config()
	off.MakeMKV.CheckKey = false
	e.m.SetConfig(&off)
	e.m.checkBetaKey(ctx)
	if reads, _ := f.seen(); reads != 0 || e.m.BetaKey() != nil {
		t.Fatalf("%d reads, notice %+v", reads, e.m.BetaKey())
	}
}

// Where the key is replaced depends on where it comes from.
func TestBetaKeySaysWhereToChangeIt(t *testing.T) {
	e, f := setupBetaKey(t, betaKeyFor("a"))
	f.set(betaKeyFor("b"), time.Now().AddDate(0, 2, 0), http.StatusOK)
	e.m.checkBetaKey(context.Background())
	env := *e.m.Config()
	env.EnvOverrides = []string{"makemkv.key"}
	e.m.SetConfig(&env)
	if n := e.m.BetaKey(); n == nil || n.InSettings || !strings.Contains(n.Detail, "MR_MAKEMKV_KEY") {
		t.Fatalf("key from the environment: %+v", n)
	}
	// The variable does nothing when settings.conf is left alone.
	own := env
	own.MakeMKV.WriteSettings = false
	e.m.SetConfig(&own)
	if n := e.m.BetaKey(); n == nil || n.InSettings || !strings.Contains(n.Detail, "settings.conf") || strings.Contains(n.Detail, "MR_MAKEMKV_KEY") {
		t.Fatalf("key managed outside: %+v", n)
	}
	// Changed there by hand, it is noticed at once.
	if err := makemkv.WriteSettings(own.MakeMKV.SettingsDir, betaKeyFor("b"), ""); err != nil {
		t.Fatal(err)
	}
	if n := e.m.BetaKey(); n != nil {
		t.Fatalf("notice after the change: %+v", n)
	}
}

// Run looks up the key at the start and again when another one is saved.
func TestRunWatchesTheBetaKey(t *testing.T) {
	e, f := setupBetaKey(t, betaKeyFor("a"))
	f.set(betaKeyFor("b"), time.Now().AddDate(0, 2, 0), http.StatusOK)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() { _ = e.m.Run(ctx) }()
	wait := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if ok() {
				return
			}
		}
		t.Fatalf("%s: notice %+v", what, e.m.BetaKey())
	}
	wait("at the start", func() bool { _, got := f.seen(); return len(got) == 1 && e.m.BetaKey() != nil })
	f.set(betaKeyFor("c"), time.Now().AddDate(0, 4, 0), http.StatusOK)
	e.useKey(betaKeyFor("c"))
	wait("after saving another key", func() bool { reads, _ := f.seen(); return reads == 2 && e.m.BetaKey() == nil })
}
