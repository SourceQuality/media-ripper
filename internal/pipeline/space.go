package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/drive"
	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/postprocess"
	"github.com/sourcequality/media-ripper/internal/selector"
)

// spaceFunc reports the bytes an unprivileged user may still write on the
// filesystem holding path, and the filesystem's device id.
type spaceFunc func(path string) (free int64, dev uint64, err error)

// diskSpace is the real spaceFunc.
func diskSpace(path string) (free int64, dev uint64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	var s syscall.Stat_t
	if err := syscall.Stat(path, &s); err != nil {
		return 0, 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), uint64(s.Dev), nil
}

// spaceMargin covers container overhead.
const spaceMargin = 1.05

// withMargin is the space a title is expected to take.
func withMargin(size int64) int64 { return int64(float64(size) * spaceMargin) }

// checkSpace decides, before anything is read from the disc, whether the
// workspace and the library can take the titles still to rip and deliver.
// It returns an error to stop the job and a warning to log and carry on:
// titles are delivered while later ones rip, which frees the workspace as
// it goes, so only room for the largest title is strictly needed there.
// backupBytes is the size of a full-disc copy, written to the library.
// others is what other discs' jobs do: their files leave the workspace in
// time (waitForSpace), and take their room in the library. With copiesLast
// this disc's own files leave it only once all of them are ripped.
func checkSpace(workDir, library string, sel *selector.Selection, rs *resume, backupBytes int64, others usage, copiesLast bool, diskSpace spaceFunc) (warning string, err error) {
	coming := others.takes + others.gives
	var toRip, largest, toDeliver int64
	toDeliver = withMargin(backupBytes)
	for _, p := range sel.Picks {
		size := withMargin(p.Title.SizeBytes)
		if _, ok := rs.delivered(p.Title.ID); ok {
			continue
		}
		toDeliver += size
		if _, ok := rs.ripped(p.Title.ID); ok {
			if !copiesLast {
				coming += p.Title.SizeBytes
			}
			continue
		}
		toRip += size
		if size > largest {
			largest = size
		}
	}
	if toDeliver == 0 {
		return "", nil
	}
	wsFree, wsDev, err := diskSpace(workDir)
	if err != nil {
		return "", nil // cannot tell; the rip itself will fail loudly if full
	}
	libFree, libDev, libErr := diskSpace(library)
	same := libErr == nil && libDev == wsDev
	if same {
		coming = 0 // a copy is only a rename
	}
	if copiesLast && wsFree+coming < toRip {
		return "", fmt.Errorf("working folder %s has %s free, all titles need %s", workDir, gb(wsFree), gb(toRip))
	}
	if wsFree+coming < largest {
		return "", noSpace(workDir, wsFree, largest)
	}
	if wsFree < toRip {
		warning = fmt.Sprintf("working folder has %s free for %s of titles", gb(wsFree), gb(toRip))
	}
	if libErr != nil || same && backupBytes == 0 {
		// Same filesystem: delivery renames, the workspace check covers it.
		return warning, nil
	}
	if !same {
		toDeliver += others.copies
	}
	if libFree < toDeliver {
		return "", fmt.Errorf("library %s has %s free, %s needed", library, gb(libFree), gb(toDeliver))
	}
	return warning, nil
}

func noSpace(dir string, free, need int64) error {
	return fmt.Errorf("working folder %s has %s free, largest title needs %s", dir, gb(free), gb(need))
}

// While one disc's files are copied, the next disc is ripped. Both need room
// in the workspace, and when there is not enough the rip waits for the copies.

var (
	// spaceEvery is how often a rip that waits looks for room.
	spaceEvery = 5 * time.Second
	// spaceGrace is how long nothing may be about to make room before the
	// rip gives up: a failed copy is only tried again a moment after the
	// library is back, and that the library is away shows after a minute.
	spaceGrace = 2 * time.Minute
)

// errCopyFailed says that the job's own copy failed while its rip waited.
var errCopyFailed = errors.New("copy failed")

// rippedTitle is a ripped title in the workspace.
type rippedTitle struct {
	size int64
	// rewrite: a second file as large is still to be written next to it.
	rewrite bool
}

// hold notes that a title is ripped and takes room until letGo. processed: its
// second file has been made of it already.
func (j *Job) hold(t *makemkv.Title, processed bool) {
	rewrite := !processed && postprocess.Rewrites(postOptions(j.rt.cfg))
	j.set(func(j *Job) {
		if j.held == nil {
			j.held = map[int]rippedTitle{}
		}
		j.held[t.ID] = rippedTitle{t.SizeBytes, rewrite}
		j.reserved = 0
	})
}

// holdRips is hold for the titles a job has ripped before a restart.
func (j *Job) holdRips(rs *resume) {
	for _, p := range j.Snapshot().Selection.Picks {
		if _, ok := rs.ripped(p.Title.ID); ok {
			j.hold(p.Title, rs.processed(p.Title.ID))
		}
	}
}

