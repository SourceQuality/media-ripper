package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/arr"
	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/discdb"
	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/selector"
)

// twoVersions is a disc ripped by a version that took every title: the first
// episode once, the second and third without their intro (titles 1 and 3) and
// with it (2 and 4). Nothing is imported yet.
func twoVersions(t *testing.T, version string) (*env, *fakeApp, map[string]any) {
	t.Helper()
	e, _, sonarr := titleEnv(t, movieInfo, fakeProvider{friendsTV()})
	e.cfg.Selection.EpisodeVersion = version
	e.set(t)
	id := friendsTV()
	id.Season = 1
	names := []string{"S01E01 - Pilot", "S01E02 - Sonogram - No Intro", "S01E02 - Sonogram - With Intro", "S01E03 - Thumb - No Intro", "S01E03 - Thumb - With Intro"}
	var files []any
	for i, name := range names {
		files = append(files, "Friends (1994)/Season 01/Friends - "+name+".mkv", 1000*(i+1))
	}
	it := sonarr.add(79168, true)
	j := e.failed(t, "disc", id, "not imported: http 503", files...)
	e.bluray(t, j, 1, 2, 2, 3, 3)
	j, _ = e.m.Record("disc")
	j.Warnings = nil
	for i := range j.Selection.Picks {
		p := &j.Selection.Picks[i]
		p.EpisodeTitle, p.Title.Duration = names[i][9:], 22*time.Minute+time.Duration(i%2)*time.Minute
	}
	if err := e.st.AppendHistory(historyRecord(j)); err != nil {
		t.Fatal(err)
	}
	return e, sonarr, it
}

// has is what the library has, by size, and what is left in staging.
func (e *env) has(it map[string]any) (library, staged []int) {
	for _, f := range filesUnder(it["path"].(string)) {
		library = append(library, int(num(int(f["size"].(int64)))))
	}
	for _, f := range filesUnder(filepath.Join(e.out, "_incoming")) {
		staged = append(staged, int(f["size"].(int64)))
	}
	slices.Sort(library)
	slices.Sort(staged)
	return library, staged
}

func (e *env) expect(t *testing.T, it map[string]any, library, staged []int, imports ...string) Job {
	t.Helper()
	j, _ := e.m.Record("disc")
	var got []string
	for _, o := range j.Outputs {
		got = append(got, o.Import)
	}
	if !slices.Equal(got, imports) {
		t.Errorf("outputs %q\nwant    %q", got, imports)
	}
	if l, s := e.has(it); !slices.Equal(l, library) || !slices.Equal(s, staged) {
		t.Errorf("library %v, want %v; staged %v, want %v", l, library, s, staged)
	}
	if t.Failed() {
		t.FailNow()
	}
	return j
}

func waits(size int) string {
	return "not imported: already in library as " + describeLibrary([]AppFile{{Quality: "Bluray-1080p Remux", Size: int64(size)}})
}

// Sonarr is given one version of each episode, the one the settings say. The
// other waits for a person, and neither is lost.
func TestImportOneVersion(t *testing.T) {
	for _, c := range []struct {
		version         string
		library, staged []int
		imports         []string
	}{
		{selector.WithIntro, []int{1000, 3000, 5000}, []int{2000, 4000}, []string{"imported", waits(3000), "imported", waits(5000), "imported"}},
		{selector.NoIntro, []int{1000, 2000, 4000}, []int{3000, 5000}, []string{"imported", "imported", waits(2000), "imported", waits(4000)}},
	} {
		e, app, it := twoVersions(t, c.version)
		ctx := context.Background()
		if _, err := e.m.RetryImport(ctx, "disc"); err != nil {
			t.Fatal(err)
		}
		j := e.expect(t, it, c.library, c.staged, c.imports...)
		if app.started() != 1 || len(app.commands[0].files) != 3 {
			t.Fatalf("%d imports, %+v", app.started(), app.commands[0].files)
		}
		if !onlyHeld(j) || !hasVersions(j) || !reflect.DeepEqual(j.Warnings, []string{"already in library: S01E02, S01E03"}) {
			t.Fatalf("held %v, warnings %q", onlyHeld(j), j.Warnings)
		}
		// Again changes nothing.
		if _, err := e.m.RetryImport(ctx, "disc"); err != nil {
			t.Fatal(err)
		}
		e.expect(t, it, c.library, c.staged, c.imports...)
		// Nor is there one answer for the whole disc.
		if _, err := e.replace(ctx, "disc"); err != errVersions {
			t.Fatal(err)
		}
		if _, err := e.keep(ctx, "disc"); err != errVersions {
			t.Fatal(err)
		}
		e.expect(t, it, c.library, c.staged, c.imports...)
	}
}

