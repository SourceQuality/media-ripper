// Package updates finds newer media-ripper releases on GitHub and installs
// them while nothing is going on.
package updates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Release is a published version.
type Release struct {
	Tag string `json:"tag"`
	URL string `json:"url"`

	repo  string // where it was found
	asset *asset // this machine's program, nil when there is none
}

// id is what tells a release from every other one.
func (r *Release) id() string { return r.repo + "@" + r.Tag }

// Settings are read on every round, so changes in the web UI apply
// without a restart.
type Settings struct {
	Check bool
	Auto  bool   // install without being asked
	Repo  string // "owner/name"
	Token string // needed for a private repository
}

// The stages of an update.
const (
	Available   = "available"
	Downloading = "downloading"
	Waiting     = "waiting" // downloaded; Status.Busy says for what
	Restarting  = "restarting"
)

// Status is the newer release and what is being done about it, for the web UI.
type Status struct {
	Release
	State string `json:"state"`
	// Auto: it is installed without being asked for.
	Auto bool `json:"auto"`
	// CanInstall: it can be installed from here.
	CanInstall bool   `json:"can_install"`
	Busy       string `json:"busy,omitempty"`
	Error      string `json:"error,omitempty"`
}

var (
	checkEvery = 12 * time.Hour
	// retryAfter is when a check or a download that failed is tried again; a
	// download then waits twice as long every time, up to checkEvery.
	retryAfter = time.Hour
	busyEvery  = 10 * time.Second
	// quietFor is how long nothing must have been going on, and nobody must
	// have used the app, before an update that nobody asked for restarts it.
	quietFor = 5 * time.Minute
	// healthyAfter is how long a new version must stay up to be kept.
	healthyAfter = time.Minute
)

// Watcher polls for the latest release and installs it. The zero value is not
// usable; set Current and Settings, and the rest to install.
type Watcher struct {
	Current  string // this build's version, e.g. "v0.5.0" or "v0.5.0-3-gabc123"
	Settings func() Settings
	HTTP     *http.Client
	Logger   *slog.Logger
	APIBase  string // tests

	// Dir is where updates are kept.
	Dir Dir
	// Busy says what a restart would interrupt, "" for nothing.
	Busy func() string
	// Used is when a person last did something. Optional.
	Used func() time.Time
	// Ready says why the app would not start again, nil when it would.
	Ready func() error
	// Restart ends this process and starts the installed version. Nil means
	// that updates are only shown.
	Restart func()
	// Tell passes on that an update was installed or did not start.
	Tell func(Notice)

	mu     sync.Mutex
	latest *Release
	warned bool
	wanted string // the id of the release a person asked for
	ready  Build  // the update that is downloaded
	state  string
	busy   string
	err    error
	wake   chan struct{}
}

func (w *Watcher) log() *slog.Logger {
	if w.Logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return w.Logger
}

// Available returns the newer release, or nil when this build is current
// or nothing could be checked. A release of a repository that is no longer
// the one in the settings does not count.
func (w *Watcher) Available() *Release {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.latest == nil || w.latest.repo != w.Settings().Repo || !Newer(w.Current, w.latest.Tag) {
		return nil
	}
	r := *w.latest
	return &r
}

// Status returns the newer release and how far its installation is, nil when
// there is none.
func (w *Watcher) Status() *Status {
	r := w.Available()
	if r == nil {
		return nil
	}
	auto := w.automatic(r)
	w.mu.Lock()
	defer w.mu.Unlock()
	s := &Status{Release: *r, State: w.state, Busy: w.busy, Auto: auto, CanInstall: w.canInstall() && r.installable() == nil}
	if s.State == "" {
		s.State = Available
	}
	if w.err != nil {
		s.Error = w.err.Error()
	}
	return s
}

func (w *Watcher) canInstall() bool { return w.Restart != nil && w.Dir.Path != "" }

// automatic reports whether a release is installed without being asked for.
func (w *Watcher) automatic(r *Release) bool {
	s := w.Settings()
	return w.canInstall() && s.Check && s.Auto && r.installable() == nil && !w.Dir.skips(r.Tag)
}

