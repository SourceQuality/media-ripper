package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/notify"
	"github.com/sourcequality/media-ripper/internal/store"
)

const (
	// betaKeyWarnDays is how many days before its last day a beta key is
	// announced to run out.
	betaKeyWarnDays = 7
	betaKeyDay      = "2006-01-02"
)

var (
	betaKeyURL = makemkv.BetaKeyURL
	// The forum is read once a day, and more often while a new key is
	// waited for or the last try failed.
	betaKeyEvery     = 24 * time.Hour
	betaKeyEverySoon = 6 * time.Hour
)

// KeyNotice says that MakeMKV's beta key needs replacing, for the web UI
// and the notification.
type KeyNotice struct {
	Title  string `json:"title"`
	Detail string `json:"detail"`
	URL    string `json:"url"`
	// Newer: the forum already has another key.
	Newer bool `json:"newer"`
	// InSettings: the key can be replaced on the settings page.
	InSettings bool `json:"in_settings"`

	id, level string // which key, and what is announced about it once
}

// betaKeyMonitor is what this run knows; what outlives it is in the store.
type betaKeyMonitor struct {
	mu       sync.Mutex
	key      string    // the key MakeMKV uses
	keySince time.Time // when that key was first seen
	triedAt  time.Time // the last look at the forum
	err      error     // why it did not work
	logged   string    // the last notice written to the log
	wake     chan struct{}
}

func keyID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:8])
}

// lookAtKey notes which key MakeMKV uses now. settings.conf decides: it can
// hold one that was never in the configuration.
func (m *Manager) lookAtKey(cfg *config.Config) {
	key, err := makemkv.StoredKey(cfg.MakeMKV.SettingsDir)
	if err != nil || key == "" {
		key = cfg.MakeMKV.Key
	}
	b := &m.beta
	b.mu.Lock()
	changed := key != b.key
	if changed {
		b.key, b.keySince = key, time.Now()
	}
	b.mu.Unlock()
	if changed {
		m.wakeBetaKey()
	}
}

func (m *Manager) wakeBetaKey() {
	select {
	case m.beta.wake <- struct{}{}:
	default:
	}
}

// betaKeyInUse returns the beta key to watch and what is known about the
// last look at the forum; ok is false when there is nothing to watch.
func (m *Manager) betaKeyInUse() (id string, tried bool, forumErr error, ok bool) {
	cfg := m.Config()
	if !cfg.MakeMKV.WriteSettings {
		m.lookAtKey(cfg) // it is changed there by hand
	}
	b := &m.beta
	b.mu.Lock()
	defer b.mu.Unlock()
	if !cfg.MakeMKV.CheckKey || !makemkv.IsBetaKey(b.key) {
		return "", false, nil, false
	}
	return keyID(b.key), !b.triedAt.IsZero(), b.err, true
}

// BetaKey returns the notice about the beta key in use, nil when there is
// nothing to do about it.
func (m *Manager) BetaKey() *KeyNotice {
	id, tried, forumErr, ok := m.betaKeyInUse()
	if !ok {
		return nil
	}
	noNext := ""
	switch {
	case forumErr != nil:
		noNext = " The MakeMKV forum could not be read, so look there for the next key."
	case tried:
		noNext = " The next key is not on the MakeMKV forum yet."
	}
	n := keyNotice(time.Now(), id, m.deps.Store.BetaKeys(), noNext)
	if n == nil {
		return nil
	}
	cfg := m.Config()
	switch {
	case !cfg.MakeMKV.WriteSettings:
		n.Detail += " The key is in MakeMKV's own settings.conf: change it there."
	case slices.Contains(cfg.EnvOverrides, "makemkv.key"):
		n.Detail += " The key comes from MR_MAKEMKV_KEY: change it there, then restart Media Ripper."
	default:
		n.InSettings = true
	}
	return n
}

// keyNotice decides what there is to say about the beta key named id. noNext
// is what to say when no newer key is known.
func keyNotice(now time.Time, id string, known store.BetaKeys, noNext string) *KeyNotice {
	left, dated := daysLeft(now, known.Until[id])
	next, nextDated := daysLeft(now, known.Until[known.Latest])
	n := &KeyNotice{URL: makemkv.BetaKeyURL, id: id,
		Newer: known.Latest != "" && known.Latest != id && (!nextDated || next >= 0 && (!dated || next > left))}
	switch {
	case dated && left > betaKeyWarnDays:
		return nil
	case dated && left >= 0:
		n.level, n.Title = "soon", "MakeMKV's beta key runs out "+inDays(left)
		n.Detail = fmt.Sprintf("Its last day is %s.", longDay(known.Until[id]))
	case dated:
		n.level, n.Title = "expired", "MakeMKV's beta key has run out"
		n.Detail = fmt.Sprintf("Its last day was %s, so MakeMKV may refuse discs until it has a new one.", longDay(known.Until[id]))
	case known.Old[id]:
		n.level, n.Title = "outdated", "MakeMKV's beta key is an old one"
		n.Detail = "It may have run out already."
	default:
		return nil
	}
	switch {
	case !n.Newer:
		n.Detail += noNext
	case nextDated:
		n.Detail += fmt.Sprintf(" The MakeMKV forum has a new one, valid until %s.", longDay(known.Until[known.Latest]))
	default:
		n.Detail += " The MakeMKV forum has a new one."
	}
	if n.Newer {
		n.level += "+new"
	}
	return n
}

