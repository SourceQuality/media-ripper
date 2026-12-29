package pipeline

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/notify"
	"github.com/sourcequality/media-ripper/internal/selector"
)

// fakeApp is a Radarr or Sonarr with a small catalogue and a library on
// disk (its paths are this machine's: no path map). Imports copy or move
// the files into the movie's or series' folder; removing an entry leaves
// its files where they are.
type fakeApp struct {
	t       *testing.T
	sonarr  bool
	root    string
	catalog []map[string]any

	mu      sync.Mutex
	items   map[int]map[string]any
	next    int
	removed []string
	modes   []string
	// hold keeps imports going until letGo; down has it answer 503.
	// refuses has it leave out files with this in their name, and away stops
	// it from answering once it has imported.
	hold, down, away bool
	// endsAsked has the imports under way end just before it says what it is
	// working on.
	endsAsked bool
	refuses   string
	// spells is how it names its files in the file browser, when it does so
	// in another way than in its list.
	spells *strings.Replacer
	// gate, when set, has it look at a folder only once that is closed;
	// looks counts the times it was asked to.
	gate     chan struct{}
	looks    int
	commands []*fakeCommand
	ghosts   map[int][]map[string]any // files listed for an item that are not on disk
	// quality is that of library files, by path, and listed the size that the
	// app has on record where it is not the one on disk; ids stay with a path.
	quality map[string]string
	listed  map[string]int64
	ids     map[string]int
	lastID  int
	// editions are the ones it keeps, by file id; noEditions has it refuse
	// new ones, and format is its movie format.
	editions   map[int]string
	noEditions bool
	format     string
}

var fakeWeights = map[string]int{"DVD": 2, "Bluray-480p": 3, "WEBDL-1080p": 6, "Bluray-1080p": 8, "Remux-1080p": 9, "Bluray-1080p Remux": 9, "Remux-2160p": 15}

// list is what the app has for an item. The caller holds the lock.
func (a *fakeApp) list(id int) []map[string]any {
	it := a.items[id]
	if it == nil {
		return []map[string]any{}
	}
	files := filesUnder(it["path"].(string))
	for _, f := range files {
		p := f["path"].(string)
		if a.ids[p] == 0 {
			if a.ids == nil {
				a.ids = map[string]int{}
			}
			a.lastID++
			a.ids[p] = a.lastID
		}
		f["id"], f["edition"] = a.ids[p], a.editions[a.ids[p]]
		if size, ok := a.listed[p]; ok {
			f["size"] = size
		}
		if q := a.quality[p]; q != "" {
			f["quality"] = map[string]any{"quality": map[string]any{"name": q}}
		}
	}
	return append(files, a.ghosts[id]...)
}

var episodeCode = regexp.MustCompile(`S\d\dE(\d\d)(?:-E(\d\d))?`)

// episodesIn are the episodes that a file's name says it has.
func episodesIn(path string) (out []int) {
	if m := episodeCode.FindStringSubmatch(filepath.Base(path)); m != nil {
		first, _ := strconv.Atoi(m[1])
		last, _ := strconv.Atoi(m[2])
		for n := first; n <= max(first, last); n++ {
			out = append(out, n)
		}
	}
	return out
}

// inPlaceOf returns the files that the app would give up for one it imports:
// a movie's, or those of the same episode.
func (a *fakeApp) inPlaceOf(id int, path string) (out []map[string]any) {
	for _, f := range a.list(id) {
		theirs := episodesIn(f["path"].(string))
		if !a.sonarr || slices.ContainsFunc(episodesIn(path), func(n int) bool { return slices.Contains(theirs, n) }) {
			out = append(out, f)
		}
	}
	return out
}

// against is what the app has against a file of some quality.
func (a *fakeApp) against(id int, path, quality string) []any {
	for _, f := range a.inPlaceOf(id, path) {
		if have := a.quality[f["path"].(string)]; fakeWeights[quality] < fakeWeights[have] {
			return []any{map[string]any{"reason": "Not an upgrade for existing movie file. Existing quality: " + have + ". New Quality " + quality + "."}}
		}
	}
	return []any{}
}

type fakeCommand struct {
	id     int
	status string
	mode   string
	files  []fakeImport
}

type fakeImport struct {
	Path     string `json:"path"`
	MovieID  int    `json:"movieId"`
	SeriesID int    `json:"seriesId"`
	Quality  struct {
		Quality struct {
			Name string `json:"name"`
		} `json:"quality"`
	} `json:"quality"`
}

// answer is a command as the app describes it.
func (c *fakeCommand) answer() map[string]any {
	return map[string]any{"id": c.id, "name": "ManualImport", "status": c.status, "body": map[string]any{"files": c.files}}
}

// letGo finishes the imports under way and holds no more.
func (a *fakeApp) letGo() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.hold = false
	for _, c := range a.commands {
		if c.status == "started" {
			a.run(c)
		}
	}
}

func (a *fakeApp) set(fn func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	fn()
}

// started counts the imports asked for so far.
func (a *fakeApp) started() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.commands)
}

// waitStarted waits until n imports have been asked for.
func (a *fakeApp) waitStarted(t *testing.T, n int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if a.started() >= n {
			return
		}
	}
	t.Fatalf("%d imports started, want %d", a.started(), n)
}

// run copies or moves a command's files. The caller holds the lock.
func (a *fakeApp) run(c *fakeCommand) {
	c.status = "completed"
	a.down = a.down || a.away
	for _, f := range c.files {
		if a.refuses != "" && strings.Contains(f.Path, a.refuses) {
			continue
		}
		id := f.MovieID
		if a.sonarr {
			id = f.SeriesID
		}
		it := a.items[id]
		if it == nil {
			a.t.Errorf("import into unknown item %d", id)
			continue
		}
		dst := filepath.Join(it["path"].(string), filepath.Base(f.Path))
		if c.mode == "move" {
			if err := os.Rename(f.Path, dst); err != nil {
				a.t.Errorf("move: %v", err)
			}
			continue
		}
		data, err := os.ReadFile(f.Path)
		if err != nil {
			a.t.Errorf("copy: %v", err)
			continue
		}
		for _, old := range a.inPlaceOf(id, f.Path) {
			if q := a.quality[old["path"].(string)]; q != "" {
				_ = os.Remove(old["path"].(string)) // it is replaced
				delete(a.ids, old["path"].(string))
			}
		}
		_ = os.WriteFile(dst, data, 0o644)
		if a.quality == nil {
			a.quality = map[string]string{}
		}
		a.quality[dst] = f.Quality.Quality.Name
	}
}