// Install asks for the newer release to be installed as soon as nothing is
// going on.
func (w *Watcher) Install() error {
	r := w.Available()
	switch {
	case r == nil:
		return errors.New("no newer version")
	case !w.canInstall():
		return errors.New("updates cannot be installed on this system")
	}
	if err := r.installable(); err != nil {
		return err
	}
	w.mu.Lock()
	w.wanted, w.err = r.id(), nil
	if w.state == "" {
		w.state = Downloading
	}
	wake := w.wakeLocked()
	w.mu.Unlock()
	select {
	case wake <- struct{}{}:
	default:
	}
	return nil
}

func (w *Watcher) wakeLocked() chan struct{} {
	if w.wake == nil {
		w.wake = make(chan struct{}, 1)
	}
	return w.wake
}

// Run checks now and then regularly until ctx ends, and installs what it
// finds.
func (w *Watcher) Run(ctx context.Context) {
	w.mu.Lock()
	wake := w.wakeLocked()
	w.mu.Unlock()
	if !w.settleIn(ctx) {
		return
	}
	var (
		checked            Settings // what the last check went by
		nextCheck, nextTry time.Time
		again              = retryAfter
		quiet              time.Time // since when nothing has been going on
	)
	for {
		now := time.Now()
		if s := w.Settings(); s != checked || !now.Before(nextCheck) {
			checked, nextCheck = s, now.Add(checkEvery)
			if w.check(ctx) != nil {
				nextCheck = now.Add(min(checkEvery, retryAfter))
			}
		}
		pause := time.Until(nextCheck)
		if r := w.due(); r == nil {
			w.set("", "", nil)
			quiet = time.Time{}
			pause = min(pause, busyEvery) // the settings may change
		} else if ready := w.downloaded(); ready != r.build() {
			if !now.Before(nextTry) {
				w.set(Downloading, "", nil)
				b, err := w.fetch(ctx, r)
				if ctx.Err() != nil {
					return
				}
				if err != nil {
					w.fail(r, err)
					nextTry = now.Add(min(again, checkEvery))
					again = min(2*again, checkEvery)
				} else {
					w.log().Info("update downloaded", "version", r.Tag)
					w.setDownloaded(b)
					pause, again = 0, retryAfter
				}
			}
			pause = min(pause, max(0, time.Until(nextTry)), busyEvery)
		} else if busy := w.Busy(); busy != "" {
			w.set(Waiting, busy, nil)
			quiet, pause = time.Time{}, busyEvery
		} else {
			if quiet.IsZero() {
				quiet = now
			}
			if w.asked(r) || now.Sub(quiet) >= quietFor && w.unused(now) >= quietFor {
				if w.install(r, ready) {
					return
				}
				w.setDownloaded(Build{})
				nextTry = now.Add(retryAfter)
			} else {
				w.set(Waiting, "", nil)
			}
			pause = busyEvery
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		case <-wake:
			nextTry = time.Time{}
		}
	}
}

// settleIn waits until this version, when it is a new one, has stayed up, and
// passes on what there is to tell. It reports whether to go on.
func (w *Watcher) settleIn(ctx context.Context) bool {
	for w.Dir.trial(w.Current) {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(healthyAfter):
		}
		if err := w.Dir.confirm(w.Current); err != nil {
			w.log().Error("cannot note that the update works", "version", w.Current, "err", err)
		}
	}
	if n := w.Dir.takeNotice(); n != nil {
		if n.Failed {
			w.log().Error("update did not start; the version before it is running again", "version", n.Version, "running", w.Current)
		} else {
			w.log().Info("updated", "version", n.Version)
		}
		if w.Tell != nil {
			w.Tell(*n)
		}
	}
	return true
}

// due returns the release to install now, if any.
func (w *Watcher) due() *Release {
	r := w.Available()
	if r == nil || !w.asked(r) && !w.automatic(r) {
		return nil
	}
	return r
}

func (w *Watcher) asked(r *Release) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.wanted == r.id()
}

// unused is for how long nobody has used the app.
func (w *Watcher) unused(now time.Time) time.Duration {
	if w.Used == nil {
		return quietFor
	}
	return now.Sub(w.Used())
}

func (w *Watcher) downloaded() Build {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ready
}

func (w *Watcher) setDownloaded(b Build) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ready = b
}

