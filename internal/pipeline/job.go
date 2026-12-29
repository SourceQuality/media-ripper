package pipeline

import (
	"fmt"
	"sync"
	"time"

	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/selector"
	"github.com/sourcequality/media-ripper/internal/udf"
)

// Stage is where a job is in the pipeline.
type Stage string

const (
	StageQueued      Stage = "queued"
	StageScanning    Stage = "scanning"
	StageIdentifying Stage = "identifying"
	StageSelecting   Stage = "selecting"
	StageRipping     Stage = "ripping"
	StagePostProcess Stage = "postprocessing"
	StageHandoff     Stage = "handoff"
	StageDelivering  Stage = "delivering"
	StageDone        Stage = "done"
	StageFailed      Stage = "failed"
	StageSkipped     Stage = "skipped"
	StageCancelled   Stage = "cancelled"
	// StageLabelling: scanned, the disc held in the drive while a person
	// labels its titles (mode manual).
	StageLabelling Stage = "labelling"
	// StageReview: delivered to staging, waiting for a person to confirm
	// the titles before Radarr/Sonarr import them. The drive is free.
	StageReview Stage = "review"
	// StageDiscarded: ended by a person without an import. The files are in
	// staging, and the disc is ripped again when it goes back in.
	StageDiscarded Stage = "discarded"
)

// Terminal reports whether the stage is final.
func (s Stage) Terminal() bool {
	switch s {
	case StageDone, StageFailed, StageSkipped, StageCancelled, StageReview, StageDiscarded:
		return true
	}
	return false
}

// LogLine is one entry in the job log shown in the UI.
type LogLine struct {
	Time    time.Time `json:"time"`
	Message string    `json:"message"`
}

// Output is one delivered file.
type Output struct {
	Path     string        `json:"path"`
	Size     int64         `json:"size"`
	TitleID  int           `json:"title_id"`
	Duration time.Duration `json:"duration"`
	// Extra is the library folder of a bonus title; extras are not handed
	// to Radarr/Sonarr but placed next to what they imported.
	Extra string `json:"extra,omitempty"`
	// RippedAs is the file name MakeMKV wrote ("title_t06.mkv").
	RippedAs string `json:"ripped_as,omitempty"`
	// Import is what Radarr/Sonarr did with the file: "imported", or
	// "not imported: <reason>". Empty when no app takes the files.
	// libraryKept or otherKept is a file that a person did not want imported.
	Import string `json:"import,omitempty"`
	// Library is what Radarr/Sonarr had in this file's place: why it was not
	// imported, or what it replaced. Quality is this file's own then.
	Library []AppFile `json:"library,omitempty"`
	Quality string    `json:"quality,omitempty"`
	// Lacks are this file's episodes that Library has not ("S01E02"): it is
	// not to be given up for Library.
	Lacks []string `json:"library_lacks,omitempty"`
	// Replace says that this file goes in the place of Library: a person
	// chose it, or it is the better one.
	Replace bool `json:"replace,omitempty"`
}