func newFakeApp(t *testing.T, sonarr bool, root string, catalog ...map[string]any) (*fakeApp, string) {
	a := &fakeApp{t: t, sonarr: sonarr, root: root, catalog: catalog, items: map[int]map[string]any{}, next: 1}
	srv := httptest.NewServer(http.HandlerFunc(a.serve))
	t.Cleanup(srv.Close)
	return a, srv.URL
}

func movie(title string, year, tmdb int) map[string]any {
	return map[string]any{"title": title, "year": year, "tmdbId": tmdb}
}

func series(title string, year, tvdb int) map[string]any {
	return map[string]any{"title": title, "year": year, "tvdbId": tvdb}
}

func (a *fakeApp) res() (string, string) {
	if a.sonarr {
		return "series", "tvdbId"
	}
	return "movie", "tmdbId"
}

// item returns the library entry for an id from the catalogue, if added.
func (a *fakeApp) item(catID int) map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, key := a.res()
	for _, it := range a.items {
		if int(num(it[key])) == catID {
			return it
		}
	}
	return nil
}

// add puts a catalogue entry into the library, as if added by hand.
func (a *fakeApp) add(catID int, monitored bool) map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, key := a.res()
	for _, c := range a.catalog {
		if int(num(c[key])) == catID {
			return a.addLocked(c, monitored)
		}
	}
	a.t.Fatalf("no catalogue entry %d", catID)
	return nil
}

func (a *fakeApp) addLocked(c map[string]any, monitored bool) map[string]any {
	it := map[string]any{}
	for k, v := range c {
		it[k] = v
	}
	it["id"] = a.next
	a.next++
	it["monitored"] = monitored
	it["path"] = filepath.Join(a.root, fmt.Sprintf("%s (%d)", it["title"], int(num(it["year"]))))
	_ = os.MkdirAll(it["path"].(string), 0o755)
	a.items[int(num(it["id"]))] = it
	return it
}

func num(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	}
	return 0
}

func filesUnder(dir string) []map[string]any {
	out := []map[string]any{}
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			out = append(out, map[string]any{"id": len(out) + 1, "path": p, "size": info.Size()})
		}
		return nil
	})
	return out
}

