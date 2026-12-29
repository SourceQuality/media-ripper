package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sourcequality/media-ripper/internal/arr"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/selector"
)

// arrFor returns the app that should take over a job's files, if any.
func (rt *runtime) arrFor(id *metadata.Identity) *arr.Client {
	if id == nil || !id.Identified() {
		return nil
	}
	switch id.Kind {
	case metadata.KindMovie:
		return rt.radarr
	case metadata.KindTV:
		return rt.sonarr
	}
	return nil
}

// arrHandoff makes sure the title exists in Radarr/Sonarr and asks it to
// import the delivered files. Failures leave the files in staging and are
// recorded on the job as warnings; the rip itself has succeeded. An import
// cut short by shutdown is marked pending and runs again at the next start.
func (m *Manager) arrHandoff(ctx context.Context, job *Job) {
	s := job.Snapshot()
	client := job.rt.arrFor(s.Identity)
	if client == nil || len(s.Outputs) == 0 {
		return
	}
	defer m.holdFiles(job.ID)()
	if !slices.ContainsFunc(s.Outputs, func(o Output) bool { return o.Extra == "" && !o.settled() }) {
		// Only extras: they go next to what is already in the library.
		if item, err := m.ensureInLibrary(ctx, job, client, s.Identity); err == nil {
			m.placeExtras(job, client, item)
		} else {
			markPlaced(job, client.Kind, fmt.Sprintf("not placed: %v", err))
		}
		return
	}
	job.setStage(StageHandoff, "importing to "+string(client.Kind))
	// Marked before the import starts, so even a crash leaves it to retry.
	saved := m.deps.Store.SetImportPending(job.ID, true)
	if saved != nil {
		m.log.Warn("mark import pending", "job", job.ID, "err", saved)
	}
	atApp := func(on bool) { job.set(func(j *Job) { j.atApp = on && saved == nil }) }
	defer atApp(false)
	err := m.doHandoff(ctx, job, client, s, atApp)
	for i := 0; err != nil && ctx.Err() == nil && transientImport(err.Error()) && i < len(handoffRetryWaits); i++ {
		wait := handoffRetryWaits[i]
		job.logf("%s: %v; trying again in %s", client.Kind, err, wait)
		select {
		case <-ctx.Done():
		case <-time.After(wait):
			err = m.doHandoff(ctx, job, client, job.Snapshot(), atApp)
		}
	}
	if err != nil && ctx.Err() != nil {
		job.logf("%s import interrupted, will retry on restart", client.Kind)
		job.warn(fmt.Sprintf("%s import interrupted, will retry on restart", client.Kind))
		markFailed(job, strings.TrimPrefix(importInterrupted, "not imported: "))
		return
	}
	atApp(false)
	_ = m.deps.Store.SetImportPending(job.ID, false)
	if err != nil {
		job.logf("%s: %v (files kept in staging)", client.Kind, err)
		job.warn(fmt.Sprintf("%s import failed: %v", client.Kind, err))
		markFailed(job, err.Error())
		return
	}
	if len(heldOutputs(job.Snapshot())) == 0 {
		job.logf("%s import complete", client.Kind)
	}
}

// handoffRetryWaits are the pauses before an import that failed for a
// passing reason, such as a busy or restarting app, is tried again.
var handoffRetryWaits = []time.Duration{30 * time.Second, 2 * time.Minute}

