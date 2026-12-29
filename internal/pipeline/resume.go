package pipeline

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sourcequality/media-ripper/internal/config"
)

// resumeFile records, per disc, which titles are ripped into the workspace
// and which are already delivered. It lives in the disc's workspace.
const resumeFile = "resume.json"

type resumeState struct {
	Fingerprint string                `json:"fingerprint"`
	Label       string                `json:"label,omitempty"`
	Updated     time.Time             `json:"updated"`
	Titles      map[int]*resumedTitle `json:"titles"`
	// JobID and Started identify the attempt; one cut short by a restart
	// (Interrupted) is carried on under the same id.
	JobID       string    `json:"job_id,omitempty"`
	Started     time.Time `json:"started,omitempty"`
	Interrupted bool      `json:"interrupted,omitempty"`
	// TitleChange is a correction to that attempt's title that was still to
	// be applied when it ended.
	TitleChange *ReviewEdit `json:"title_change,omitempty"`
	// Importing: every title was delivered and the import had begun, so it
	// goes on from the saved job, whose files may have been renamed or joined
	// since they were delivered.
	Importing bool `json:"importing,omitempty"`
	// TitleCard: that attempt has looked for the title card (ocrIdentify), so
	// the disc is not needed for it.
	TitleCard bool `json:"title_card,omitempty"`
}

type resumedTitle struct {
	// Ripped is the MakeMKV output in the workspace, once the rip succeeded.
	Ripped string `json:"ripped,omitempty"`
	// Processed is the file that post-processing has made of it, when that is
	// another one. Ripped is gone then.
	Processed string `json:"processed,omitempty"`
	// Placed is Delivered as it will be, saved just before the file gets its
	// name in the library. Copied: the file is complete there, else it is moved
	// from the workspace.
	Placed *Output `json:"placed,omitempty"`
	Copied bool    `json:"copied,omitempty"`
	// Delivered is where the title went in the library or staging folder.
	Delivered *Output `json:"delivered,omitempty"`
}

// resumeFileMu lets one at a time read and change a resume record. The copy of
// a title can finish while a stop flags the record; without this, whichever
// wrote last would undo the other, and a title that is in the library already
// would be ripped and copied again.
var resumeFileMu sync.Mutex

// resume tracks one job's progress on disk so a later attempt on the same
// disc can pick up where this one stopped. Safe for concurrent use by the
// ripper and the delivery worker.
type resume struct {
	mu    sync.Mutex
	dir   string
	state resumeState
}

// workDir is the job's workspace: one folder per disc so a retry finds the
// titles an earlier attempt ripped.
func workDir(cfg *config.Config, job *Job) string {
	name := job.Fingerprint
	if name == "" || strings.ContainsAny(name, `/\.`) {
		name = job.ID
	}
	return filepath.Join(cfg.RipDir(), name)
}

// openResume loads the record in dir, or starts a fresh one when there is
// none, it belongs to another disc, or resume is off.
func openResume(dir string, job *Job, enabled bool) *resume {
	r := &resume{dir: dir, state: resumeState{Fingerprint: job.Fingerprint, Label: job.Label, Titles: map[int]*resumedTitle{}}}
	if !enabled {
		return r
	}
	data, err := os.ReadFile(filepath.Join(dir, resumeFile))
	if err != nil {
		return r
	}
	var st resumeState
	if json.Unmarshal(data, &st) != nil || st.Fingerprint != job.Fingerprint || st.Titles == nil {
		return r
	}
	r.state = st
	return r
}

// resumable reports whether anything usable was carried over.
func (r *resume) resumable() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.state.Titles) > 0
}

// delivered returns the earlier delivery of a title if the file is still
// there at its recorded size.
func (r *resume) delivered(titleID int) (Output, bool) {
	out, ok := r.recorded(titleID)
	if !ok {
		return Output{}, false
	}
	st, err := os.Stat(out.Path)
	if err != nil || st.Size() != out.Size {
		return Output{}, false
	}
	return out, true
}

// recorded is delivered without a look at the library, which can be on a
// share that does not answer.
func (r *resume) recorded(titleID int) (Output, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t := r.state.Titles[titleID]
	if t == nil {
		return Output{}, false
	}
	if t.Delivered != nil {
		return *t.Delivered, true
	}
	if left, _ := t.file(); t.Placed != nil && (t.Copied || left == "") {
		return *t.Placed, true // the job ended before it could say so
	}
	return Output{}, false
}

