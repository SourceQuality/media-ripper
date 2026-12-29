package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/sourcequality/media-ripper/internal/arr"
	"github.com/sourcequality/media-ripper/internal/metadata"
)

// The posters and wide pictures of movies and shows, for the themes of the
// web page: from TMDB, else from what Radarr and Sonarr know. Each is
// downloaded once and kept in the state folder.

const (
	artAtOnce = 4 // so that a full shelf does not flood the sites
	artLimit  = 60 * time.Second
	artRetry  = 10 * time.Minute // before what is missing is looked for again
	artKept   = 3000             // files; the oldest go first
	// TMDB allows a copy to be kept for six months.
	artAge = 170 * 24 * time.Hour
)

// ArtRef names a movie or a show by the ids its sources know it by.
type ArtRef struct {
	Kind           metadata.Kind
	TMDBID, TVDBID int
}

func (r ArtRef) name(wide bool) string {
	source, id := "tmdb", r.TMDBID
	if id == 0 {
		source, id = "tvdb", r.TVDBID
	}
	what := "poster"
	if wide {
		what = "backdrop"
	}
	return fmt.Sprintf("%s-%s-%d-%s", r.Kind, source, id, what)
}

type artCache struct {
	mu    sync.Mutex // never held while a site is asked
	found map[ArtRef]*artFound
	files map[string]*artFile
	slots chan struct{}
}

// artFound is where the pictures of a movie are, once done is closed.
type artFound struct {
	done         chan struct{}
	poster, wide string
	err          error
	until        time.Time
}

// artFile is a picture being downloaded, or one that could not be.
type artFile struct {
	done  chan struct{}
	img   []byte
	kind  string
	err   error
	until time.Time
}

// forget lets everything that was not found be looked for again.
func (c *artCache) forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.found, c.files = nil, nil
}

var errNoArt = errors.New("no picture found")

