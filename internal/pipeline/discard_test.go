package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/selector"
	"github.com/sourcequality/media-ripper/internal/store"
)

// heldFriends is a TV disc that waits for a review: titles 1 and 2 as
// episodes 1 and 2, the feature-length title 0 left out.
func heldFriends(t *testing.T) (e *env, radarr, sonarr *fakeApp, j Job) {
	t.Helper()
	e, radarr, sonarr = titleEnv(t, tvInfo, fakeProvider{friendsTV()})
	e.cfg.Arr.ImportPolicy = PolicyConfident
	e.set(t)
	e.run(t)
	e.drv.insert("fp-friends", "FRIENDS_S1_D1")
	if j = e.waitDone(t); j.Stage != StageReview || len(j.Outputs) != 2 {
		t.Fatalf("stage %s, outputs %+v", j.Stage, j.Outputs)
	}
	return e, radarr, sonarr, j
}

func (e *env) recordOf(t *testing.T, id string) Job {
	t.Helper()
	return e.waitHistory(t, func(j Job) bool { return j.ID == id })
}

func episodeLabels(labels ...int) (out []TitleLabel) {
	for i := 0; i < len(labels); i += 2 {
		out = append(out, TitleLabel{TitleID: labels[i], Kind: LabelEpisode, Episode: labels[i+1], Rip: labels[i+1] > 0})
	}
	return out
}

// A discarded disc says so, is ripped again when it goes back in, and can
// still be imported from its page.
func TestDiscardThenImport(t *testing.T) {
	e, _, sonarr, j := heldFriends(t)
	if n := e.st.NextEpisode("Friends", 1); n != 3 {
		t.Fatalf("next episode %d", n)
	}
	if err := e.m.DiscardReview(j.ID); err != nil {
		t.Fatal(err)
	}
	got := e.recordOf(t, j.ID)
	if live, _ := e.m.Record(j.ID); got.Stage != StageDiscarded || live.Stage != StageDiscarded || got.FinishedAt.IsZero() || len(e.m.Reviews()) != 0 {
		t.Fatalf("record %s, in memory %s", got.Stage, live.Stage)
	}
	if _, known := e.st.Disc("fp-friends"); known {
		t.Fatal("the disc would be ejected as already ripped")
	}
	if n := e.st.NextEpisode("Friends", 1); n != 1 {
		t.Fatalf("the season goes on at episode %d", n)
	}
	if err := e.m.DiscardReview(j.ID); err == nil {
		t.Fatal("discarded twice")
	}
	// The two episodes the other way round.
	edit := toTV
	edit.Labels = episodeLabels(1, 2, 2, 1)
	done, err := e.m.ApproveReview(context.Background(), j.ID, &edit)
	if err != nil || done.Stage != StageDone || len(done.Warnings) > 0 {
		t.Fatalf("%v: %s %q", err, done.Stage, done.Warnings)
	}
	for _, o := range done.Outputs {
		if want := map[int]string{1: "S01E02", 2: "S01E01"}[o.TitleID]; o.Import != "imported" || !strings.Contains(o.Path, want) {
			t.Fatalf("title %d: %+v", o.TitleID, o)
		}
	}
	if got := held(t, sonarr.item(79168)["path"].(string)); len(got) != 2 {
		t.Fatalf("sonarr holds %v", got)
	}
	if _, known := e.st.Disc("fp-friends"); !known || e.st.NextEpisode("Friends", 1) != 3 || len(e.m.Reviews()) != 0 {
		t.Fatalf("known %v, next %d", known, e.st.NextEpisode("Friends", 1))
	}
	if _, err := e.m.ApproveReview(context.Background(), j.ID, &edit); err == nil {
		t.Fatal("imported twice")
	}
}