// transientImport reports whether an import error is worth trying again:
// the app did not answer, or answered that it could not right now. A
// refusal (not an upgrade, nothing matched) is not.
func transientImport(msg string) bool {
	msg = strings.ToLower(msg)
	for _, s := range []string{"deadline exceeded", "timeout", "restarted during", "connection refused", "connection reset",
		"no such host", "eof", "http 500", "http 502", "http 503", "http 504"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// doHandoff is one try of an import. It says by atApp while a restart would do
// no harm: until the app has the files. What follows is work on the files.
func (m *Manager) doHandoff(ctx context.Context, job *Job, client *arr.Client, s Job, atApp func(bool)) error {
	atApp(true)
	cfg := job.rt.cfg
	id := s.Identity
	item, err := m.ensureInLibrary(ctx, job, client, id)
	if err != nil {
		return err
	}
	if item.Path != "" {
		job.logf("%s library path: %s", client.Kind, item.Path)
	}
	// Extras are not Radarr's or Sonarr's to import; they follow below. Files
	// that went in before are left alone: what became of them in the library
	// since is a person's doing.
	outs := slices.DeleteFunc(mainOutputs(s.Outputs), Output.settled)
	s.Outputs = outs
	// One import of a title at a time: what the library has in a file's place
	// has to be known before the file goes there.
	done, err := m.titleTurn(ctx, client.Kind, item.ID)
	if err != nil {
		return err
	}
	defer done()
	dir := commonDir(outs)
	if dir == "" {
		return errors.New("no files")
	}
	// Files the app already holds (an earlier import that was reported
	// as failed, or one done by hand) need no new import.
	missing := func() (paths []string, err error) {
		var already map[string]bool
		if item.ID != 0 {
			if already, err = holds(ctx, client, item.ID, s); err != nil {
				return nil, err
			}
		}
		for _, o := range outs {
			if !already[o.Path] {
				paths = append(paths, o.Path)
			}
		}
		return paths, nil
	}
	// The app may still be at work on an earlier import of the others; a
	// second one would copy them twice.
	wait := importWait(job.rt, outs)
	send, err := missing()
	if err != nil {
		return err
	}
	for range 5 {
		found, err := client.FollowImport(ctx, send, item.ID, wait)
		if err != nil {
			return err
		}
		// Also when there was none: it may have ended a moment ago, after the
		// files were looked up.
		if send, err = missing(); err != nil {
			return err
		}
		if !found {
			break
		}
		job.logf("%s was already importing", client.Kind)
	}
	aside := setAside(s, send, cfg.Selection.EpisodeVersion)
	if len(aside) > 0 {
		send = slices.DeleteFunc(send, func(p string) bool { return aside[p] })
		outs = slices.DeleteFunc(slices.Clone(outs), func(o Output) bool { return aside[o.Path] })
		s.Outputs = outs
	}
	res := arr.ImportResult{Rejected: map[string][]string{}, Held: map[string]arr.InPlace{}, ItemID: item.ID}
	looks := &libraryLooks{m: m}
	if len(send) == 0 {
		job.logf("%s already has every file", client.Kind)
	} else {
		opts := arr.ImportOptions{Wait: wait, Files: send, Qualities: map[string]string{}, Replace: replaceIDs(outs)}
		for _, o := range outs {
			opts.Qualities[filepath.Base(o.Path)] = importQuality(client.Kind, s, o)
		}
		opts.OtherEdition = func(name, theirs string) bool {
			at := slices.IndexFunc(outs, func(o Output) bool { return filepath.Base(o.Path) == name })
			return at >= 0 && otherEdition(editionOf(s, outs[at]), theirs)
		}
		if knownTitle(client.Kind, id) {
			opts.Item = item.ID
		}
		res, err = client.Import(ctx, dir, opts)
		// What the library has in their place is noted at once. The app may
		// still be at work on them, or not answer when asked how it went.
		library := map[string][]AppFile{}
		for name, have := range res.Held {
			library[name], _ = looks.at(client, item, have.Files)
		}
		for name, gone := range res.Replaced {
			library[name] = libraryFiles(gone)
		}
		markImports(job, func(o *Output) {
			name := filepath.Base(o.Path)
			if have, ok := res.Held[name]; ok {
				o.hold(library[name], have.Lacks)
				o.Quality = have.Quality
			} else if library[name] != nil {
				if o.shown(res.Replaced[name]) {
					library[name] = o.Library // it may say more, such as that a file is cut off
				}
				o.Library, o.Quality, o.Lacks, o.Replace = library[name], opts.Qualities[name], nil, true
			} else if _, no := res.Rejected[name]; err == nil && !no && slices.Contains(send, o.Path) {
				o.Library, o.Quality, o.Lacks, o.Replace = nil, "", nil, false
			}
		})
		if err != nil {
			return err
		}
		if res.Imported > 0 {
			job.logf("%s was given %d file(s)", client.Kind, res.Imported)
		}
		if len(res.Rejected) > 0 {
			job.warn(fmt.Sprintf("%s rejected %s", client.Kind, res.DescribeRejected()))
		}
	}
	itemID := res.ItemID
	if itemID == 0 {
		itemID = item.ID
	}
	// The command can report success for files it then failed to take
	// (seen when it could not delete them from staging), so ask the app
	// what it holds now.
	var expect []Output
	for _, o := range s.Outputs {
		name := filepath.Base(o.Path)
		_, rejected := res.Rejected[name]
		if _, inPlace := res.Held[name]; !rejected && !inPlace {
			expect = append(expect, o)
		}
	}
	held, err := confirmHeld(ctx, client, itemID, s, expect)
	if err != nil {
		return err
	}
	atApp(false)
	m.storeEditions(ctx, job, client, itemID, slices.DeleteFunc(slices.Clone(expect), func(o Output) bool { return !held[o.Path] }))
	move := strings.EqualFold(client.Cfg.ImportMode, "move")
	inPlace := map[string]bool{}
	if move {
		files, err := client.Files(ctx, itemID)
		if err != nil {
			return err
		}
		for _, o := range expect {
			for _, f := range files {
				inPlace[o.Path] = inPlace[o.Path] || samePath(client, f.Path, o.Path)
			}
		}
	}
	found, err := foundInPlace(ctx, job, client, item, itemID, looks, func(o Output) bool {
		return aside[o.Path] || slices.ContainsFunc(expect, func(e Output) bool { return e.Path == o.Path }) && !held[o.Path]
	})
	if err != nil {
		return err
	}
	var refused []string
	for _, o := range expect {
		if name := filepath.Base(o.Path); found[name] {
			res.Held[name] = arr.InPlace{}
		} else if !held[o.Path] {
			refused = append(refused, name)
		} else if move && !inPlace[o.Path] {
			// The app copied it; finish the move here, as the owner of
			// the staged file.
			if err := removeStaged(o); err != nil {
				job.logf("remove %s from staging: %v", o.Path, err)
			}
		}
	}
	var in []string
	markImports(job, func(o *Output) {
		name := filepath.Base(o.Path)
		if aside[o.Path] {
			return
		}
		if _, ok := res.Held[name]; ok {
			return
		}
		if reasons, ok := res.Rejected[name]; ok {
			o.Import = "not imported: " + strings.Join(reasons, "; ")
		} else if !held[o.Path] {
			o.Import = fmt.Sprintf("not imported: rejected by %s, see its log", client.Kind)
		} else {
			o.Import = "imported"
			in = append(in, o.Path)
		}
		if !o.Replace {
			o.Library, o.Lacks = nil, nil
		}
		if o.Import == "imported" || !o.Replace {
			o.Quality, o.Replace = "", false
		}
	})
	markReplaced(job, in)
	markAside(job, aside, found)
	warnHeld(job)
	for _, o := range job.Snapshot().Outputs {
		if slices.Contains(in, o.Path) && len(o.Library) > 0 {
			job.logf("%s replaced %s with %s", client.Kind, describeLibrary(o.Library), filepath.Base(o.Path))
		}
	}
	if move {
		// Tidy the emptied staging folders up to the staging root. A copy
		// import leaves the files in place by design.
		removeEmptyUpTo(dir, filepath.Join(cfg.Output.Path, cfg.Arr.StagingSubdir))
	}
	if len(refused) > 0 {
		return fmt.Errorf("imported %d of %d files, rejected: %s", len(s.Outputs)-len(res.Rejected)-len(res.Held)-len(refused), len(s.Outputs), strings.Join(refused, ", "))
	}
	if len(res.Held)+len(aside) == 0 { // else they follow when a person has chosen
		m.placeExtras(job, client, item)
	}
	return nil
}

// foundInPlace holds the files that the app took nothing of while it has
// another one in their place that nobody was asked about, and returns their
// names. An import that was interrupted leaves the first part of a file: the
// app does not list it until the next import fails on it, and gives no reason
// for that.
func foundInPlace(ctx context.Context, job *Job, client *arr.Client, item arr.Item, itemID int, looks *libraryLooks, refused func(Output) bool) (map[string]bool, error) {
	s, found := job.Snapshot(), map[string]bool{}
	if !slices.ContainsFunc(mainOutputs(s.Outputs), refused) {
		return found, nil
	}
	files, err := client.Files(ctx, itemID)
	if err != nil {
		return nil, err
	}
	if item.ID != itemID {
		item = arr.Item{ID: itemID}
	}
	t := heldTitle{item: item, files: files}
	if err := t.loadEpisodes(ctx, client); err != nil {
		return nil, err
	}
	now := map[string]Output{}
	for _, o := range mainOutputs(s.Outputs) {
		if files, lacks := t.inPlaceOf(s, o); refused(o) && len(files) > 0 && !(o.Replace && o.shown(files)) {
			library, _ := looks.at(client, item, files)
			o.hold(library, lacks)
			o.Quality = importQuality(client.Kind, s, o)
			now[o.Path], found[filepath.Base(o.Path)] = o, true
		}
	}
	markImports(job, func(o *Output) {
		if held, ok := now[o.Path]; ok {
			*o = held
		}
	})
	return found, nil
}

// markPlaced records why the job's extras stayed in staging. The warning
// starts with the app's name, so a successful retry clears it.
func markPlaced(job *Job, kind arr.Kind, why string) {
	job.warn(fmt.Sprintf("%s: extras not placed: %s", kind, strings.TrimPrefix(why, "not placed: ")))
	job.set(func(j *Job) {
		staging := filepath.Join("/", extrasSubdir, filepath.Base(j.ID)) + "/"
		for i := range j.Outputs {
			if j.Outputs[i].Extra != "" && strings.Contains(j.Outputs[i].Path, staging) {
				j.Outputs[i].Import = why
			}
		}
	})
}

func firstValue(m map[string]string) string {
	for _, v := range m {
		return v
	}
	return ""
}

// whoami names the user media-ripper runs as, with the number that a share on
// another machine knows it by.
func whoami() string {
	id := strconv.Itoa(os.Geteuid())
	if u, err := user.LookupId(id); err == nil {
		return fmt.Sprintf("user %s (uid %s)", u.Username, id)
	}
	return "uid " + id
}

// mainOutputs are the outputs Radarr/Sonarr import: all but extras.
func mainOutputs(outs []Output) []Output {
	var main []Output
	for _, o := range outs {
		if o.Extra == "" {
			main = append(main, o)
		}
	}
	return main
}

// placeExtras moves the disc's extras from their staging folder into the
// library folder of the movie or show Radarr/Sonarr imported, where Plex
// and Jellyfin find them ("…/Featurettes/The Making of.mkv").
func (m *Manager) placeExtras(job *Job, client *arr.Client, item arr.Item) {
	s := job.Snapshot()
	var extras []Output
	for _, o := range s.Outputs {
		if o.Extra != "" {
			extras = append(extras, o)
		}
	}
	if len(extras) == 0 {
		return
	}
	if item.Path == "" {
		markPlaced(job, client.Kind, fmt.Sprintf("not placed: %s returned no movie folder", client.Kind))
		return
	}
	// Else a folder of that name is made here, or can't be, which looks like a
	// missing permission.
	if err := m.findLibraryFolder(client, item.Root()); err != nil {
		markPlaced(job, client.Kind, fmt.Sprintf("not placed: %v", err))
		return
	}
	lib := client.LocalPath(item.Path)
	cfg := job.rt.cfg
	staging := filepath.Join(cfg.Output.Path, cfg.Arr.StagingSubdir, extrasSubdir, filepath.Base(s.ID))
	// New folders and files take the library folder's group, so Radarr or
	// Sonarr (often another user) can still manage them.
	gid := -1
	if st, err := os.Stat(lib); err == nil {
		if sys, ok := st.Sys().(*syscall.Stat_t); ok {
			gid = int(sys.Gid)
		}
	}
	moved := map[string]string{}
	failed := map[string]string{}
	for _, o := range extras {
		if _, err := os.Stat(o.Path); err != nil {
			continue
		}
		dst := filepath.Join(lib, o.Extra, filepath.Base(o.Path))
		if dst == o.Path {
			moved[o.Path] = dst // by an earlier try
			continue
		}
		err := mkdirAll(filepath.Dir(dst), os.FileMode(cfg.Output.DirMode))
		if err == nil {
			dst, _, err = moveFree(context.Background(), o.Path, dst, os.FileMode(cfg.Output.FileMode), cfg.Output.Overwrite)
		}
		if err != nil {
			why := err.Error()
			if errors.Is(err, os.ErrPermission) {
				why = fmt.Sprintf("no write permission on %s for %s", lib, whoami())
			}
			failed[o.Path] = "not placed: " + why
			continue
		}
		if gid >= 0 {
			_ = os.Lchown(filepath.Dir(dst), -1, gid)
			_ = os.Lchown(dst, -1, gid)
		}
		moved[o.Path] = dst
		job.logf("placed %s in %s", filepath.Base(dst), filepath.Dir(dst))
	}
	if len(failed) > 0 {
		job.warn(fmt.Sprintf("%s: %d extra(s) not placed: %s", client.Kind, len(failed), strings.TrimPrefix(firstValue(failed), "not placed: ")))
	}
	job.set(func(j *Job) {
		for i := range j.Outputs {
			if dst, ok := moved[j.Outputs[i].Path]; ok {
				j.Outputs[i].Path, j.Outputs[i].Import = dst, ""
			} else if why, ok := failed[j.Outputs[i].Path]; ok {
				j.Outputs[i].Import = why
			}
		}
	})
	removeEmptyTree(staging) // an extra that could not be moved stays
}

// removeEmptyTree removes dir and the folders under it that hold no file.
func removeEmptyTree(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			removeEmptyTree(filepath.Join(dir, e.Name()))
		}
	}
	_ = os.Remove(dir) // fails, harmlessly, while anything is left in it
}