// Job tracks one disc from detection to eject. All exported fields are
// snapshotted under the mutex; use Snapshot() to read from other goroutines.
type Job struct {
	mu *sync.Mutex

	ID          string    `json:"id"`
	Drive       string    `json:"drive"`
	Fingerprint string    `json:"fingerprint,omitempty"`
	Label       string    `json:"label"`
	DiscType    string    `json:"disc_type,omitempty"`
	Stage       Stage     `json:"stage"`
	Message     string    `json:"message,omitempty"`
	Progress    float64   `json:"progress"` // 0..100 for the current step, -1 when indeterminate
	Overall     float64   `json:"overall"`  // 0..100 across all picks
	ETA         string    `json:"eta,omitempty"`
	StartedAt   time.Time `json:"started_at"`
	FinishedAt  time.Time `json:"finished_at,omitempty"`
	Elapsed     string    `json:"elapsed,omitempty"`
	DryRun      bool      `json:"dry_run,omitempty"`
	// Contribute marks a disc only scanned and kept for TheDiscDB, not
	// ripped (the drive's "TheDiscDB only" button).
	Contribute bool `json:"contribute,omitempty"`
	// Manual: the disc waits for a person to label its titles first.
	Manual bool `json:"manual,omitempty"`
	// Labels is what each title of the disc is, as a person labelled it
	// (or, while labelling, the guesses offered).
	Labels []TitleLabel `json:"labels,omitempty"`
	// Labelled: a person has decided on the labels.
	Labelled bool `json:"labelled,omitempty"`

	Identity  *metadata.Identity  `json:"identity,omitempty"`
	Selection *selector.Selection `json:"selection,omitempty"`
	Titles    []TitleSummary      `json:"titles,omitempty"`
	Outputs   []Output            `json:"outputs,omitempty"`
	Error     string              `json:"error,omitempty"`
	Warnings  []string            `json:"warnings,omitempty"`
	Ejected   bool                `json:"ejected,omitempty"`
	Log       []LogLine           `json:"log,omitempty"`
	Current   int                 `json:"current,omitempty"` // 1-based pick in progress
	Total     int                 `json:"total,omitempty"`   // number of picks
	// Backup is the full-disc copy, when one was made.
	Backup *Output `json:"backup,omitempty"`
	// Catalog names the catalogue entry the titles were taken from, and
	// how many scanned titles matched it exactly out of those compared.
	Catalog         string `json:"catalog,omitempty"`
	CatalogMatched  int    `json:"catalog_matched,omitempty"`
	CatalogCompared int    `json:"catalog_compared,omitempty"`
	// CatalogDisc is the catalogue release and disc this disc matched, for
	// box-set progress. It is kept when a person corrects the titles.
	CatalogDisc *CatalogDisc `json:"catalog_disc,omitempty"`
	// ContentHash is TheDiscDB's hash of the disc's video file sizes;
	// HashMatched says it equals the matched catalogue disc's.
	ContentHash string `json:"content_hash,omitempty"`
	HashMatched bool   `json:"hash_matched,omitempty"`
	// Verification says how far the titles can be trusted, for people.
	Verification string `json:"verification,omitempty"`
	// Activities are the steps moving data right now. A rip and the
	// delivery of an earlier title can run at the same time.
	Activities []Activity `json:"activities,omitempty"`
	// WaitingSpace: the next title does not fit in the workspace yet.
	WaitingSpace bool `json:"waiting_space,omitempty"`
	// PendingTitle is a person's correction waiting to be applied when the
	// copying is done ("The Matrix (1999)").
	PendingTitle string `json:"pending_title,omitempty"`
	// Part: the disc holds one part of a film that spans several.
	Part *DiscPart `json:"part,omitempty"`
	// Renumbered: its episodes got other numbers after an import that failed.
	// Sonarr may have some of the files under the old ones, so a file of the
	// same size does not say that it has the episode.
	Renumbered bool `json:"renumbered,omitempty"`

	cancel func()
	// titleChange is that correction; titleFixed is set once the titles are
	// final (the import has started), after which a correction is a re-import.
	titleChange *ReviewEdit
	titleFixed  bool
	// reripLeft: a correction needs the disc ripped again; this job's files
	// were not imported, and the disc still is to be ripped as corrected.
	reripLeft bool
	// restarting: cancelled to be ripped again under a correction, which is
	// no failure to report.
	restarting bool
	// discFiles is the disc's file inventory, saved with the job for the
	// disc manifest; not part of the snapshot (it can be long).
	discFiles []udf.File
	// ripping is set while titles are still being read from the disc and
	// earlier ones are remuxed and delivered alongside; their steps go to
	// the job log so the stage keeps showing the rip.
	ripping bool
	// driveLost: the drive vanished in the step under way (startReading). readFailed: the job failed reading the disc.
	// retryDisc: it failed with both, and the disc runs again.
	driveLost, readFailed, retryDisc bool
	// moved: its drive is back under another name, where it is to carry on.
	// removed: the disc was taken out before it was labelled. cancelled: a
	// person cancelled it.
	moved, removed, cancelled bool
	// cut is the job on this disc that a restart or a lost drive cut short,
	// until this one has got as far as the rip. again: the disc was ripped
	// before, and is to be ripped once more. carriedOn: there was such a job.
	cut              *Job
	again, carriedOn bool
	// port is where the drive is attached (drive.Port); it changes when the
	// drive is plugged in elsewhere.
	port string
	// ejectPending: an eject failed; the watcher tries again up to
	// maxEjectTries times.
	ejectPending bool
	ejectTries   int
	// counted: countDisc has run, before the job went on without its drive.
	counted bool
	// ahead: its season counts it already, before its files are in the library
	// (countAhead).
	ahead bool
	// record is its resume record.
	record *resume
	// held are the titles it has ripped into the workspace and not copied yet;
	// reserved is what the title being ripped takes there (waitForSpace).
	// rewriteWaits: post-processing waits for room there (waitToRewrite).
	// copiesLast: no title is copied before all are ripped, which they are not
	// yet (needsOCR).
	held     map[int]rippedTitle
	reserved int64
	// queued: it is carried on once the jobs before it are copied
	// (finishEjected).
	rewriteWaits, copiesLast, queued bool
	// atApp: only Radarr or Sonarr is at work on it, or keeps it waiting. The
	// import is marked pending, so a restart carries on with it.
	atApp bool
	// retried: the library is back and the kept rips are copied one after the
	// other, this one now (retryFailedDeliveries).
	retried bool
	// copyWaiting: a title is waiting for another job's copy to finish.
	copyWaiting bool
	// view is the title being ripped, for the live picture.
	view *ripView
	rt   *runtime
}

