package makemkv

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// BetaKeyURL is the forum post where MakeMKV's author publishes the current
// beta key. MakeMKV itself does not say when a key runs out; this post does.
const BetaKeyURL = "https://forum.makemkv.com/forum/viewtopic.php?t=1053"

// BetaKey is the key the forum shows.
type BetaKey struct {
	Key string
	// ValidUntil is the last day it works; zero when the post does not say.
	ValidUntil time.Time
}

// IsBetaKey tells the shared beta key, which runs out every month or two,
// from a registration key, which does not.
func IsBetaKey(key string) bool { return strings.HasPrefix(key, "T-") }

var (
	tagRe        = regexp.MustCompile(`<[^>]*>`)
	betaKeyRe    = regexp.MustCompile(`\bT-[\w@]{40,}`)
	validUntilRe = regexp.MustCompile(`(?i)valid until (?:the )?end of ([a-z]+),? (\d{4})`)
)

// FetchBetaKey reads the current beta key and its last day from the forum.
func FetchBetaKey(ctx context.Context, client *http.Client, url string) (BetaKey, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return BetaKey{}, err
	}
	req.Header.Set("User-Agent", "media-ripper (https://github.com/sourcequality/media-ripper)")
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return BetaKey{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return BetaKey{}, fmt.Errorf("the MakeMKV forum answered %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return BetaKey{}, err
	}
	return parseBetaKey(string(body))
}

// parseBetaKey finds "The current beta key is T-… and is valid until end of
// January 2027" in the forum page.
func parseBetaKey(page string) (BetaKey, error) {
	text := strings.Join(strings.Fields(html.UnescapeString(tagRe.ReplaceAllString(page, " "))), " ")
	at := betaKeyRe.FindStringIndex(text)
	if at == nil {
		return BetaKey{}, errors.New("no beta key found on the MakeMKV forum page")
	}
	k := BetaKey{Key: text[at[0]:at[1]]}
	if m := validUntilRe.FindStringSubmatch(text[at[1]:]); m != nil {
		if first, err := time.Parse("January 2006", m[1]+" "+m[2]); err == nil {
			k.ValidUntil = first.AddDate(0, 1, -1)
		}
	}
	return k, nil
}

// StoredKey is the key in MakeMKV's settings.conf, the one makemkvcon uses;
// empty when there is none.
func StoredKey(dir string) (string, error) {
	dir, err := settingsDir(dir)
	if err != nil {
		return "", err
	}
	conf, _ := readSettings(filepath.Join(dir, "settings.conf"))
	v := conf["app_Key"]
	if s, err := strconv.Unquote(v); err == nil {
		v = s
	}
	return strings.TrimSpace(v), nil
}