// findTitle looks a title up in the app's search.
func findTitle(ctx context.Context, client *arr.Client, id *metadata.Identity) (*arr.Item, error) {
	var term string
	switch {
	case client.Kind == arr.Radarr && id.TMDBID > 0:
		term = "tmdb:" + strconv.Itoa(id.TMDBID)
	case client.Kind == arr.Sonarr && id.TVDBID > 0:
		term = "tvdb:" + strconv.Itoa(id.TVDBID)
	default:
		term = id.Title
		if id.Year > 0 {
			term += " " + strconv.Itoa(id.Year)
		}
	}
	items, err := client.Lookup(ctx, term)
	if err != nil {
		return nil, err
	}
	for i := range items {
		it := &items[i]
		if client.Kind == arr.Radarr && id.TMDBID > 0 && it.TMDBID == id.TMDBID {
			return it, nil
		}
		if client.Kind == arr.Sonarr && id.TVDBID > 0 && it.TVDBID == id.TVDBID {
			return it, nil
		}
		if metadata.Similarity(id.Title, it.Title) >= 0.8 && (id.Year == 0 || it.Year == 0 || absInt(it.Year-id.Year) <= 1) {
			return it, nil
		}
	}
	return nil, fmt.Errorf("%q %w in %s", term, errNotFound, client.Kind)
}