// CatalogDisc identifies a disc within a catalogued release.
type CatalogDisc struct {
	Kind    string `json:"kind"` // movie | series
	Title   string `json:"title"`
	Year    int    `json:"year,omitempty"`
	Release string `json:"release"`
	Index   int    `json:"index"`
	Name    string `json:"name"`
	Slug    string `json:"slug"`
}

// Activity is one data-moving step in progress, with its throughput.
type Activity struct {
	Kind       string  `json:"kind"` // rip | remux | copy
	Item       string  `json:"item"` // "S01E03", "title 2"
	Done       int64   `json:"done"`
	Total      int64   `json:"total,omitempty"` // 0 when the final size is unknown
	Percent    float64 `json:"percent"`         // -1 when unknown
	Speed      float64 `json:"speed"`           // bytes per second over the last few seconds
	ETASeconds int64   `json:"eta_seconds,omitempty"`
}

// track reports progress of one activity; done and total are bytes. It
// returns the speed and ETA so callers can mirror them elsewhere.
func (j *Job) track(m *meter, kind, item string, done, total int64) (float64, time.Duration) {
	speed, eta := m.add(done, total)
	a := Activity{Kind: kind, Item: item, Done: done, Total: total, Percent: -1, Speed: speed, ETASeconds: int64(eta / time.Second)}
	if total > 0 {
		a.Percent = float64(done) / float64(total) * 100
		if a.Percent > 100 {
			a.Percent = 100
		}
	}
	j.set(func(j *Job) {
		for i := range j.Activities {
			if j.Activities[i].Kind == kind {
				j.Activities[i] = a
				return
			}
		}
		j.Activities = append(j.Activities, a)
	})
	return speed, eta
}

// untrack removes a finished activity.
func (j *Job) untrack(kind string) {
	j.set(func(j *Job) {
		out := j.Activities[:0]
		for _, a := range j.Activities {
			if a.Kind != kind {
				out = append(out, a)
			}
		}
		j.Activities = out
	})
}

// TitleSummary is a compact view of a scanned title for the UI and history.
type TitleSummary struct {
	ID        int           `json:"id"`
	Duration  time.Duration `json:"duration"`
	Chapters  int           `json:"chapters"`
	Size      string        `json:"size,omitempty"`
	SizeBytes int64         `json:"size_bytes,omitempty"`
	Audio     int           `json:"audio"`
	Subtitles int           `json:"subtitles"`
	Video     string        `json:"video,omitempty"`
	Source    string        `json:"source,omitempty"`
}

func summarize(d *makemkv.Disc) []TitleSummary {
	var out []TitleSummary
	for _, t := range d.Titles {
		s := TitleSummary{ID: t.ID, Duration: t.Duration, Chapters: t.Chapters, Size: t.Size, SizeBytes: t.SizeBytes, Audio: t.AudioCount(), Subtitles: t.SubtitleCount(), Source: t.SourceFile}
		if v := t.Video(); v != nil {
			s.Video = v.VideoSize
		}
		out = append(out, s)
	}
	return out
}

// lastJob keeps job ids apart: two drives polled on the same tick can start
// their jobs within the same millisecond, and the id is the start time.
var lastJob struct {
	sync.Mutex
	at time.Time
}