func (j *Job) processed(titleID int) {
	j.set(func(j *Job) {
		if h, ok := j.held[titleID]; ok {
			j.held[titleID] = rippedTitle{size: h.size}
		}
	})
}

func (j *Job) letGo(titleID int) {
	j.set(func(j *Job) { delete(j.held, titleID) })
}

// usage is what jobs do with the disks from here on: the room they are about
// to take in the workspace, what they give back of what they have there now,
// and what they still copy to the library. rewrites is the part of takes that
// is for a second file next to a ripped title.
type usage struct{ takes, gives, copies, rewrites int64 }

func (j *Job) usage() (u usage) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.Stage.Terminal() {
		return u
	}
	done := map[string]int64{}
	for _, a := range j.Activities {
		done[a.Kind] = a.Done
	}
	var rewrite int64 // one title at a time
	for _, h := range j.held {
		u.gives += h.size
		u.copies += h.size
		if h.rewrite {
			rewrite = max(rewrite, h.size)
		}
	}
	if rewrite > 0 {
		u.rewrites = max(0, rewrite-done["remux"])
		u.takes += u.rewrites
		u.gives += done["remux"]
	}
	if j.reserved > 0 {
		u.takes += max(0, j.reserved-done["rip"])
		u.gives += done["rip"]
		u.copies += j.reserved
	}
	u.copies = max(0, u.copies-done["copy"])
	return u
}

// usage sums that up over the jobs at work, without the one given.
func (m *Manager) usage(except *Job) (sum usage) {
	for _, j := range m.jobsAtWork() {
		if j != except {
			u := j.usage()
			sum.takes, sum.gives, sum.copies = sum.takes+u.takes, sum.gives+u.gives, sum.copies+u.copies
			sum.rewrites += u.rewrites
		}
	}
	return sum
}

// stuck reports whether a job's files stay in the workspace until it gets more
// room there.
func (j *Job) stuck() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.queued || j.rewriteWaits || j.copiesLast && j.WaitingSpace
}

// waitForSpace waits until the workspace has room for a title, and reserves
// it: other discs' files leave it as they are copied, and so do the earlier
// titles of this disc. It gives up when nothing is going to make that room.
// failed is the error of the job's own copies. waited is whether it had to.
func (m *Manager) waitForSpace(ctx context.Context, job *Job, t *makemkv.Title, workDir string, failed func() error) (waited bool, err error) {
	need := withMargin(t.SizeBytes)
	defer job.set(func(j *Job) { j.WaitingSpace = false })
	var hopeless time.Time
	for {
		free, ok := m.reserve(job, need, workDir)
		if ok {
			return waited, nil
		}
		if m.roomComing(job, need-free, false) {
			hopeless = time.Time{}
		} else if hopeless.IsZero() {
			hopeless = time.Now()
		} else if time.Since(hopeless) > spaceGrace {
			return waited, fmt.Errorf("not enough space: %w", noSpace(workDir, free, need))
		}
		job.set(func(j *Job) {
			j.WaitingSpace = true
			j.Stage, j.Progress, j.ETA = StageRipping, -1, ""
			j.Message = fmt.Sprintf("waiting for disk space: %s free, %s needed", gb(free), gb(need))
		})
		if !waited {
			job.logf("waiting for disk space: %s free in the working folder, title %d needs %s", gb(free), t.ID, gb(need))
		}
		waited = true
		select {
		case <-ctx.Done():
			return waited, ctx.Err()
		case <-time.After(spaceEvery):
		}
		if failed() != nil {
			return waited, errCopyFailed
		}
	}
}

// stillIn checks, after a wait of maybe hours, that the drive still has the
// job's disc: one that was switched off and on again has unlocked its tray.
func stillIn(d drive.Drive, job *Job) error {
	if fp, _, err := d.Fingerprint(); err == nil && fp != job.Fingerprint {
		job.set(func(j *Job) { j.Ejected = true }) // the one in the drive is the next one
		return errors.New("disc was replaced while waiting for disk space, reinsert it")
	}
	_ = d.Lock(true)
	return nil // a drive that does not answer fails the rip, and is waited for
}

// reserve sets the room for a title aside for job, unless what is free, less
// what others are about to take of it, is not enough. An unknown amount is.
func (m *Manager) reserve(job *Job, need int64, workDir string) (free int64, ok bool) {
	m.spaceMu.Lock()
	defer m.spaceMu.Unlock()
	free, _, err := m.space(workDir)
	if err != nil {
		return 0, true // the rip itself will fail loudly if full
	}
	if free = max(0, free-m.usage(nil).takes); free < need {
		return free, false
	}
	job.set(func(j *Job) { j.reserved = need })
	return free, true
}