// cutOff is the name that a title's copy was to get which did not complete.
func (r *resume) cutOff(titleID int) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t := r.state.Titles[titleID]; t != nil && t.Placed != nil && !t.Copied {
		return t.Placed.Path
	}
	return ""
}

// ripped returns an earlier rip of a title if the file is still there.
func (r *resume) ripped(titleID int) (string, bool) {
	r.mu.Lock()
	file, _ := r.state.Titles[titleID].file()
	r.mu.Unlock()
	return file, file != ""
}

// file is the title's file in the workspace, "" when it is not there, and
// whether it has been post-processed.
func (t *resumedTitle) file() (path string, processed bool) {
	if t == nil {
		return "", false
	}
	for _, f := range []string{t.Processed, t.Ripped} {
		if f == "" {
			continue
		}
		if st, err := os.Stat(f); err == nil && st.Size() > 0 {
			return f, f == t.Processed
		}
	}
	return "", false
}

// processed reports whether a title's file, as ripped returns it, has been
// post-processed.
func (r *resume) processed(titleID int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, done := r.state.Titles[titleID].file()
	return done
}

// rippedAs is the name MakeMKV gave the title's file.
func (r *resume) rippedAs(titleID int, file string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t := r.state.Titles[titleID]; t != nil && t.Ripped != "" {
		file = t.Ripped
	}
	return filepath.Base(file)
}

func (r *resume) markRipped(titleID int, file string) error {
	return r.update(titleID, func(t *resumedTitle) { *t = resumedTitle{Ripped: file} })
}

func (r *resume) markProcessed(titleID int, file string) error {
	return r.update(titleID, func(t *resumedTitle) { t.Processed = file })
}

func (r *resume) markPlaced(titleID int, out Output, copied bool) error {
	return r.update(titleID, func(t *resumedTitle) { t.Placed, t.Copied = &out, copied })
}

func (r *resume) markDelivered(titleID int, out Output) error {
	return r.update(titleID, func(t *resumedTitle) { *t = resumedTitle{Delivered: &out} })
}

// restarted returns the id and start of an attempt that a restart cut
// short, which this attempt continues.
func (r *resume) restarted() (string, time.Time, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state.JobID, r.state.Started, r.state.Interrupted && r.state.JobID != ""
}

// begin records the attempt now running, so the workspace is kept for it
// from the start (not only once a title is ripped).
func (r *resume) begin(jobID string, started time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.state.TitleCard = r.state.TitleCard && r.state.JobID == jobID
	r.state.JobID, r.state.Started, r.state.Interrupted, r.state.Importing = jobID, started, false, false
	return r.saveLocked()
}

func (r *resume) markTitleCard() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.state.TitleCard = true
	return r.saveLocked()
}

// keep marks the attempt as one to carry on at the next start, though it is
// not over: its disc is out, so nothing else would. title is a correction
// still to be applied.
func (r *resume) keep(title *ReviewEdit) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.state.Interrupted, r.state.TitleChange = true, title
	return r.saveLocked()
}

func (r *resume) update(titleID int, fn func(t *resumedTitle)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	t := r.state.Titles[titleID]
	if t == nil {
		t = &resumedTitle{}
		r.state.Titles[titleID] = t
	}
	fn(t)
	return r.saveLocked()
}

func (r *resume) saveLocked() error {
	resumeFileMu.Lock()
	defer resumeFileMu.Unlock()
	r.state.Updated = time.Now()
	data, err := json.MarshalIndent(r.state, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(r.dir, resumeFile+".tmp")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write resume state: %w", err)
	}
	return os.Rename(tmp, filepath.Join(r.dir, resumeFile))
}

// staleWorkspace reports whether a workspace left from an earlier run should
// be removed at startup: it has no resume record, or one older than maxAge.
func staleWorkspace(dir string, resumeOn bool, maxAge time.Duration, now time.Time) bool {
	if !resumeOn {
		return true
	}
	data, err := os.ReadFile(filepath.Join(dir, resumeFile))
	if errors.Is(err, os.ErrNotExist) || err != nil {
		return true
	}
	var st resumeState
	if json.Unmarshal(data, &st) != nil {
		return true
	}
	return now.Sub(st.Updated) > maxAge
}