// A movie disc taken for a TV show, its movie never ripped: said so in the
// review, the disc is ripped again as that when it goes back in, extras too.
func TestReviewWantsTitleNotRipped(t *testing.T) {
	for _, discarded := range []bool{false, true} {
		e, radarr, _, j := heldFriends(t)
		if discarded {
			if err := e.m.DiscardReview(j.ID); err != nil {
				t.Fatal(err)
			}
		}
		edit := toMovie
		edit.Rerip = true
		edit.Labels = []TitleLabel{
			{TitleID: 0, Kind: LabelMain, Rip: true},
			{TitleID: 1, Kind: LabelExtra, Category: "interview", Name: "The cast", Rip: true},
			{TitleID: 2, Kind: LabelExtra},
		}
		got, err := e.m.ApproveReview(context.Background(), j.ID, &edit)
		want := "reinsert the disc to rip title 0 as Friends Movie (2001)"
		if err != nil || got.Stage != StageDiscarded || !slices.Equal(got.Warnings, []string{want}) {
			t.Fatalf("%v: %s %q", err, got.Stage, got.Warnings)
		}
		if r := e.recordOf(t, j.ID); r.Stage != StageDiscarded || !slices.Equal(r.Warnings, []string{want}) || r.Identity.Title != "Friends" || len(e.m.Reviews()) != 0 {
			t.Fatalf("record %+v", r)
		}
		e.assertMatch(t, "fp-friends", metadata.KindMovie, true)
		e.drv.insert("fp-friends", "FRIENDS_S1_D1")
		done := e.waitHistory(t, isMovieDone)
		if len(done.Outputs) != 2 || done.Outputs[0].Import != "imported" || done.Outputs[1].Extra != "Interviews" || len(done.Warnings) > 0 {
			t.Fatalf("outputs %+v, warnings %q", done.Outputs, done.Warnings)
		}
		dir := radarr.item(500)["path"].(string)
		if !exists(filepath.Join(dir, "Interviews", "The cast.mkv")) || len(held(t, dir)) != 2 {
			t.Fatalf("radarr's folder has %v", held(t, dir))
		}
		eventually(t, "the match to be used up", func() bool { dm, _ := e.st.DiscMatch("fp-friends"); return !dm.Rerip })
	}
}

// Files that are gone, left out or in each other's way.
func TestReviewRenames(t *testing.T) {
	ctx := context.Background()
	t.Run("gone", func(t *testing.T) {
		e, _, _, j := heldFriends(t)
		if err := os.Remove(j.Outputs[0].Path); err != nil {
			t.Fatal(err)
		}
		if gone, err := e.m.MissingTitles(j.ID); err != nil || !slices.Equal(gone, []int{1}) {
			t.Fatalf("missing %v %v", gone, err)
		}
		// Nothing is touched when it cannot be done.
		edit := toTV
		edit.Episodes = map[int]int{1: 2, 2: 1}
		if _, err := e.m.ApproveReview(ctx, j.ID, &edit); err == nil || !strings.Contains(err.Error(), "title 1: file not found") {
			t.Fatal(err)
		}
		if len(e.m.Reviews()) != 1 || !exists(j.Outputs[1].Path) {
			t.Fatal("a failed review does not wait any more")
		}
		edit = toTV
		edit.Labels = episodeLabels(1, 0, 2, 1)
		done, err := e.m.ApproveReview(ctx, j.ID, &edit)
		if err != nil || len(done.Outputs) != 1 || done.Outputs[0].Import != "imported" || !strings.Contains(done.Outputs[0].Path, "S01E01") {
			t.Fatalf("%v %+v", err, done.Outputs)
		}
	})
	t.Run("left out", func(t *testing.T) {
		e, _, _, j := heldFriends(t)
		edit := toTV
		edit.Labels = episodeLabels(1, 0, 2, 1)
		done, err := e.m.ApproveReview(ctx, j.ID, &edit)
		if err != nil || len(done.Outputs) != 1 || done.Outputs[0].Import != "imported" {
			t.Fatalf("%v %+v", err, done.Outputs)
		}
		if aside := asideName(j.Outputs[0].Path); !exists(aside) {
			t.Fatalf("%s is gone, staging has %v", aside, held(t, filepath.Join(e.out, "_incoming")))
		}
	})
	t.Run("someone else's", func(t *testing.T) {
		e, _, _, j := heldFriends(t)
		inTheWay := strings.Replace(j.Outputs[1].Path, "S01E02", "S01E03", 1)
		write(t, inTheWay, 7)
		edit := toTV
		edit.Labels = episodeLabels(1, 2, 2, 3)
		done, err := e.m.ApproveReview(ctx, j.ID, &edit)
		if err != nil || len(done.Outputs) != 2 || done.Outputs[1].Import != "imported" {
			t.Fatalf("%v %+v", err, done.Outputs)
		}
		if st, err := os.Stat(inTheWay); err != nil || st.Size() != 7 {
			t.Fatal("the other file is gone")
		}
	})
}