func jobStart() time.Time {
	lastJob.Lock()
	defer lastJob.Unlock()
	now := time.Now().Truncate(time.Millisecond)
	if !now.After(lastJob.at) {
		now = lastJob.at.Add(time.Millisecond)
	}
	lastJob.at = now
	return now
}

func newJob(drive string, rt *runtime) *Job {
	now := jobStart()
	return &Job{
		mu:        &sync.Mutex{},
		rt:        rt,
		ID:        now.Format("20060102-150405") + "-" + fmt.Sprintf("%03d", now.Nanosecond()/1e6),
		Drive:     drive,
		Stage:     StageQueued,
		StartedAt: now,
		Progress:  -1,
	}
}

// reading reports whether a job's disc is being read, or about to be.
func (j *Job) reading() bool {
	switch j.Stage {
	case StageQueued, StageScanning, StageIdentifying, StageSelecting, StageRipping:
		return !j.Ejected
	}
	return false
}

const maxLog = 300

func (j *Job) logf(format string, args ...any) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Log = append(j.Log, LogLine{Time: time.Now(), Message: fmt.Sprintf(format, args...)})
	if len(j.Log) > maxLog {
		j.Log = j.Log[len(j.Log)-maxLog:]
	}
}

func (j *Job) warn(msg string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Warnings = append(j.Warnings, msg)
}

func (j *Job) set(fn func(j *Job)) {
	j.mu.Lock()
	defer j.mu.Unlock()
	fn(j)
}

// stepStage sets the stage for a remux or delivery step, or only logs it
// while a rip of a later title is still running.
// currentID reads the id safely: a job carrying on an earlier attempt takes
// over its id while the UI may be looking it up.
func (j *Job) currentID() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.ID
}

func (j *Job) stepStage(s Stage, msg string) {
	j.mu.Lock()
	ripping := j.ripping
	j.mu.Unlock()
	if ripping {
		j.logf("%s", msg)
		return
	}
	j.setStage(s, msg)
}

func (j *Job) setStage(s Stage, msg string) {
	j.set(func(j *Job) {
		j.Stage = s
		j.Message = msg
		j.Progress = -1
		j.ETA = ""
		if s.Terminal() {
			j.Activities = nil
			j.FinishedAt = time.Now()
			j.Elapsed = j.FinishedAt.Sub(j.StartedAt).Round(time.Second).String()
		}
	})
}

// Snapshot returns a copy safe to serialise.
func (j *Job) Snapshot() Job {
	j.mu.Lock()
	defer j.mu.Unlock()
	c := Job{
		ID: j.ID, Drive: j.Drive, Fingerprint: j.Fingerprint, Label: j.Label, DiscType: j.DiscType,
		Stage: j.Stage, Message: j.Message, Progress: j.Progress, Overall: j.Overall, ETA: j.ETA,
		StartedAt: j.StartedAt, FinishedAt: j.FinishedAt, Elapsed: j.Elapsed, DryRun: j.DryRun, Contribute: j.Contribute, Manual: j.Manual, Labelled: j.Labelled,
		Identity: j.Identity, Selection: j.Selection, Error: j.Error, Current: j.Current, Total: j.Total, Ejected: j.Ejected, Catalog: j.Catalog, CatalogDisc: j.CatalogDisc, Backup: j.Backup,
		CatalogMatched: j.CatalogMatched, CatalogCompared: j.CatalogCompared, ContentHash: j.ContentHash, HashMatched: j.HashMatched,
		PendingTitle: j.PendingTitle, Part: j.Part, titleChange: j.titleChange, cut: j.cut, again: j.again, restarting: j.restarting, readFailed: j.readFailed, moved: j.moved, removed: j.removed, cancelled: j.cancelled, Renumbered: j.Renumbered,
		WaitingSpace: j.WaitingSpace, record: j.record, ahead: j.ahead,
	}
	c.Warnings = append([]string(nil), j.Warnings...)
	c.Activities = append([]Activity(nil), j.Activities...)
	c.Verification = verification(c)
	if !c.Stage.Terminal() {
		c.Elapsed = time.Since(j.StartedAt).Round(time.Second).String()
	}
	c.Titles = append([]TitleSummary(nil), j.Titles...)
	c.Labels = append([]TitleLabel(nil), j.Labels...)
	c.Outputs = append([]Output(nil), j.Outputs...)
	c.Log = append([]LogLine(nil), j.Log...)
	c.mu = nil
	return c
}