// A person takes the other version of one episode and keeps the other's.
func TestChooseVersions(t *testing.T) {
	ctx := context.Background()
	start := func() (*env, *fakeApp, map[string]any) {
		e, app, it := twoVersions(t, selector.WithIntro)
		if _, err := e.m.RetryImport(ctx, "disc"); err != nil {
			t.Fatal(err)
		}
		return e, app, it
	}
	for _, c := range []struct {
		titles  []int
		library []int
		imports []string
	}{
		{[]int{1}, []int{1000, 2000, 5000}, []string{"imported", "imported", otherKept, otherKept, "imported"}},
		{[]int{1, 3}, []int{1000, 2000, 4000}, []string{"imported", "imported", otherKept, "imported", otherKept}},
		{nil, []int{1000, 3000, 5000}, []string{"imported", otherKept, "imported", otherKept, "imported"}},
	} {
		e, _, it := start()
		if _, err := e.m.ChooseFiles(ctx, "disc", e.shown("disc"), c.titles); err != nil {
			t.Fatalf("%v: %v", c.titles, err)
		}
		j := e.expect(t, it, c.library, nil, c.imports...)
		if importFailed(j) || len(j.Warnings) > 0 || hasVersions(j) {
			t.Fatalf("%v: warnings %q", c.titles, j.Warnings)
		}
		if err := e.m.titleProblem(j); err == nil || err.Error() != "rip was deleted, other version kept" {
			t.Fatal(err)
		}
	}

	e, _, it := start()
	held := []string{"imported", waits(3000), "imported", waits(5000), "imported"}
	same := func() { t.Helper(); e.expect(t, it, []int{1000, 3000, 5000}, []int{2000, 4000}, held...) }
	refuse := func(want string, shown []AppFile, titles ...int) {
		t.Helper()
		if _, err := e.m.ChooseFiles(ctx, "disc", shown, titles); err == nil || err.Error() != want {
			t.Fatalf("%v, want %q", err, want)
		}
		same()
	}
	shown := e.shown("disc")
	refuse(errChoiceChanged.Error(), shown, 2)     // imported already
	refuse(errChoiceChanged.Error(), shown, 1, 7)  // not on the disc
	refuse(errChoiceChanged.Error(), shown[:1], 1) // not what is there now
	refuse(errChoiceChanged.Error(), shown[:1], 1, 3)
	if _, err := e.m.ChooseFiles(ctx, "other", shown, nil); err == nil {
		t.Fatal("no such disc")
	}

	// The library lost the file that would stay: the rip is not deleted.
	for _, f := range filesUnder(it["path"].(string)) {
		if num(int(f["size"].(int64))) == 5000 {
			if err := os.Remove(f["path"].(string)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := e.m.ChooseFiles(ctx, "disc", shown, []int{1}); err == nil {
		t.Fatal("deleted the last copy")
	}
	if _, staged := e.has(it); !slices.Equal(staged, []int{2000, 4000}) {
		t.Fatalf("staged %v", staged)
	}
}

// The library has another file of the episode, that is not from this disc.
func TestChooseVersionsOverAnother(t *testing.T) {
	ctx := context.Background()
	start := func(quality string) (*env, *fakeApp, map[string]any) {
		e, app, it := twoVersions(t, selector.WithIntro)
		app.hasFile(t, it, "Friends S01E02 old.mkv", quality, 7000)
		if _, err := e.m.RetryImport(ctx, "disc"); err != nil {
			t.Fatal(err)
		}
		return e, app, it
	}
	const remux = "Bluray-1080p Remux"
	held := []string{"imported", waits(7000), waits(7000), waits(5000), "imported"}

	e, _, it := start(remux)
	e.expect(t, it, []int{1000, 5000, 7000}, []int{2000, 3000, 4000}, held...)
	if _, err := e.m.ChooseFiles(ctx, "disc", e.shown("disc"), []int{1, 2}); err == nil || err.Error() != "S01E02 is selected twice" {
		t.Fatal(err)
	}
	// The chosen rip is gone: the other one stays.
	j, _ := e.m.Record("disc")
	if err := os.Rename(j.Outputs[1].Path, j.Outputs[1].Path+".away"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.ChooseFiles(ctx, "disc", e.shown("disc"), []int{1}); err == nil {
		t.Fatal("deleted the last rip")
	}
	if err := os.Rename(j.Outputs[1].Path+".away", j.Outputs[1].Path); err != nil {
		t.Fatal(err)
	}
	e.expect(t, it, []int{1000, 5000, 7000}, []int{2000, 3000, 4000}, held...)
	if _, err := e.m.ChooseFiles(ctx, "disc", e.shown("disc"), []int{1}); err != nil {
		t.Fatal(err)
	}
	e.expect(t, it, []int{1000, 2000, 5000}, nil, "imported", "imported", otherKept, otherKept, "imported")

	// The library's stays.
	e, _, it = start(remux)
	if _, err := e.m.ChooseFiles(ctx, "disc", e.shown("disc"), nil); err != nil {
		t.Fatal(err)
	}
	e.expect(t, it, []int{1000, 5000, 7000}, nil, "imported", libraryKept, libraryKept, otherKept, "imported")

	// A worse one goes for the version that the settings want.
	e, _, it = start("DVD")
	e.expect(t, it, []int{1000, 3000, 5000}, []int{2000, 4000}, "imported", waits(3000), "imported", waits(5000), "imported")
}

// A choice for the whole disc, made before the update, is carried out for one
// version of each episode.
func TestVersionsReplacedBefore(t *testing.T) {
	ctx := context.Background()
	e, app, it := twoVersions(t, selector.WithIntro)
	old := app.hasFile(t, it, "Friends S01E02 old.mkv", "Bluray-1080p Remux", 7000)
	if _, err := e.m.RetryImport(ctx, "disc"); err != nil {
		t.Fatal(err)
	}
	j, _ := e.m.Record("disc")
	for i, o := range j.Outputs {
		j.Outputs[i].Replace = o.contested()
	}
	if err := e.st.AppendHistory(historyRecord(j)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.RetryImport(ctx, "disc"); err != nil {
		t.Fatal(err)
	}
	if exists(old) {
		t.Fatal("not replaced")
	}
	// Title 3 was to go in the place of title 4, which the library had.
	e.expect(t, it, []int{1000, 3000, 4000}, []int{2000}, "imported", waits(3000), "imported", "imported", otherKept)
}

// The disc's extras follow once every episode is settled.
func TestVersionsWithExtras(t *testing.T) {
	ctx := context.Background()
	e, _, it := twoVersions(t, selector.WithIntro)
	j, _ := e.m.Record("disc")
	extra := filepath.Join(e.out, "_incoming", extrasSubdir, "disc", "Interview.mkv")
	write(t, extra, 60)
	j.Outputs = append(j.Outputs, Output{Path: extra, Size: 60, TitleID: 5, Extra: "Interviews"})
	j.Selection.Picks = append(j.Selection.Picks, selector.Pick{Title: &makemkv.Title{ID: 5}, Extra: "Interviews", ExtraName: "Interview"})
	if err := e.st.AppendHistory(historyRecord(j)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.RetryImport(ctx, "disc"); err != nil {
		t.Fatal(err)
	}
	if !exists(extra) {
		t.Fatal("placed before the choice")
	}
	if _, err := e.m.ChooseFiles(ctx, "disc", e.shown("disc"), []int{3}); err != nil {
		t.Fatal(err)
	}
	if exists(extra) || !exists(filepath.Join(it["path"].(string), "Interviews", "Interview.mkv")) {
		t.Fatal("extra not placed")
	}
}

// Sonarr takes neither: nothing is lost, and nothing is said of a file that
// the library does not have.
func TestVersionRefused(t *testing.T) {
	e, app, it := twoVersions(t, selector.WithIntro)
	app.set(func() { app.refuses = "Sonogram" })
	if _, err := e.m.RetryImport(context.Background(), "disc"); err != nil {
		t.Fatal(err)
	}
	j, _ := e.m.Record("disc")
	if l, s := e.has(it); !slices.Equal(l, []int{1000, 5000}) || !slices.Equal(s, []int{2000, 3000, 4000}) {
		t.Fatalf("library %v, staged %v", l, s)
	}
	if want := "not imported: other version refused: "; !strings.HasPrefix(j.Outputs[1].Import, want) || len(j.Outputs[1].Import) == len(want) {
		t.Fatal(j.Outputs[1].Import)
	}
	if onlyHeld(j) || len(j.Outputs[1].Library) > 0 || len(j.Outputs[2].Library) > 0 || !importFailed(j) {
		t.Fatalf("%+v", j.Outputs)
	}
	// The other one is tried next.
	app.set(func() { app.refuses = "Sonogram - With" })
	if _, err := e.m.RetryImport(context.Background(), "disc"); err != nil {
		t.Fatal(err)
	}
	e.expect(t, it, []int{1000, 2000, 5000}, []int{3000, 4000}, "imported", "imported", waits(2000), waits(5000), "imported")
}

func TestLabelsWithVersions(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{friendsTV()})
	disc := &makemkv.Disc{Titles: []*makemkv.Title{{ID: 0, Duration: 22 * time.Minute}, {ID: 1, Duration: 23 * time.Minute}}}
	sel, err := selector.SelectFromCatalog(disc, friendsTV(), map[int]selector.CatalogEntry{
		0: {Type: "Episode", Title: "Pilot - No Intro", Season: 1, Episode: 1}, 1: {Type: "Episode", Title: "Pilot - With Intro", Season: 1, Episode: 1},
	}, "TheDiscDB", config.Default().Selection.EpisodeVersion)
	if err != nil {
		t.Fatal(err)
	}
	labels := e.m.guessLabels(e.m.jobOf(Job{ID: "x", Selection: sel, Identity: friendsTV()}), disc, sel)
	if l := labels[0]; l.Kind != LabelEpisode || l.Rip || l.Season != 1 || l.Episode != 1 || l.Name != "Pilot - No Intro" || l.Guess != "other version of S01E01, title 1 selected" {
		t.Fatalf("%+v", l)
	}
	if l := labels[1]; l.Kind != LabelEpisode || !l.Rip || l.Episode != 1 {
		t.Fatalf("%+v", l)
	}
	s := Job{Labels: labels}
	try := func(action string, rip ...bool) error {
		dec := LabelDecision{Action: action, Labels: slices.Clone(labels)}
		for i := range rip {
			dec.Labels[i].Rip = rip[i]
		}
		return checkLabels(s, &dec)
	}
	if err := try("rip", true, true); err == nil || err.Error() != "episode 1 is selected twice" {
		t.Fatal(err)
	}
	for _, err := range []error{try("rip", true, false), try("rip", false, true), try("eject", true, true), try("contribute", true, true)} {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestReviewSameEpisodeTwice(t *testing.T) {
	for _, c := range []struct {
		kind     metadata.Kind
		episodes map[int]int
		want     string
	}{
		{metadata.KindTV, map[int]int{0: 1, 1: 2}, ""},
		{metadata.KindTV, map[int]int{0: 2, 1: 2}, "S01E02 is selected twice"},
		{metadata.KindMovie, map[int]int{0: 0, 1: 0}, ""},
	} {
		if got := fmt.Sprint(uniqueEpisodes(&ReviewEdit{Kind: c.kind, Season: 1, Episodes: c.episodes})); got != c.want && !(c.want == "" && got == "<nil>") {
			t.Errorf("%v: %q", c.episodes, got)
		}
	}
}

// A disc with an episode twice is ripped once, in the version of the settings.
func TestRipOneVersion(t *testing.T) {
	for version, title := range map[string]string{selector.WithIntro: "Pilot - With Intro", selector.NoIntro: "Pilot - No Intro"} {
		id := friendsTV()
		id.Season = 1
		e := setup(t, tvInfo, fakeProvider{id})
		e.cfg.Selection.EpisodeVersion = version
		e.m.deps.Catalog = &fakeCatalog{match: &discdb.Match{Release: "blu-ray", Disc: discdb.Disc{Name: "Disc 1"}, Matched: 2, Compared: 2, ByID: map[int]discdb.Title{
			1: {Item: &discdb.Item{Type: "Episode", Title: "Pilot - With Intro", Season: 1, Episode: 1}},
			2: {Item: &discdb.Item{Type: "Episode", Title: "Pilot - No Intro", Season: 1, Episode: 1}},
		}}}
		e.m.SetConfig(e.cfg)
		e.run(t)
		e.drv.insert("fp-friends-1", "FRIENDS_S1_D1")
		j := e.waitDone(t)
		if j.Stage != StageDone || len(j.Outputs) != 1 || filepath.Base(j.Outputs[0].Path) != "Friends - S01E01 - "+title+".mkv" {
			t.Fatalf("%s: stage %s, outputs %+v, log %v", version, j.Stage, j.Outputs, j.Log)
		}
	}
}

// A title that nobody chose, and whose library file can't be kept either,
// still waits.
func TestChooseVersionsLeavesTheRest(t *testing.T) {
	ctx := context.Background()
	e, app, it := twoVersions(t, selector.WithIntro)
	old := app.hasFile(t, it, "Friends S01E01 old.mkv", "Bluray-1080p Remux", 7000)
	cutMKV(t, old, 9000, 7000)
	if _, err := e.m.RetryImport(ctx, "disc"); err != nil {
		t.Fatal(err)
	}
	for _, titles := range [][]int{{1}, {}} { // the second time nothing is left to do
		j, _ := e.m.Record("disc")
		if !j.Outputs[0].held() || j.Outputs[0].keepable() {
			t.Fatalf("%+v", j.Outputs[0])
		}
		if _, err := e.m.ChooseFiles(ctx, "disc", e.shown("disc"), titles); (err != nil) != (len(titles) == 0) {
			t.Fatalf("%v: %v", titles, err)
		}
		if !exists(old) {
			t.Fatal("replaced a file that nobody chose")
		}
		e.expect(t, it, []int{2000, 5000, 7000}, []int{1000}, waits(7000)+", incomplete", "imported", otherKept, otherKept, "imported")
	}
}

// The library has two episodes in one file: it stays or goes for both.
func TestChooseVersionsSharedFile(t *testing.T) {
	ctx := context.Background()
	e, app, it := twoVersions(t, selector.WithIntro)
	app.hasFile(t, it, "Friends S01E02-E03 old.mkv", "Bluray-1080p Remux", 7000)
	if _, err := e.m.RetryImport(ctx, "disc"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.ChooseFiles(ctx, "disc", e.shown("disc"), []int{3}); err == nil || err.Error() != "S01E02 and S01E03 are in one library file, replace both or neither" {
		t.Fatal(err)
	}
	if l, s := e.has(it); !slices.Equal(l, []int{1000, 7000}) || len(s) != 4 {
		t.Fatalf("library %v, staged %v", l, s)
	}
	if _, err := e.m.ChooseFiles(ctx, "disc", e.shown("disc"), []int{1, 3}); err != nil {
		t.Fatal(err)
	}
	e.expect(t, it, []int{1000, 2000, 4000}, nil, "imported", "imported", otherKept, "imported", otherKept)
}

// An import that the check finds done later took the other version's place.
func TestFoundVersionReplacesTheOther(t *testing.T) {
	e, _, _ := twoVersions(t, selector.WithIntro)
	j, _ := e.m.Record("disc")
	j.Outputs[2].Import = "imported"
	raw, _ := json.Marshal(historyRecord(j))
	raw, _ = json.Marshal(markFound(raw, arr.Sonarr, map[string]int64{j.Outputs[1].Path: 2000}))
	if err := json.Unmarshal(raw, &j); err != nil {
		t.Fatal(err)
	}
	if j.Outputs[1].Import != "imported" || j.Outputs[2].Import != otherKept {
		t.Fatalf("%+v", j.Outputs)
	}
}

// A correction of the season gives both versions of an episode one number.
func TestCorrectSeasonOfVersions(t *testing.T) {
	e, _, _ := twoVersions(t, selector.WithIntro)
	j, _ := e.m.Record("disc")
	to := toTV
	to.Season = 2
	if got, want := e.m.fillEpisodes(j, to).Episodes, (map[int]int{0: 1, 1: 2, 2: 2, 3: 3, 4: 3}); !reflect.DeepEqual(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
}

// The version set aside for another does not count as a file in the library.
func TestSetAsideIsNotPartlyIn(t *testing.T) {
	outs := []Output{{Import: "not imported"}, {Import: otherKept}}
	if partlyIn(Job{Outputs: outs}) {
		t.Error("nothing of the disc was imported")
	}
	if outs[0].Import = "imported"; !partlyIn(Job{Outputs: outs}) {
		t.Error("one version was imported")
	}
}