// folderFor answers what the app sees in a folder.
func folderFor(w http.ResponseWriter, r *http.Request) {
	dir := r.URL.Query().Get("path")
	entries, err := os.ReadDir(dir)
	if err != nil {
		w.WriteHeader(404)
		return
	}
	out := map[string]any{"directories": []any{}, "files": []any{}}
	for _, e := range entries {
		if e.IsDir() {
			out["directories"] = append(out["directories"].([]any), map[string]any{"name": e.Name()})
		} else if info, err := e.Info(); err == nil {
			out["files"] = append(out["files"].([]any), map[string]any{"path": filepath.Join(dir, e.Name()), "size": info.Size()})
		}
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (a *fakeApp) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	res, key := a.res()
	q := r.URL.Query()
	write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	a.mu.Lock()
	down := a.down
	a.mu.Unlock()
	if down {
		w.WriteHeader(503)
		return
	}
	switch p := r.URL.Path; {
	case p == "/api/v3/"+res+"/lookup":
		term := strings.ToLower(q.Get("term"))
		var out []map[string]any
		for _, c := range a.catalog {
			if id, ok := strings.CutPrefix(term, "tmdb:"); ok && !a.sonarr {
				if strconv.Itoa(int(num(c[key]))) == id {
					out = append(out, c)
				}
				continue
			}
			if id, ok := strings.CutPrefix(term, "tvdb:"); ok && a.sonarr {
				if strconv.Itoa(int(num(c[key]))) == id {
					out = append(out, c)
				}
				continue
			}
			if strings.Contains(strings.ToLower(c["title"].(string)), strings.Fields(term + " x")[0]) {
				out = append(out, c)
			}
		}
		if out == nil {
			out = []map[string]any{}
		}
		write(out)
	case p == "/api/v3/"+res && r.Method == http.MethodGet:
		a.mu.Lock()
		out := []map[string]any{}
		for _, it := range a.items {
			if v := q.Get(key); v == "" || strconv.Itoa(int(num(it[key]))) == v {
				out = append(out, it)
			}
		}
		a.mu.Unlock()
		write(out)
	case p == "/api/v3/"+res && r.Method == http.MethodPost:
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		a.mu.Lock()
		it := a.addLocked(body, body["monitored"] == true)
		a.mu.Unlock()
		write(it)
	case strings.HasPrefix(p, "/api/v3/"+res+"/") && r.Method == http.MethodDelete:
		if q.Get("deleteFiles") != "false" {
			a.t.Errorf("remove without deleteFiles=false: %s", r.URL)
		}
		id, _ := strconv.Atoi(strings.TrimPrefix(p, "/api/v3/"+res+"/"))
		a.mu.Lock()
		if it := a.items[id]; it != nil {
			a.removed = append(a.removed, it["title"].(string))
		}
		delete(a.items, id)
		a.mu.Unlock()
		w.WriteHeader(200)
	case p == "/api/v3/qualityprofile":
		write([]map[string]any{{"id": 1, "name": "Any"}})
	case p == "/api/v3/qualitydefinition":
		var defs []map[string]any
		for name, weight := range fakeWeights {
			if a.sonarr && !strings.HasPrefix(name, "Remux") || !a.sonarr && !strings.HasSuffix(name, " Remux") {
				defs = append(defs, map[string]any{"quality": map[string]any{"id": weight, "name": name}, "weight": weight})
			}
		}
		write(defs)
	case p == "/api/v3/episode":
		var eps []map[string]any
		for n := 1; n <= 20; n++ {
			eps = append(eps, map[string]any{"id": 100 + n, "seasonNumber": 1, "episodeNumber": n, "title": fmt.Sprintf("Episode %d", n)})
		}
		id, _ := strconv.Atoi(q.Get("seriesId"))
		a.mu.Lock()
		for _, f := range a.list(id) {
			for n, ep := range eps {
				if slices.Contains(episodesIn(f["path"].(string)), n+1) {
					ep["episodeFileId"] = f["id"]
				}
			}
		}
		a.mu.Unlock()
		write(eps)
	case p == "/api/v3/system/status":
		write(map[string]any{"appName": "Radarr", "version": "7.1.2"})
	case p == "/api/v3/rootfolder":
		write([]map[string]any{})
	case p == "/api/v3/config/naming":
		a.mu.Lock()
		format := a.format
		a.mu.Unlock()
		write(map[string]any{"renameMovies": true, "standardMovieFormat": cmp.Or(format, "{Movie Title} ({Release Year}) {edition-{Edition Tags}}")})
	case strings.HasPrefix(p, "/api/v3/moviefile/"):
		id, _ := strconv.Atoi(strings.TrimPrefix(p, "/api/v3/moviefile/"))
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		a.mu.Lock()
		defer a.mu.Unlock()
		if r.Method == http.MethodPut && a.noEditions {
			w.WriteHeader(400)
			return
		}
		if r.Method == http.MethodPut {
			if a.editions == nil {
				a.editions = map[int]string{}
			}
			a.editions[id], _ = body["edition"].(string)
		}
		write(map[string]any{"id": id, "edition": a.editions[id], "size": 1})
	case p == "/api/v3/moviefile" || p == "/api/v3/episodefile":
		idq := q.Get("movieId")
		if a.sonarr {
			idq = q.Get("seriesId")
		}
		id, _ := strconv.Atoi(idq)
		a.mu.Lock()
		out := a.list(id)
		a.mu.Unlock()
		write(out)
	case p == "/api/v3/filesystem" && a.spells != nil:
		answer := httptest.NewRecorder()
		folderFor(answer, r)
		_, _ = a.spells.WriteString(w, answer.Body.String())
	case p == "/api/v3/filesystem":
		folderFor(w, r)
	case p == "/api/v3/manualimport" && r.Method == http.MethodPost:
		var files []fakeImport
		_ = json.NewDecoder(r.Body).Decode(&files)
		items := []map[string]any{}
		a.mu.Lock()
		for _, f := range files {
			items = append(items, map[string]any{"path": f.Path, "rejections": a.against(max(f.MovieID, f.SeriesID), f.Path, f.Quality.Quality.Name)})
		}
		a.mu.Unlock()
		write(items)
	case p == "/api/v3/manualimport":
		a.mu.Lock()
		gate := a.gate
		a.looks++
		a.mu.Unlock()
		if gate != nil {
			<-gate
		}
		var items []map[string]any
		target, _ := strconv.Atoi(q.Get("movieId"))
		for _, f := range filesUnder(q.Get("folder")) {
			it := map[string]any{"path": f["path"], "size": f["size"], "quality": map[string]any{}, "rejections": []any{}}
			id := target
			a.mu.Lock()
			for iid, li := range a.items {
				if (id == 0 || iid < id && target == 0) && (strings.Contains(f["path"].(string), li["title"].(string)) || len(a.items) == 1) {
					id = iid
				}
			}
			against, taken := a.against(id, f["path"].(string), "WEBDL-1080p"), a.inPlaceOf(id, f["path"].(string))
			a.mu.Unlock()
			if len(against) > 0 {
				it["rejections"] = against
			}
			switch {
			case id == 0:
				it["rejections"] = []any{map[string]any{"reason": "Unknown"}}
			case a.sonarr:
				eps := []any{}
				for _, n := range episodesIn(f["path"].(string)) {
					ep := map[string]any{"id": 100 + n, "seasonNumber": 1, "episodeNumber": n}
					for _, have := range taken {
						if slices.Contains(episodesIn(have["path"].(string)), n) {
							ep["episodeFileId"] = have["id"]
						}
					}
					eps = append(eps, ep)
				}
				if len(eps) == 0 {
					eps = []any{map[string]any{"id": 101, "seasonNumber": 1, "episodeNumber": 1}}
				}
				it["series"], it["seasonNumber"], it["episodes"] = map[string]any{"id": id}, 1, eps
			default:
				it["movie"] = map[string]any{"id": id}
			}
			items = append(items, it)
		}
		write(items)
	case p == "/api/v3/command" && r.Method == http.MethodPost:
		var body struct {
			Name       string       `json:"name"`
			ImportMode string       `json:"importMode"`
			Files      []fakeImport `json:"files"`
		}
		data, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(data, &body)
		if body.Name == "RenameFiles" {
			a.rename(data)
			write(map[string]any{"id": 9999, "name": body.Name, "status": "queued"})
			return
		}
		a.mu.Lock()
		a.modes = append(a.modes, body.ImportMode)
		c := &fakeCommand{id: len(a.commands) + 1, status: "started", mode: body.ImportMode, files: body.Files}
		a.commands = append(a.commands, c)
		if !a.hold {
			a.run(c)
		}
		out := c.answer()
		a.mu.Unlock()
		write(out)
	case p == "/api/v3/command":
		if a.endsAsked {
			for _, c := range a.commands {
				if c.status == "started" {
					a.run(c)
				}
			}
		}
		out := []map[string]any{}
		a.mu.Lock()
		for _, c := range a.commands {
			out = append(out, c.answer())
		}
		a.mu.Unlock()
		write(out)
	case strings.HasPrefix(p, "/api/v3/command/"):
		id, _ := strconv.Atoi(strings.TrimPrefix(p, "/api/v3/command/"))
		a.mu.Lock()
		out := a.commands[id-1].answer()
		a.mu.Unlock()
		write(out)
	default:
		w.WriteHeader(404)
	}
}

// rename names files by their edition, as a RenameFiles command does.
func (a *fakeApp) rename(command []byte) {
	var body struct {
		MovieID int   `json:"movieId"`
		Files   []int `json:"files"`
	}
	_ = json.Unmarshal(command, &body)
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, f := range a.list(body.MovieID) {
		id, old := f["id"].(int), f["path"].(string)
		if !slices.Contains(body.Files, id) {
			continue
		}
		name := filepath.Base(filepath.Dir(old))
		if a.editions[id] != "" {
			name += " {edition-" + a.editions[id] + "}"
		}
		now := filepath.Join(filepath.Dir(old), name+".mkv")
		if err := os.Rename(old, now); err != nil {
			a.t.Errorf("rename: %v", err)
		}
		if now != old {
			a.ids[now], a.quality[now] = id, a.quality[old]
			delete(a.ids, old)
			delete(a.quality, old)
		}
	}
}

func (a *fakeApp) removedTitles() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.removed...)
}