// UseReady is for a restart that has another reason: it switches to the
// update that waits to be installed, if it is downloaded.
func (w *Watcher) UseReady() {
	r := w.due()
	if r == nil || w.downloaded() != r.build() {
		return
	}
	if err := w.Dir.use(r.build(), w.Current); err != nil {
		w.log().Error("update not used", "version", r.Tag, "err", err)
	}
}

func (w *Watcher) set(state, busy string, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.state, w.busy, w.err = state, busy, err
}

func (w *Watcher) fail(r *Release, err error) {
	w.log().Error("update failed", "version", r.Tag, "err", err)
	w.set(Available, "", err)
}

// install switches to a downloaded build and restarts. It reports whether
// that is happening.
func (w *Watcher) install(r *Release, b Build) bool {
	if w.Ready != nil {
		if err := w.Ready(); err != nil {
			w.fail(r, err)
			return false
		}
	}
	if err := w.Dir.use(b, w.Current); err != nil {
		w.fail(r, err)
		return false
	}
	w.log().Info("restarting to update", "from", w.Current, "to", b.Version)
	w.set(Restarting, "", nil)
	w.Restart()
	return true
}

// errNotVisible is GitHub's 404 for a private repository without a token.
var errNotVisible = errors.New("repository not found, private or without releases")

// Check looks for a newer release now.
func (w *Watcher) Check(ctx context.Context) error {
	switch s := w.Settings(); {
	case !s.Check:
		return errors.New("update check is off")
	case s.Repo == "":
		return errors.New("no GitHub repository set")
	}
	if _, ok := parse(w.Current); !ok {
		return fmt.Errorf("build %q has no version number", w.Current)
	}
	return w.check(ctx)
}

func (w *Watcher) check(ctx context.Context) error {
	s := w.Settings()
	if !s.Check || s.Repo == "" {
		return nil
	}
	rel, err := w.Latest(ctx, s)
	w.mu.Lock()
	first := !w.warned
	w.warned = err != nil
	news := err == nil && (w.latest == nil || w.latest.id() != rel.id())
	if err == nil {
		w.latest = rel
	}
	w.mu.Unlock()
	if err != nil {
		if first {
			w.log().Info("update check unavailable", "repo", s.Repo, "err", err)
		}
		return err
	}
	if news && Newer(w.Current, rel.Tag) {
		w.log().Info("update available", "current", w.Current, "latest", rel.Tag, "url", rel.URL)
	}
	return nil
}

// request prepares a request about the repository to GitHub's API.
func (w *Watcher) request(ctx context.Context, s Settings, path, accept string) (*http.Request, error) {
	base := w.APIBase
	if base == "" {
		base = "https://api.github.com"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/repos/"+s.Repo+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "media-ripper/"+w.Current)
	if s.Token != "" {
		req.Header.Set("Authorization", "Bearer "+s.Token)
	}
	return req, nil
}

// plain leaves the address out of a failed request's error. The one that
// GitHub serves files from is very long, and signed.
func plain(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		return fmt.Errorf("github: %w", u.Err)
	}
	return err
}

// Latest asks GitHub for the newest published release.
func (w *Watcher) Latest(ctx context.Context, s Settings) (*Release, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := w.request(ctx, s, "/releases/latest", "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	client := w.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, plain(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, errNotVisible
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("github: %s", resp.Status)
	}
	var r struct {
		Tag    string  `json:"tag_name"`
		URL    string  `json:"html_url"`
		Assets []asset `json:"assets"`
	}
	if err := json.Unmarshal(body, &r); err != nil || r.Tag == "" {
		return nil, fmt.Errorf("github: unexpected release data")
	}
	rel := &Release{Tag: r.Tag, URL: r.URL, repo: s.Repo}
	for _, a := range r.Assets {
		if a.Name == assetName() {
			rel.asset = &a
		}
	}
	return rel, nil
}

// Newer reports whether latest is a later version than current. A build
// past a tag ("v0.5.0-3-gabc") counts as that tag; unversioned builds
// ("dev", a bare commit) never ask to be updated.
func Newer(current, latest string) bool {
	c, ok1 := parse(current)
	l, ok2 := parse(latest)
	if !ok1 || !ok2 {
		return false
	}
	for i := range c {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

func parse(v string) ([3]int, bool) {
	var out [3]int
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}