// Art returns the poster of a movie or show, or its wide picture.
func (m *Manager) Art(ctx context.Context, ref ArtRef, wide bool) (img []byte, kind string, err error) {
	if ref.Kind != metadata.KindMovie && ref.Kind != metadata.KindTV || ref.TMDBID <= 0 && (ref.TVDBID <= 0 || ref.Kind == metadata.KindMovie) {
		return nil, "", errNoArt
	}
	path := filepath.Join(m.Config().StateDir(), "art", ref.name(wide))
	old, oldKind, fresh := keptArt(path)
	if fresh {
		return old, oldKind, nil
	}
	f := m.artFile(ref, wide, path)
	select {
	case <-f.done:
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
	if f.err != nil && oldKind != "" {
		return old, oldKind, nil
	}
	return f.img, f.kind, f.err
}

// keptArt reads a picture from the state folder. The kind is "" when there is
// none, and one that is not fresh is to be downloaded again.
func keptArt(path string) (img []byte, kind string, fresh bool) {
	img, _ = os.ReadFile(path)
	if kind = pictureKind(img); kind == "" {
		return nil, "", false
	}
	st, err := os.Stat(path)
	return img, kind, err == nil && time.Since(st.ModTime()) < artAge
}

// artFile returns the download of a picture, a new one unless it is under way
// or failed a moment ago. It goes on when the page that asked leaves.
func (m *Manager) artFile(ref ArtRef, wide bool, path string) *artFile {
	c := &m.art
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.slots == nil {
		c.slots = make(chan struct{}, artAtOnce)
	}
	if c.files == nil {
		c.files = map[string]*artFile{}
	}
	if f := c.files[path]; f != nil && (f.until.IsZero() || time.Now().Before(f.until)) {
		return f
	}
	// It may have been saved since the caller looked.
	if img, kind, fresh := keptArt(path); fresh {
		f := &artFile{done: make(chan struct{}), img: img, kind: kind}
		close(f.done)
		return f
	}
	f := &artFile{done: make(chan struct{})}
	c.files[path] = f
	go func() {
		c.slots <- struct{}{}
		ctx, cancel := context.WithTimeout(context.Background(), artLimit)
		f.img, f.kind, f.err = m.downloadArt(ctx, ref, wide, path)
		cancel()
		<-c.slots
		c.mu.Lock()
		f.until = time.Now().Add(artRetry)
		if f.err == nil && c.files[path] == f {
			delete(c.files, path) // the next one is read from the folder
		}
		c.mu.Unlock()
		close(f.done)
	}()
	return f
}

func (m *Manager) downloadArt(ctx context.Context, ref ArtRef, wide bool, path string) ([]byte, string, error) {
	poster, back, err := m.findArt(ctx, ref)
	if err != nil {
		return nil, "", err
	}
	address, size := poster, "w500"
	if wide {
		address, size = back, "w1280"
	}
	if address = artURL(address, size); address == "" {
		return nil, "", errNoArt
	}
	img, kind, err := m.fetchPicture(ctx, address)
	if err != nil {
		return nil, "", err
	}
	if err := saveArt(path, img); err != nil {
		m.log.Warn("could not keep a picture", "file", path, "err", err)
	}
	return img, kind, nil
}

// findArt asks once for both pictures of a movie or show.
func (m *Manager) findArt(ctx context.Context, ref ArtRef) (poster, wide string, err error) {
	c := &m.art
	c.mu.Lock()
	if c.found == nil {
		c.found = map[ArtRef]*artFound{}
	}
	e := c.found[ref]
	if e == nil || !e.until.IsZero() && time.Now().After(e.until) {
		e = &artFound{done: make(chan struct{})}
		c.found[ref] = e
		c.mu.Unlock()
		e.poster, e.wide, e.err = m.lookupArt(ctx, ref)
		c.mu.Lock()
		e.until = time.Now().Add(artRetry)
		c.mu.Unlock()
		close(e.done)
		return e.poster, e.wide, e.err
	}
	c.mu.Unlock()
	select {
	case <-e.done:
		return e.poster, e.wide, e.err
	case <-ctx.Done():
		return "", "", ctx.Err()
	}
}

func (m *Manager) lookupArt(ctx context.Context, ref ArtRef) (poster, wide string, err error) {
	rt := m.rt.Load()
	cfg := rt.cfg.Metadata
	if cfg.TMDBAPIKey != "" && (cfg.Provider == "auto" || cfg.Provider == "tmdb") {
		t := metadata.NewTMDB(cfg.TMDBAPIKey, cfg.Language, cfg.Timeout.D())
		if m.deps.HTTPClient != nil {
			t.Client = m.deps.HTTPClient
		}
		poster, wide, err = t.Pictures(ctx, ref.Kind, ref.TMDBID, ref.TVDBID)
		if poster != "" && wide != "" {
			return poster, wide, nil
		}
	}
	client := rt.radarr
	if ref.Kind == metadata.KindTV {
		client = rt.sonarr
	}
	if client == nil {
		return poster, wide, err
	}
	p, w, arrErr := arrArt(ctx, client, ref)
	if poster == "" {
		poster = p
	}
	if wide == "" {
		wide = w
	}
	if poster == "" && wide == "" && err == nil {
		err = arrErr
	}
	if poster != "" || wide != "" {
		err = nil
	}
	return poster, wide, err
}

// arrArt gets the addresses from Radarr or Sonarr: from the library, else
// from what they can look up.
func arrArt(ctx context.Context, c *arr.Client, ref ArtRef) (poster, wide string, err error) {
	var it arr.Item
	var ok bool
	term := "tmdb:" + strconv.Itoa(ref.TMDBID)
	switch {
	case c.Kind == arr.Radarr:
		it, ok, err = c.InLibrary(ctx, arr.Item{TMDBID: ref.TMDBID})
	case ref.TVDBID > 0:
		term = "tvdb:" + strconv.Itoa(ref.TVDBID)
		it, ok, err = c.InLibrary(ctx, arr.Item{TVDBID: ref.TVDBID})
	default:
		it, ok, err = c.SeriesByTMDB(ctx, ref.TMDBID)
	}
	if err != nil {
		return "", "", err
	}
	if ok {
		if poster, wide = it.Pictures(); poster != "" && wide != "" {
			return poster, wide, nil
		}
	}
	list, err := c.Lookup(ctx, term)
	for _, x := range list {
		if ref.TMDBID > 0 && x.TMDBID == ref.TMDBID || ref.TVDBID > 0 && x.TVDBID == ref.TVDBID {
			p, w := x.Pictures()
			if poster == "" {
				poster = p
			}
			if wide == "" {
				wide = w
			}
			break
		}
	}
	return poster, wide, err
}

var tmdbSize = regexp.MustCompile(`^(https://image\.tmdb\.org/t/p/)\w+(/[\w.-]+)$`)

// artURL is the address of a picture in the size the page needs. TheTVDB has
// one size only.
func artURL(raw, size string) string {
	return tmdbSize.ReplaceAllString(pictureURL(raw), "${1}"+size+"${2}")
}

// saveArt keeps a picture, and drops the oldest when there are too many.
func saveArt(path string, img []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".new-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(img)
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return pruneArt(dir, artKept)
}

func pruneArt(dir string, keep int) error {
	list, err := os.ReadDir(dir)
	if err != nil || len(list) <= keep {
		return err
	}
	type file struct {
		name string
		at   time.Time
	}
	var files []file
	for _, e := range list {
		if st, err := e.Info(); err == nil {
			files = append(files, file{e.Name(), st.ModTime()})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].at.Before(files[j].at) })
	// A few more than needed, so that it is not done for every picture.
	for _, f := range files[:max(0, len(files)-keep*9/10)] {
		_ = os.Remove(filepath.Join(dir, f.name))
	}
	return nil
}