// titleEnv has a Radarr and a Sonarr, both knowing a few titles.
func titleEnv(t *testing.T, info string, provider metadata.Provider) (*env, *fakeApp, *fakeApp) {
	e := setup(t, info, provider)
	radarr, rURL := newFakeApp(t, false, filepath.Join(e.out, "radarr"),
		movie("Friends Movie", 2001, 500), movie("Wrong Movie", 2000, 1), movie("Right Movie", 2001, 2))
	sonarr, sURL := newFakeApp(t, true, filepath.Join(e.out, "sonarr"), series("Friends", 1994, 79168))
	e.cfg.Arr.Radarr = config.ArrApp{Enabled: true, URL: rURL, APIKey: "k", RootFolder: radarr.root, AddMissing: true, ImportMode: "move"}
	e.cfg.Arr.Sonarr = config.ArrApp{Enabled: true, URL: sURL, APIKey: "k", RootFolder: sonarr.root, AddMissing: true, ImportMode: "move"}
	e.cfg.Arr.ImportPolicy = PolicyAlways
	e.m.SetConfig(e.cfg)
	return e, radarr, sonarr
}

func friendsTV() *metadata.Identity {
	return &metadata.Identity{Kind: metadata.KindTV, Title: "Friends", Year: 1994, TVDBID: 79168, EpisodeRuntime: 22 * time.Minute, Confidence: 1, Source: "test"}
}

func friendsMovie(runtime time.Duration) *metadata.Identity {
	return &metadata.Identity{Kind: metadata.KindMovie, Title: "Friends Movie", Year: 2001, TMDBID: 500, Runtime: runtime, Confidence: 1, Source: "test"}
}

var toMovie = ReviewEdit{Kind: metadata.KindMovie, Title: "Friends Movie", Year: 2001, TMDBID: 500}
var toTV = ReviewEdit{Kind: metadata.KindTV, Title: "Friends", Year: 1994, TVDBID: 79168, Season: 1}