// A discarded disc is ripped again while the files of its first rip are there.
func TestDiscardedDiscAgain(t *testing.T) {
	e, _, sonarr, j := heldFriends(t)
	if err := e.m.DiscardReview(j.ID); err != nil {
		t.Fatal(err)
	}
	// The button of an old message, with the title that was not right.
	if _, err := e.m.ApproveReview(context.Background(), j.ID, nil); err == nil {
		t.Fatal("imported by an old button")
	}
	e.drv.insert("fp-friends", "FRIENDS_S1_D1")
	again := e.waitHistory(t, func(x Job) bool { return x.ID != j.ID && x.Stage == StageReview })
	eventually(t, "the review", func() bool { return len(e.m.Reviews()) == 1 })
	done, err := e.m.ApproveReview(context.Background(), again.ID, nil)
	if err != nil || done.Stage != StageDone || len(importedOutputs(done)) != 2 {
		t.Fatalf("%v: %s %+v", err, done.Stage, done.Outputs)
	}
	if got := held(t, sonarr.item(79168)["path"].(string)); len(got) != 2 || !exists(j.Outputs[0].Path) || !exists(j.Outputs[1].Path) {
		t.Fatalf("sonarr holds %v", got)
	}
}

// Files that cannot be found do not close a review unless a person asked to
// rip them again, and the season keeps the episodes this disc was given.
func TestReripIsAsked(t *testing.T) {
	ctx := context.Background()
	e, _, _, j := heldFriends(t)
	edit := toTV
	edit.Labels = append(episodeLabels(1, 1, 2, 2), TitleLabel{TitleID: 0, Kind: LabelEpisode, Episode: 3, EpisodeEnd: 4, Rip: true})
	if _, err := e.m.ApproveReview(ctx, j.ID, &edit); err == nil || err.Error() != "file not found: title 0" || len(e.m.Reviews()) != 1 {
		t.Fatal(err)
	}
	edit.Rerip = true
	got, err := e.m.ApproveReview(ctx, j.ID, &edit)
	if err != nil || got.Stage != StageDiscarded {
		t.Fatalf("%v %s", err, got.Stage)
	}
	if n := e.st.NextEpisode("Friends", 1); n != 5 {
		t.Fatalf("next episode %d", n)
	}
	e.drv.insert("fp-friends", "FRIENDS_S1_D1")
	done := e.waitHistory(t, func(x Job) bool { return x.ID != j.ID && x.Stage.Terminal() })
	if picks := done.Selection.Picks; len(picks) != 3 || picks[2].Episode != 3 || picks[2].EpisodeEnd != 4 {
		t.Fatalf("picks %+v", picks)
	}
}

// Titles that nobody labelled are not saved as labels.
func TestSaidLabels(t *testing.T) {
	s := Job{Labels: []TitleLabel{{TitleID: 3, Kind: LabelExtra, Name: "Making of", Rip: true}, {TitleID: 4, Kind: LabelTrailer, Name: "Teaser"}},
		Selection: &selector.Selection{Picks: []selector.Pick{{Title: &makemkv.Title{ID: 1}}}}}
	got := saidLabels(s, []TitleLabel{{TitleID: 0, Kind: LabelMain, Rip: true}, {TitleID: 1, Kind: LabelExtra}, {TitleID: 2, Kind: LabelEpisode}, {TitleID: 3, Kind: LabelExtra}})
	want := []TitleLabel{{TitleID: 0, Kind: LabelMain, Rip: true}, {TitleID: 1, Kind: LabelSkip}, {TitleID: 3, Kind: LabelExtra, Name: "Making of"}, {TitleID: 4, Kind: LabelTrailer, Name: "Teaser"}}
	if !slices.Equal(got, want) {
		t.Fatalf("%+v", got)
	}
}