var errNotFound = errors.New("not found")

// ensureInLibrary finds the title in the app, adding it when allowed.
func (m *Manager) ensureInLibrary(ctx context.Context, job *Job, client *arr.Client, id *metadata.Identity) (arr.Item, error) {
	pick, err := findTitle(ctx, client, id)
	if err != nil {
		return arr.Item{}, err
	}
	lib, ok, err := client.InLibrary(ctx, *pick)
	if err != nil {
		return arr.Item{}, err
	}
	if ok {
		return lib, nil
	}
	if !client.Cfg.AddMissing {
		return arr.Item{}, fmt.Errorf("%s is not in %s, and adding missing titles is off", pick.Title, client.Kind)
	}
	job.logf("adding %s to %s", pick.Title, client.Kind)
	added, err := client.Add(ctx, *pick)
	if err != nil {
		return arr.Item{}, err
	}
	if err := client.WaitReady(ctx, added, arrReadyWait); err != nil {
		return arr.Item{}, err
	}
	return added, nil
}

// knownTitle reports whether ensureInLibrary finds the very title, and not
// just one of that name.
func knownTitle(kind arr.Kind, id *metadata.Identity) bool {
	return kind == arr.Radarr && id.TMDBID > 0 || kind == arr.Sonarr && id.TVDBID > 0 || id.Year > 0
}