// waitHistory waits for a history record that ok accepts.
func (e *env) waitHistory(t *testing.T, ok func(Job) bool) Job {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		h, _ := e.st.History(0)
		for _, raw := range h {
			var j Job
			if json.Unmarshal(raw, &j) == nil && ok(j) {
				return j
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("no such job in the history")
	return Job{}
}

// waitRipping waits until a job is ripping its titles.
func (e *env) waitRipping(t *testing.T) Job {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, d := range e.m.Snapshot().Drives {
			if j := d.Job; j != nil && j.Stage == StageRipping && j.Selection != nil {
				return *j
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no job started ripping")
	return Job{}
}

func held(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	for _, f := range filesUnder(dir) {
		out = append(out, filepath.Base(f["path"].(string)))
	}
	return out
}

func isMovieDone(j Job) bool {
	return j.Stage == StageDone && j.Identity != nil && j.Identity.Kind == metadata.KindMovie && j.Identity.Source == sourceManual
}

func isTVDone(j Job) bool {
	return j.Stage == StageDone && j.Identity != nil && j.Identity.Kind == metadata.KindTV && j.Identity.Source == sourceManual
}

func (e *env) assertMatch(t *testing.T, fp string, kind metadata.Kind, rerip bool) {
	t.Helper()
	dm, ok := e.st.DiscMatch(fp)
	if !ok || dm.Kind != string(kind) || dm.Rerip != rerip {
		t.Fatalf("remembered match = %+v (ok %v), want %s rerip=%v", dm, ok, kind, rerip)
	}
}

// Running, TV → movie: the feature was not among the episodes being
// ripped, and the disc is still in, so it is ripped again as the movie.
func TestCorrectRunningTVToMovieRipsAgain(t *testing.T) {
	e, radarr, _ := titleEnv(t, tvInfo, fakeProvider{friendsTV()})
	t.Setenv("FAKE_SLOW", "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	e.drv.insert("fp-friends", "FRIENDS_S1_D1")
	j := e.waitRipping(t)
	if j.Identity.Kind != metadata.KindTV {
		t.Fatalf("identified as %s", j.Identity.Kind)
	}
	_, msg, err := e.m.CorrectTitle(ctx, j.ID, toMovie)
	if err != nil || !strings.HasPrefix(msg, "Changed to Friends Movie (2001). Ripping") {
		t.Fatalf("correct: %q %v", msg, err)
	}
	done := e.waitHistory(t, isMovieDone)
	if len(done.Selection.Picks) != 1 || done.Selection.Picks[0].Title.ID != 0 {
		t.Fatalf("movie picks = %+v", done.Selection.Picks)
	}
	if it := radarr.item(500); it == nil || len(held(t, it["path"].(string))) != 1 {
		t.Fatalf("radarr holds %v", it)
	}
	e.assertMatch(t, "fp-friends", metadata.KindMovie, false)
}

// Running, movie → TV: the episodes were not ripped; ripped again as TV.
func TestCorrectRunningMovieToTVRipsAgain(t *testing.T) {
	e, _, sonarr := titleEnv(t, tvInfo, fakeProvider{friendsMovie(0)})
	t.Setenv("FAKE_SLOW", "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	e.drv.insert("fp-friends", "FRIENDS_S1_D1")
	j := e.waitRipping(t)
	if j.Identity.Kind != metadata.KindMovie {
		t.Fatalf("identified as %s", j.Identity.Kind)
	}
	if _, msg, err := e.m.CorrectTitle(ctx, j.ID, toTV); err != nil || !strings.HasPrefix(msg, "Changed to Friends S01. Ripping") {
		t.Fatalf("correct: %q %v", msg, err)
	}
	done := e.waitHistory(t, isTVDone)
	var eps []int
	for _, p := range done.Selection.Picks {
		eps = append(eps, p.Episode)
	}
	if fmt.Sprint(eps) != "[1 2]" {
		t.Fatalf("episodes = %v", eps)
	}
	if it := sonarr.item(79168); it == nil || len(held(t, it["path"].(string))) != 2 {
		t.Fatalf("sonarr holds %v", it)
	}
	e.assertMatch(t, "fp-friends", metadata.KindTV, false)
}

// Running, same kind: the correction waits and the import goes to the
// right movie; the files are renamed once, before it.
func TestCorrectRunningMovieWaitsForCopy(t *testing.T) {
	wrong := &metadata.Identity{Kind: metadata.KindMovie, Title: "Wrong Movie", Year: 2000, TMDBID: 1, Runtime: 136 * time.Minute, Confidence: 1, Source: "test"}
	e, radarr, _ := titleEnv(t, movieInfo, fakeProvider{wrong})
	t.Setenv("FAKE_SLOW", "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	j := e.waitRipping(t)
	_, msg, err := e.m.CorrectTitle(ctx, j.ID, ReviewEdit{Kind: metadata.KindMovie, Title: "Right Movie", Year: 2001, TMDBID: 2})
	if err != nil || !strings.HasPrefix(msg, "Will be imported as Right Movie (2001)") {
		t.Fatalf("correct: %q %v", msg, err)
	}
	if s, _ := e.m.Job(j.ID); s.PendingTitle != "Right Movie (2001)" {
		t.Fatalf("pending = %q", s.PendingTitle)
	}
	done := e.waitHistory(t, func(j Job) bool { return j.Stage == StageDone })
	if done.Identity.TMDBID != 2 || done.PendingTitle != "" {
		t.Fatalf("done as %+v", done.Identity)
	}
	if radarr.item(1) != nil {
		t.Fatal("the wrong movie was added to Radarr")
	}
	if it := radarr.item(2); it == nil || len(held(t, it["path"].(string))) != 1 {
		t.Fatalf("right movie holds %v", it)
	}
	e.assertMatch(t, "fp-matrix", metadata.KindMovie, false)
}

// Review, TV → movie: the feature was not ripped; it is remembered and the
// disc ripped as the movie when it goes back in, though ripped before.
func TestCorrectReviewTVToMovie(t *testing.T) {
	e, radarr, _ := titleEnv(t, tvInfo, fakeProvider{friendsTV()})
	e.cfg.Arr.ImportPolicy = PolicyConfident
	e.m.SetConfig(e.cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	e.drv.insert("fp-friends", "FRIENDS_S1_D1")
	j := e.waitDone(t)
	if j.Stage != StageReview {
		t.Fatalf("stage = %s", j.Stage)
	}
	_, msg, err := e.m.CorrectTitle(ctx, j.ID, toMovie)
	if err != nil || !strings.Contains(msg, "Reinsert the disc") {
		t.Fatalf("correct: %q %v", msg, err)
	}
	if len(e.m.Reviews()) != 0 {
		t.Fatal("still held for review")
	}
	e.assertMatch(t, "fp-friends", metadata.KindMovie, true)
	e.drv.insert("fp-friends", "FRIENDS_S1_D1")
	e.waitHistory(t, isMovieDone)
	if it := radarr.item(500); it == nil || len(held(t, it["path"].(string))) != 1 {
		t.Fatalf("radarr holds %v", it)
	}
	e.assertMatch(t, "fp-friends", metadata.KindMovie, false)
}

// Review, movie → TV: the episodes were not ripped; the same.
func TestCorrectReviewMovieToTV(t *testing.T) {
	e, _, sonarr := titleEnv(t, tvInfo, fakeProvider{friendsMovie(30 * time.Minute)}) // runtime off: held
	e.cfg.Arr.ImportPolicy = PolicyConfident
	e.m.SetConfig(e.cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	e.drv.insert("fp-friends", "FRIENDS_S1_D1")
	j := e.waitDone(t)
	if j.Stage != StageReview {
		t.Fatalf("stage = %s", j.Stage)
	}
	if _, msg, err := e.m.CorrectTitle(ctx, j.ID, toTV); err != nil || !strings.Contains(msg, "Reinsert the disc") {
		t.Fatalf("correct: %q %v", msg, err)
	}
	e.assertMatch(t, "fp-friends", metadata.KindTV, true)
	e.drv.insert("fp-friends", "FRIENDS_S1_D1")
	e.waitHistory(t, isTVDone)
	if it := sonarr.item(79168); it == nil || len(held(t, it["path"].(string))) != 2 {
		t.Fatalf("sonarr holds %v", it)
	}
}

// Review, kind kept but the titles already there: approved as corrected.
func TestCorrectReviewWithTitlesAtHand(t *testing.T) {
	e, _, sonarr := titleEnv(t, tvInfo, fakeProvider{&metadata.Identity{Kind: metadata.KindTV, Title: "Friends", Year: 1994, EpisodeRuntime: 22 * time.Minute, Confidence: 0.5, Source: "test"}})
	e.cfg.Arr.ImportPolicy = PolicyConfident
	e.m.SetConfig(e.cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	e.drv.insert("fp-friends", "FRIENDS_S1_D1")
	j := e.waitDone(t)
	if j.Stage != StageReview {
		t.Fatalf("stage = %s", j.Stage)
	}
	got := e.m.DiscordAction(ctx, "mr:titlepick:"+j.ID+":1", "tv:79168")
	if !strings.HasPrefix(got, "✏️ Imported as Friends S01") {
		t.Fatalf("discord pick: %q", got)
	}
	if it := sonarr.item(79168); it == nil || len(held(t, it["path"].(string))) != 2 {
		t.Fatalf("sonarr holds %v", it)
	}
}

// Done and unidentified (LOGICAL_VOLUME_ID): named a movie, the longest
// title it kept is the feature and goes to Radarr. Named a TV show, the
// episodes were not ripped, so it waits for the disc.
func TestCorrectDoneUnidentified(t *testing.T) {
	e, radarr, _ := titleEnv(t, tvInfo, metadata.NoneProvider{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	e.drv.insert("fp-unknown", "LOGICAL_VOLUME_ID")
	j := e.waitDone(t)
	e.waitHistory(t, func(h Job) bool { return h.ID == j.ID })
	if j.Stage != StageDone || j.Identity.Identified() {
		t.Fatalf("stage %s identity %+v", j.Stage, j.Identity)
	}
	if _, msg, err := e.m.CorrectTitle(ctx, j.ID, toTV); err != nil || !strings.Contains(msg, "Reinsert the disc") {
		t.Fatalf("to TV: %q %v", msg, err)
	}
	e.assertMatch(t, "fp-unknown", metadata.KindTV, true)
	done, msg, err := e.m.CorrectTitle(ctx, j.ID, toMovie)
	if err != nil || msg != "Imported as Friends Movie (2001)" {
		t.Fatalf("to movie: %q %v", msg, err)
	}
	if done.Identity.Kind != metadata.KindMovie {
		t.Fatalf("identity %+v", done.Identity)
	}
	if it := radarr.item(500); it == nil || len(held(t, it["path"].(string))) != 1 {
		t.Fatalf("radarr holds %v", it)
	}
	e.assertMatch(t, "fp-unknown", metadata.KindMovie, false)
}

// Done and imported as TV, really a movie: Sonarr's series, made by
// media-ripper for this disc, is taken out (its files stay) and the disc is
// ripped again as the movie.
func TestCorrectDoneImportedTVToMovie(t *testing.T) {
	e, radarr, sonarr := titleEnv(t, tvInfo, fakeProvider{friendsTV()})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	e.drv.insert("fp-friends", "FRIENDS_S1_D1")
	j := e.waitDone(t)
	e.waitHistory(t, func(h Job) bool { return h.ID == j.ID })
	files := held(t, sonarr.item(79168)["path"].(string))
	if len(files) != 2 {
		t.Fatalf("sonarr holds %v", files)
	}
	_, msg, err := e.m.CorrectTitle(ctx, j.ID, toMovie)
	if err != nil || !strings.Contains(msg, "Friends removed from Sonarr, files kept") {
		t.Fatalf("correct: %q %v", msg, err)
	}
	if got := sonarr.removedTitles(); len(got) != 1 {
		t.Fatalf("removed %v", got)
	}
	if left := filesUnder(filepath.Join(sonarr.root, "Friends (1994)")); len(left) != 2 {
		t.Fatalf("the series' files went: %v", left)
	}
	e.drv.insert("fp-friends", "FRIENDS_S1_D1")
	e.waitHistory(t, isMovieDone)
	if it := radarr.item(500); it == nil || len(held(t, it["path"].(string))) != 1 {
		t.Fatalf("radarr holds %v", it)
	}
}

// A series that is not only this disc's is left alone.
func TestCorrectDoneImportedLeavesSomeoneElsesSeries(t *testing.T) {
	e, _, sonarr := titleEnv(t, tvInfo, fakeProvider{friendsTV()})
	sonarr.add(79168, true) // the person's own, monitored
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	e.drv.insert("fp-friends", "FRIENDS_S1_D1")
	j := e.waitDone(t)
	e.waitHistory(t, func(h Job) bool { return h.ID == j.ID })
	_, msg, err := e.m.CorrectTitle(ctx, j.ID, toMovie)
	if err != nil || !strings.Contains(msg, "kept in Sonarr (monitored)") {
		t.Fatalf("correct: %q %v", msg, err)
	}
	if got := sonarr.removedTitles(); len(got) != 0 {
		t.Fatalf("removed %v", got)
	}
}

// Done and imported as a movie, really TV: the same the other way.
func TestCorrectDoneImportedMovieToTV(t *testing.T) {
	e, radarr, _ := titleEnv(t, tvInfo, fakeProvider{friendsMovie(0)})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	e.drv.insert("fp-friends", "FRIENDS_S1_D1")
	j := e.waitDone(t)
	e.waitHistory(t, func(h Job) bool { return h.ID == j.ID })
	if it := radarr.item(500); it == nil || len(held(t, it["path"].(string))) != 1 {
		t.Fatalf("radarr holds %v", it)
	}
	_, msg, err := e.m.CorrectTitle(ctx, j.ID, toTV)
	if err != nil || !strings.Contains(msg, "Friends Movie removed from Radarr") {
		t.Fatalf("correct: %q %v", msg, err)
	}
	e.assertMatch(t, "fp-friends", metadata.KindTV, true)
	e.drv.insert("fp-friends", "FRIENDS_S1_D1")
	e.waitHistory(t, isTVDone)
}

// Done and imported as the wrong movie: Radarr moves the file to the right
// one, and the wrong entry, which media-ripper made, goes.
func TestCorrectDoneImportedMovieMoves(t *testing.T) {
	wrong := &metadata.Identity{Kind: metadata.KindMovie, Title: "Wrong Movie", Year: 2000, TMDBID: 1, Runtime: 136 * time.Minute, Confidence: 1, Source: "test"}
	e, radarr, _ := titleEnv(t, movieInfo, fakeProvider{wrong})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	j := e.waitDone(t)
	e.waitHistory(t, func(h Job) bool { return h.ID == j.ID })
	if it := radarr.item(1); it == nil || len(held(t, it["path"].(string))) != 1 {
		t.Fatalf("wrong movie holds %v", it)
	}
	done, msg, err := e.m.CorrectTitle(ctx, j.ID, ReviewEdit{Kind: metadata.KindMovie, Title: "Right Movie", Year: 2001, TMDBID: 2})
	if err != nil || msg != "Moved to Right Movie (2001) in Radarr" {
		t.Fatalf("correct: %q %v", msg, err)
	}
	if radarr.item(1) != nil {
		t.Fatal("the wrong movie is still in Radarr")
	}
	if it := radarr.item(2); it == nil || len(held(t, it["path"].(string))) != 1 {
		t.Fatalf("right movie holds %v", it)
	}
	if left := filesUnder(filepath.Join(radarr.root, "Wrong Movie (2000)")); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
	if done.Identity.TMDBID != 2 {
		t.Fatalf("identity %+v", done.Identity)
	}
	if last := e.waitHistory(t, func(h Job) bool { return h.ID == j.ID && h.Identity.TMDBID == 2 }); last.Stage != StageDone {
		t.Fatalf("history %+v", last)
	}
	e.assertMatch(t, "fp-matrix", metadata.KindMovie, false)
}

// Moving a movie in Radarr can take hours, and nobody may be waiting any more
// when it goes wrong. The record says so, and people are told.
func TestCorrectDoneImportedMovieMoveFails(t *testing.T) {
	e, radarr := twoFilms(t)
	hook := &fakeForum{}
	srv := httptest.NewServer(hook)
	t.Cleanup(srv.Close)
	e.run(t)
	e.insert(t, "fp-a", "WRONG_MOVIE")
	j := e.waitHistory(t, titleIs("Wrong Movie"))
	e.m.deps.Notifier = &notify.Notifier{WebhookURL: srv.URL}
	e.set(t)
	right := ReviewEdit{Kind: metadata.KindMovie, Title: "Right Movie", Year: 2001, TMDBID: 2}
	correct := func(ctx context.Context, meanwhile func()) (string, error) {
		n := radarr.started()
		radarr.set(func() { radarr.hold = true })
		go func() { radarr.waitStarted(t, n+1); meanwhile() }()
		_, msg, err := e.m.CorrectTitle(ctx, j.ID, right)
		return msg, err
	}
	check := func(err error, want string, inRadarr bool, notices int) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v", err)
		}
		got, _ := e.m.Record(j.ID)
		if !titleIs("Wrong Movie")(got) || len(got.Warnings) != 1 || got.Warnings[0] != "radarr: "+err.Error() {
			t.Fatalf("record: %s %+v %v", got.Stage, got.Identity, got.Warnings)
		}
		if (radarr.item(1) != nil) != inRadarr {
			t.Fatalf("the old movie in Radarr: %v", radarr.item(1))
		}
		if _, told := hook.seen(); len(told) != notices || told[notices-1].Error != got.Warnings[0] {
			t.Fatalf("told = %+v", told)
		}
	}
	fail := func() { radarr.set(func() { radarr.commands[len(radarr.commands)-1].status = "failed" }) }

	_, err := correct(context.Background(), fail)
	check(err, "Wrong Movie was restored", true, 1)
	_, err = correct(context.Background(), fail) // the new text replaces the old one
	check(err, "Wrong Movie was restored", true, 2)
	msg, err := correct(context.Background(), radarr.letGo)
	if got, _ := e.m.Record(j.ID); err != nil || msg != "Moved to Right Movie (2001) in Radarr" || len(got.Warnings) != 0 || !titleIs("Right Movie")(got) {
		t.Fatalf("%q %v: %+v", msg, err, got.Warnings)
	}

	// The service stops meanwhile: Radarr goes on with it.
	e.insert(t, "fp-b", "WRONG_MOVIE")
	j = e.waitHistory(t, titleIs("Wrong Movie"))
	right = ReviewEdit{Kind: metadata.KindMovie, Title: "Third Movie", Year: 2002, TMDBID: 3}
	ctx, cancel := context.WithCancel(context.Background())
	_, before := hook.seen()
	_, err = correct(ctx, cancel)
	check(err, "was interrupted. File is in ", false, len(before)+1)
	radarr.letGo()
}

// A wrong movie that is the person's own (monitored) is not touched.
func TestCorrectDoneImportedMovieLeavesMonitored(t *testing.T) {
	wrong := &metadata.Identity{Kind: metadata.KindMovie, Title: "Wrong Movie", Year: 2000, TMDBID: 1, Runtime: 136 * time.Minute, Confidence: 1, Source: "test"}
	e, radarr, _ := titleEnv(t, movieInfo, fakeProvider{wrong})
	radarr.add(1, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	e.drv.insert("fp-matrix", "THE_MATRIX")
	j := e.waitDone(t)
	e.waitHistory(t, func(h Job) bool { return h.ID == j.ID })
	_, _, err := e.m.CorrectTitle(ctx, j.ID, ReviewEdit{Kind: metadata.KindMovie, Title: "Right Movie", Year: 2001, TMDBID: 2})
	if err == nil || !strings.Contains(err.Error(), "monitored") {
		t.Fatalf("err = %v", err)
	}
	if radarr.item(1) == nil || radarr.item(2) != nil {
		t.Fatal("Radarr was changed")
	}
}

// Running with the disc already out, kind switched to titles this rip does
// not take: saved, this copy is not imported, and the disc is asked for.
// The job has no saved scan: its titles are rebuilt from the summaries.
func TestCorrectRunningDiscOutSwitchesKind(t *testing.T) {
	for _, tc := range []struct {
		name  string
		from  *metadata.Identity
		picks []int
		to    ReviewEdit
		kind  metadata.Kind
	}{
		{"tv to movie", friendsTV(), []int{1, 2}, toMovie, metadata.KindMovie},
		{"movie to tv", friendsMovie(0), []int{0}, toTV, metadata.KindTV},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _, _ := titleEnv(t, tvInfo, fakeProvider{tc.from})
			dir := t.TempDir()
			titles := map[int]time.Duration{0: 88 * time.Minute, 1: 22*time.Minute + 10*time.Second, 2: 21*time.Minute + 50*time.Second, 3: 3 * time.Minute}
			job := &Job{mu: &sync.Mutex{}, rt: e.m.rt.Load(), ID: "j-" + strings.ReplaceAll(tc.name, " ", "-"), Fingerprint: "fp-out", Stage: StageDelivering, Ejected: true, Identity: tc.from, DiscType: "DVD disc"}
			for id := 0; id <= 3; id++ {
				job.Titles = append(job.Titles, TitleSummary{ID: id, Duration: titles[id], SizeBytes: 100000})
			}
			sel := &selector.Selection{Kind: tc.from.Kind}
			for i, id := range tc.picks {
				p := selector.Pick{Title: &makemkv.Title{ID: id, Duration: titles[id]}, Reason: "test"}
				if tc.from.Kind == metadata.KindTV {
					p.Season, p.Episode = 1, i+1
				}
				sel.Picks = append(sel.Picks, p)
				f := filepath.Join(dir, fmt.Sprintf("t%d.mkv", id))
				if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
				job.Outputs = append(job.Outputs, Output{Path: f, Size: 1, TitleID: id})
			}
			job.Selection = sel
			e.m.remember(job)
			_, msg, err := e.m.CorrectTitle(context.Background(), job.ID, tc.to)
			if err != nil || !strings.Contains(msg, "Reinsert the disc after copying") {
				t.Fatalf("correct: %q %v", msg, err)
			}
			if e.m.applyTitleChange(job) {
				t.Fatal("imported anyway")
			}
			s := job.Snapshot()
			if len(s.Warnings) != 1 || !strings.HasPrefix(s.Warnings[0], "not imported") || s.Identity.Kind != tc.from.Kind {
				t.Fatalf("warnings %v identity %+v", s.Warnings, s.Identity)
			}
			e.assertMatch(t, "fp-out", tc.kind, true)
			e.m.reripDone(job)
			e.assertMatch(t, "fp-out", tc.kind, true) // still wanted: this run did not rip it
		})
	}
}

// The Discord flow: a form for the kind, a menu from that app's search
// labelled with the kind, and the pick applied.
func TestDiscordTitleFlow(t *testing.T) {
	e, radarr, _ := titleEnv(t, tvInfo, metadata.NoneProvider{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	e.drv.insert("fp-unknown", "LOGICAL_VOLUME_ID")
	j := e.waitDone(t)
	e.waitHistory(t, func(h Job) bool { return h.ID == j.ID })

	md := e.m.DiscordModal("mr:title:movie:" + j.ID)
	if md == nil || md.CustomID != "mr:titlesearch:movie:"+j.ID || len(md.Inputs) != 1 || md.Inputs[0].Value == "" {
		t.Fatalf("movie form = %+v", md)
	}
	if tv := e.m.DiscordModal("mr:title:tv:" + j.ID); tv == nil || len(tv.Inputs) != 2 || tv.Inputs[1].ID != "season" {
		t.Fatalf("tv form = %+v", tv)
	}
	menu := e.m.DiscordSearch(ctx, md.CustomID, map[string]string{"q": "friends"})
	if menu.CustomID != "mr:titlepick:"+j.ID+":0" || len(menu.Options) != 1 || menu.Options[0].Label != "Movie · Friends Movie (2001)" || menu.Options[0].Value != "movie:500" {
		t.Fatalf("movie menu = %+v", menu)
	}
	tvMenu := e.m.DiscordSearch(ctx, "mr:titlesearch:tv:"+j.ID, map[string]string{"q": "friends", "season": "1"})
	if len(tvMenu.Options) != 1 || tvMenu.Options[0].Label != "TV · Friends (1994)" || tvMenu.CustomID != "mr:titlepick:"+j.ID+":1" {
		t.Fatalf("tv menu = %+v", tvMenu)
	}
	if got := e.m.DiscordAction(ctx, menu.CustomID, "movie:500"); got != "✏️ Imported as Friends Movie (2001)" {
		t.Fatalf("pick: %q", got)
	}
	if it := radarr.item(500); it == nil || len(held(t, it["path"].(string))) != 1 {
		t.Fatalf("radarr holds %v", it)
	}
	// Nothing to correct on a failed disc: no form, and the button says why.
	if e.m.DiscordModal("mr:title:movie:nope") != nil {
		t.Fatal("form for an unknown job")
	}
	if got := e.m.DiscordAction(ctx, "mr:title:movie:nope"); got != "Disc not found" {
		t.Fatalf("unknown: %q", got)
	}
}

// One search asks both apps, the exact title first, and an app that fails
// does not hide what the other found.
func TestLookupAll(t *testing.T) {
	e, _, _ := titleEnv(t, tvInfo, metadata.NoneProvider{})
	ctx := context.Background()
	got, why, err := e.m.LookupAll(ctx, "Friends")
	if err != nil || len(why) != 0 || len(got) < 2 || got[0].Title != "Friends" || got[0].Kind != metadata.KindTV || got[1].Kind != metadata.KindMovie {
		t.Fatalf("both: %+v %v %v", got, why, err)
	}
	e.cfg.Arr.Sonarr.URL = "http://127.0.0.1:1"
	e.m.SetConfig(e.cfg)
	got, why, err = e.m.LookupAll(ctx, "Friends")
	if err != nil || len(why) != 1 || !strings.HasPrefix(why[0], "Sonarr unavailable") || len(got) == 0 {
		t.Fatalf("sonarr down: %+v %v %v", got, why, err)
	}
	e.cfg.Arr.Radarr.Enabled, e.cfg.Arr.Sonarr.Enabled = false, false
	e.m.SetConfig(e.cfg)
	if _, _, err = e.m.LookupAll(ctx, "Friends"); err == nil {
		t.Fatal("a search without an app")
	}
}

func TestDriveNameInStatus(t *testing.T) {
	e := setup(t, movieInfo, metadata.NoneProvider{})
	e.cfg.DriveNames = map[string]string{"/dev/fake0": "Top drive"}
	e.m.SetConfig(e.cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.m.Run(ctx)
	for range 400 {
		if d := e.m.Snapshot().Drives; len(d) == 1 {
			if d[0].Name != "Top drive" {
				t.Fatalf("drive = %+v", d[0])
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("no drive")
}