// waitToRewrite waits until the workspace has room for the second file that
// post-processing makes of a title. It does not give up, as that file can turn
// out smaller: when nothing is about to make room, it is tried.
func (m *Manager) waitToRewrite(ctx context.Context, job *Job, pick selector.Pick, file string) error {
	if !postprocess.Rewrites(postOptions(job.rt.cfg)) {
		return nil
	}
	st, err := os.Stat(file)
	if err != nil {
		return err
	}
	need := max(st.Size(), pick.Title.SizeBytes)
	defer job.set(func(j *Job) {
		if j.rewriteWaits = false; !j.ripping {
			j.WaitingSpace = false
		}
	})
	for logged := false; ; logged = true {
		free, ok := m.mayRewrite(job, need, filepath.Dir(file))
		if ok {
			return nil
		}
		wait := fmt.Sprintf("waiting for disk space: %s free, %s needed", gb(free), gb(need))
		if !logged {
			job.logf("processing %s: %s", pickName(pick), wait)
		}
		job.set(func(j *Job) {
			if !j.ripping { // else the rip says what it is doing
				j.Stage, j.Message, j.Progress, j.ETA, j.WaitingSpace = StagePostProcess, wait, -1, "", true
			}
		})
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(spaceEvery):
		}
	}
}

// mayRewrite reports whether a job may write its second file now. Jobs that
// wait for that too have not taken their room yet.
func (m *Manager) mayRewrite(job *Job, need int64, workDir string) (free int64, ok bool) {
	m.spaceMu.Lock()
	defer m.spaceMu.Unlock()
	free, _, err := m.space(workDir)
	if err != nil {
		return 0, true
	}
	for _, j := range m.jobsAtWork() {
		u := j.usage()
		free -= u.takes
		if j == job || j.stuck() {
			free += u.rewrites
		}
	}
	free = max(0, free)
	ok = free >= need || !m.roomComing(job, 1, true)
	job.set(func(j *Job) { j.rewriteWaits = !ok })
	return free, ok
}

// roomComing reports whether the workspace will have this much more room once
// the jobs at work have copied their files. While the library is away, that
// includes the rips kept for it to come back. With rewrite, job's own files
// stay until it has the room.
func (m *Manager) roomComing(job *Job, more int64, rewrite bool) bool {
	cfg := job.rt.cfg
	_, ws, err := m.space(workDir(cfg, job))
	if err != nil {
		return false
	}
	_, lib, err := m.spaceOf(cfg)(cfg.Output.Path)
	same := err == nil && lib == ws
	var coming int64
	moving := false
	for _, j := range m.jobsAtWork() {
		if j == job && (rewrite || j.lastCopies()) {
			continue
		}
		u := j.usage()
		room := u.takes // it is given back in the end too
		if !same {      // else a copy is only a rename
			room += u.gives
		}
		coming += room
		moving = moving || room > 0 && !j.stuck()
	}
	if !moving { // each waits for the others
		coming = 0
	}
	if coming >= more {
		return true
	}
	retried := false
	job.set(func(j *Job) { retried = j.retried })
	if retried { // the other kept rips are copied after it
		return false
	}
	return m.keptForLater() && coming+m.keptBytes(job) >= more
}

// lastCopies reports whether nothing of a job is copied before all its titles
// are ripped, which they are not yet.
func (j *Job) lastCopies() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.copiesLast
}

// keptForLater reports whether the rips that failed copies have left are going
// to be copied without anyone asking: the library is away, or just back.
func (m *Manager) keptForLater() bool {
	library := m.storage.get()
	return library.State != "" && !library.OK() || m.redelivering.Load()
}

// spaceOf is space for the workspace and the library, which can be on a share
// that does not answer.
func (m *Manager) spaceOf(cfg *config.Config) spaceFunc {
	return func(path string) (int64, uint64, error) {
		if path != cfg.Output.Path {
			return m.space(path)
		}
		var free int64
		var dev uint64
		var err error
		if !m.lookAtLibrary(func() { free, dev, err = m.space(path) }) {
			return 0, 0, errors.New("no answer")
		}
		return free, dev, err
	}
}

// keptBytes is the size of the rips that failed copies have left in the
// workspace.
func (m *Manager) keptBytes(job *Job) (sum int64) {
	dir := job.rt.cfg.RipDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	for _, e := range entries {
		st, ok := readResumeState(filepath.Join(dir, e.Name()))
		if !ok || st.Interrupted || st.Fingerprint == job.Fingerprint {
			continue
		}
		for _, t := range st.Titles {
			file, _ := t.file()
			if f, err := os.Stat(file); err == nil {
				sum += f.Size()
			}
		}
	}
	return sum
}

func gb(n int64) string { return fmt.Sprintf("%.1f GB", float64(n)/1e9) }