// arrReadyWait bounds how long a newly added title may take to load.
var arrReadyWait = 2 * time.Minute

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// commonDir is the deepest directory containing every output.
func commonDir(outs []Output) string {
	if len(outs) == 0 {
		return ""
	}
	dir := filepath.Dir(outs[0].Path)
	for _, o := range outs[1:] {
		d := filepath.Dir(o.Path)
		for !strings.HasPrefix(d+"/", dir+"/") {
			dir = filepath.Dir(dir)
			if dir == "/" || dir == "." {
				return dir
			}
		}
	}
	return dir
}

// removeEmptyUpTo removes dir and its empty parents, stopping at root.
func removeEmptyUpTo(dir, root string) {
	root = filepath.Clean(root)
	for d := filepath.Clean(dir); d != root && strings.HasPrefix(d, root+string(filepath.Separator)); d = filepath.Dir(d) {
		entries, err := os.ReadDir(d)
		if err != nil || len(entries) > 0 {
			return
		}
		if err := os.Remove(d); err != nil {
			return
		}
	}
}

// importQuality names the quality of a MakeMKV rip in the app's terms: a
// Blu-ray rip is a remux (Sonarr "Bluray-1080p Remux", Radarr
// "Remux-1080p"), or "Bluray-480p" and the like below 1080p, a DVD rip is
// "DVD". Empty lets the app guess.
func importQuality(kind arr.Kind, s Job, o Output) string {
	if strings.HasPrefix(strings.ToLower(s.DiscType), "dvd") {
		return "DVD"
	}
	if !strings.Contains(strings.ToLower(s.DiscType), "blu-ray") || s.Selection == nil || len(s.Selection.Picks) == 0 {
		return ""
	}
	res := ""
	picks := s.Selection.Picks
	at := slices.IndexFunc(picks, func(p selector.Pick) bool { return p.Extra == "" && p.Title.ID == o.TitleID })
	if at < 0 { // the feature's quality, not a bonus clip's
		at = max(slices.IndexFunc(picks, func(p selector.Pick) bool { return p.Extra == "" }), 0)
	}
	pick := picks[at]
	if v := pick.Title.Video(); v != nil {
		res = resolutionName(v.VideoSize)
	}
	switch res {
	case "":
		return ""
	case "1080p", "2160p":
	default:
		return "Bluray-" + res
	}
	if kind == arr.Sonarr {
		return "Bluray-" + res + " Remux"
	}
	return "Remux-" + res
}