func asideName(p string) string {
	ext := filepath.Ext(p)
	return strings.TrimSuffix(p, ext) + " (2)" + ext
}

// A movie ripped as an extra by mistake, and moved next to a movie of Radarr's
// already, is imported as the movie after all.
func TestExtraWasTheMovie(t *testing.T) {
	for _, where := range []string{"_incoming/_extras/gotg/Right Movie (2001)/Featurettes/Title 0.mkv", "radarr/Right Movie (2001)/Featurettes/Title 0.mkv"} {
		e, app := twoFilms(t)
		dir := app.add(2, true)["path"].(string)
		file := filepath.Join(e.out, filepath.FromSlash(where))
		write(t, file, 4000)
		title := &makemkv.Title{ID: 0, Duration: 150 * time.Minute, Streams: []makemkv.Stream{{Type: "Video", VideoSize: "1920x1080"}}}
		j := Job{ID: "gotg", Fingerprint: "fp-gotg", Label: "GOTG3", DiscType: "Blu-ray disc", Stage: StageDone, StartedAt: time.Now(), FinishedAt: time.Now(),
			Identity: film("Right Movie", 2001, 2), Titles: []TitleSummary{{ID: 0, Duration: title.Duration}},
			Selection: &selector.Selection{Picks: []selector.Pick{{Title: title, Extra: "Featurettes"}}},
			Outputs:   []Output{{Path: file, Size: 4000, Extra: "Featurettes", Duration: title.Duration}}}
		if err := e.st.AppendHistory(historyRecord(j)); err != nil {
			t.Fatal(err)
		}
		if _, err := e.m.ApproveReview(context.Background(), "gotg", nil); err == nil {
			t.Fatal("an old button imports a finished disc")
		}
		edit := ReviewEdit{Kind: metadata.KindMovie, Title: "Right Movie", Year: 2001, TMDBID: 2, Labels: []TitleLabel{{TitleID: 0, Kind: LabelMain, Rip: true}}}
		done, err := e.m.ApproveReview(context.Background(), "gotg", &edit)
		if err != nil || done.Stage != StageDone || len(done.Outputs) != 1 || done.Outputs[0].Import != "imported" || done.Outputs[0].Extra != "" || len(done.Warnings) > 0 {
			t.Fatalf("%v: %s %+v %q", err, done.Stage, done.Outputs, done.Warnings)
		}
		if got := held(t, dir); len(got) != 1 || exists(file) || len(e.m.Reviews()) != 0 {
			t.Fatalf("radarr's folder has %v, reviews %d", got, len(e.m.Reviews()))
		}
	}
}

// Up to v0.27 a discarded disc went on as waiting for a review.
func TestOldDiscardsAreClosed(t *testing.T) {
	e := setup(t, movieInfo, fakeProvider{matrix()})
	add := func(id, fp string, stage Stage) {
		t.Helper()
		if err := e.st.AppendHistory(historyRecord(Job{ID: id, Fingerprint: fp, Stage: stage, Label: id, StartedAt: time.Now()})); err != nil {
			t.Fatal(err)
		}
		if err := e.st.MarkDisc(store.DiscRecord{Fingerprint: fp}); err != nil {
			t.Fatal(err)
		}
	}
	add("stuck", "fp1", StageReview)
	add("open", "fp2", StageReview)
	add("again", "fp3", StageReview)
	add("again-done", "fp3", StageDone)
	if err := e.st.SaveReview("open", Job{ID: "open"}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		e.m.closeOldReviews()
		for id, want := range map[string]Stage{"stuck": StageDiscarded, "open": StageReview, "again": StageDiscarded, "again-done": StageDone} {
			if j := e.recordOf(t, id); j.Stage != want {
				t.Fatalf("%s: %s", id, j.Stage)
			}
		}
		for fp, want := range map[string]bool{"fp1": false, "fp2": true, "fp3": true} {
			if _, known := e.st.Disc(fp); known != want {
				t.Fatalf("%s known: %v", fp, known)
			}
		}
	}
}