// daysLeft counts the calendar days from now to day; 0 is today.
func daysLeft(now time.Time, day string) (int, bool) {
	d, err := time.ParseInLocation(betaKeyDay, day, now.Location())
	if err != nil {
		return 0, false
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	return int(math.Round(d.Sub(today).Hours() / 24)), true
}

func inDays(n int) string {
	switch n {
	case 0:
		return "today"
	case 1:
		return "tomorrow"
	}
	return fmt.Sprintf("in %d days", n)
}

func longDay(day string) string {
	d, err := time.Parse(betaKeyDay, day)
	if err != nil {
		return day
	}
	return d.Format("2 January 2006")
}

// watchBetaKey keeps the notice current and sends it.
func (m *Manager) watchBetaKey(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		m.checkBetaKey(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.lookAtKey(m.Config())
		case <-m.beta.wake:
		}
	}
}

func (m *Manager) checkBetaKey(ctx context.Context) {
	id, _, forumErr, ok := m.betaKeyInUse()
	if !ok {
		return
	}
	b := &m.beta
	b.mu.Lock()
	keySince, triedAt := b.keySince, b.triedAt
	b.mu.Unlock()
	every := betaKeyEvery
	if n := m.BetaKey(); forumErr != nil || n != nil && !n.Newer {
		every = betaKeyEverySoon
	}
	// A key that was just put in can be newer than what was read before.
	unknown := m.deps.Store.BetaKeys().Until[id] == "" && triedAt.Before(keySince)
	if unknown || time.Since(triedAt) >= every {
		m.readForum(ctx, id)
		if ctx.Err() != nil {
			return
		}
	}
	m.announceBetaKey()
}

// readForum notes the key the forum shows now and its last day. inUse is the
// key that was in use before the forum was read.
func (m *Manager) readForum(ctx context.Context, inUse string) {
	got, err := makemkv.FetchBetaKey(ctx, m.deps.HTTPClient, betaKeyURL)
	if ctx.Err() != nil {
		return
	}
	b := &m.beta
	b.mu.Lock()
	first := b.err == nil
	b.triedAt, b.err = time.Now(), err
	b.mu.Unlock()
	if err != nil {
		if first {
			m.log.Warn("cannot look up when the MakeMKV beta key runs out", "err", err)
		}
		return
	}
	known := m.deps.Store.BetaKeys()
	known.Latest = keyID(got.Key)
	if !got.ValidUntil.IsZero() {
		day := got.ValidUntil.Format(betaKeyDay)
		if known.Until[known.Latest] != day {
			delete(known.Told, known.Latest) // the same key was given more time
		}
		known.Until[known.Latest] = day
	}
	// A key the forum does not show is an old one, unless the forum itself
	// is behind: then it can be newer.
	left, dated := daysLeft(time.Now(), known.Until[known.Latest])
	if inUse != known.Latest && known.Until[inUse] == "" && (!dated || left >= 0) {
		known.Old[inUse] = true
	}
	m.saveBetaKeys(known)
}

func (m *Manager) saveBetaKeys(known store.BetaKeys) {
	if err := m.deps.Store.SaveBetaKeys(known); err != nil {
		m.log.Warn("save beta key dates", "err", err)
	}
}

// announceBetaKey sends the notice once, and again only when it says
// something else: the new key is out, or the old one has run out. One that
// nobody got is tried again on the next round.
func (m *Manager) announceBetaKey() {
	n := m.BetaKey()
	if n == nil {
		return
	}
	known := m.deps.Store.BetaKeys()
	if known.Told[n.id] == n.level {
		return
	}
	b := &m.beta
	b.mu.Lock()
	first := b.logged != n.id+n.level
	b.logged = n.id + n.level
	b.mu.Unlock()
	if first {
		m.log.Warn("makemkv beta key", "notice", n.Title, "detail", n.Detail)
	}
	detail := n.Detail
	if n.InSettings {
		detail += " Enter it in Media Ripper's settings, under MakeMKV."
	}
	if m.rt.Load().notifier.Deliver(context.Background(), notify.Event{Type: "makemkv_key", Title: n.Title, Summary: detail, URL: n.URL}) {
		known.Told[n.id] = n.level
		m.saveBetaKeys(known)
	}
}

// betaKeyState is the beta key's line in the setup check: what to add to
// "key accepted", and whether it needs attention.
func (m *Manager) betaKeyState() (detail string, warn bool) {
	id, tried, forumErr, ok := m.betaKeyInUse()
	if !ok {
		return "", false
	}
	day := m.deps.Store.BetaKeys().Until[id]
	if n := m.BetaKey(); n != nil {
		detail, warn = n.Title+". "+n.Detail, true
	} else if day != "" {
		detail = "It is a beta key, valid until " + longDay(day) + "."
	} else if tried && forumErr == nil {
		detail, warn = "It is a beta key, and the MakeMKV forum does not say how long it works.", true
	}
	if forumErr != nil {
		return strings.TrimSpace(detail + " Looking up beta keys on the MakeMKV forum failed: " + forumErr.Error()), true
	}
	return detail, warn
}