// markImports records what the app did with each delivered file, less those
// that were settled before.
func markImports(job *Job, mark func(o *Output)) {
	job.set(func(j *Job) {
		for i := range j.Outputs {
			// Extras are placed, not imported.
			if o := &j.Outputs[i]; o.Extra == "" && !o.settled() {
				mark(o)
			}
		}
	})
}

// importInterrupted is the state of a file whose import a stop cut short.
const importInterrupted = "not imported: interrupted"

// markFailed records why the files that are not in yet did not go in. Those
// that wait for a person's choice still do, and a choice stands for the next
// try.
func markFailed(job *Job, why string) {
	markImports(job, func(o *Output) {
		if !o.held() && !strings.HasPrefix(o.Import, otherRefused) {
			o.Import = "not imported: " + why
		}
	})
}

// heldWait is how long an imported file may take to show up in the app's
// file list after its command completed.
var (
	heldWait = 75 * time.Second
	heldPoll = 2 * time.Second
)

// confirmHeld reports, by path, which outputs the app now holds.
func confirmHeld(ctx context.Context, client *arr.Client, itemID int, s Job, outs []Output) (map[string]bool, error) {
	if len(outs) == 0 {
		return map[string]bool{}, nil
	}
	if itemID == 0 {
		return nil, fmt.Errorf("%s returned no matching title", client.Kind)
	}
	deadline := time.Now().Add(heldWait)
	for {
		held, err := holds(ctx, client, itemID, s)
		if err != nil {
			return nil, err
		}
		all := true
		for _, o := range outs {
			all = all && held[o.Path]
		}
		if all || time.Now().After(deadline) {
			return held, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(heldPoll):
		}
	}
}

// heldTitle is what an app lists for a movie or series.
type heldTitle struct {
	item  arr.Item
	files []arr.File
	// episodes are those of a series, by the id of their file. They are only
	// read for a job whose episodes were renumbered.
	episodes map[int][]arr.Episode
}

// readEpisodes gets t ready for of.
func (t *heldTitle) readEpisodes(ctx context.Context, client *arr.Client, s Job) error {
	if !s.Renumbered {
		return nil
	}
	return t.loadEpisodes(ctx, client)
}

func (t *heldTitle) loadEpisodes(ctx context.Context, client *arr.Client) error {
	if client.Kind != arr.Sonarr || t.episodes != nil || t.item.ID == 0 {
		return nil
	}
	eps, err := client.Episodes(ctx, t.item.ID)
	if err != nil {
		return err
	}
	t.episodes = map[int][]arr.Episode{}
	for _, e := range eps {
		t.episodes[e.FileID] = append(t.episodes[e.FileID], e)
	}
	return nil
}

// of returns the files that can be this output of the job: the same size to
// the byte and, when its episodes were renumbered, the same episode.
func (t *heldTitle) of(s Job, o Output) (out []arr.File) {
	season, number := episodeOf(s, o)
	for _, f := range t.files {
		if f.Size != o.Size || o.Size == 0 {
			continue
		}
		if t.episodes != nil && s.Renumbered && !slices.ContainsFunc(t.episodes[f.ID], func(e arr.Episode) bool { return e.Season == season && e.Number == number }) {
			continue
		}
		out = append(out, f)
	}
	return out
}

// inPlaceOf returns the files that the app has in the place of an output, by
// its movie or episodes, and the episodes that it has no file for.
func (t *heldTitle) inPlaceOf(s Job, o Output) (files []arr.File, lacks []string) {
	season, first := episodeOf(s, o)
	if t.episodes == nil || first == 0 {
		if s.Identity != nil && s.Identity.Kind == metadata.KindMovie {
			return t.files, nil
		}
		for _, f := range t.files { // which episode it is, the record does not say
			if slices.ContainsFunc(o.Library, func(w AppFile) bool { return w.ID == f.ID }) {
				files = append(files, f)
			}
		}
		return files, o.Lacks
	}
	last := first
	for _, p := range s.Selection.Picks {
		if p.Title.ID == o.TitleID && p.Extra == "" {
			last = max(first, p.EpisodeEnd)
		}
	}
	has := map[int]bool{}
	for _, f := range t.files {
		in := false
		for _, e := range t.episodes[f.ID] {
			if e.Season == season && e.Number >= first && e.Number <= last {
				has[e.Number], in = true, true
			}
		}
		if in {
			files = append(files, f)
		}
	}
	for n := first; n <= last && len(files) > 0; n++ {
		if !has[n] {
			lacks = append(lacks, fmt.Sprintf("S%02dE%02d", season, n))
		}
	}
	return files, lacks
}

// holds reports which of a job's files, by path, an app has for a movie or
// series: a file of the same size to the byte, in its list and on its disk.
// Staged files are deleted on this word, so the list alone is not enough.
func holds(ctx context.Context, client *arr.Client, itemID int, s Job) (map[string]bool, error) {
	files, err := client.Files(ctx, itemID)
	if err != nil {
		return nil, err
	}
	t := heldTitle{item: arr.Item{ID: itemID}, files: files}
	if err := t.readEpisodes(ctx, client, s); err != nil {
		return nil, err
	}
	out, disk := map[string]bool{}, newAppFiles()
	for _, o := range mainOutputs(s.Outputs) {
		if _, out[o.Path], err = disk.find(ctx, client, &t, s, o); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// episodeOf is the episode in a job's file, 0 for none.
func episodeOf(s Job, o Output) (season, number int) {
	if s.Selection == nil || s.Identity == nil || s.Identity.Kind != metadata.KindTV {
		return 0, 0
	}
	for _, p := range s.Selection.Picks {
		if p.Title.ID == o.TitleID && p.Extra == "" {
			if p.Season == 0 {
				p.Season = s.Identity.Season
			}
			return p.Season, p.Episode
		}
	}
	return 0, 0
}

// renumbered reports whether an episode of a disc got another number.
func renumbered(was, now Job) bool {
	return slices.ContainsFunc(mainOutputs(now.Outputs), func(o Output) bool {
		s, n := episodeOf(was, o)
		s2, n2 := episodeOf(now, o)
		return n > 0 && n2 > 0 && (s != s2 || n != n2)
	})
}

// removeStaged deletes a staged file that the app has. One that has changed
// since is another rip under the same name, and stays.
func removeStaged(o Output) error {
	info, err := os.Lstat(o.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != o.Size {
		return errors.New("another file by now")
	}
	return os.Remove(o.Path)
}
