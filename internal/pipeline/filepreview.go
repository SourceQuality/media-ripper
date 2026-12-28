package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Once a title is ripped, its still and its preview are made from the file.
// That needs no disc and no drive, and works for DVDs, 4K and lone clips
// too. Every read runs at the lowest priority: another disc may be ripping.

const (
	// maxPlaying is how many files are converted for a browser at a time.
	maxPlaying = 2
	// playWait is how long a preview waits for one of the others to end:
	// a jump to another place starts the new one before the old one stops.
	playWait = 5 * time.Second
)

// lowPriority puts a started command, with all it starts, behind anything
// else that wants the processor or the disks.
func lowPriority(cmd *exec.Cmd) {
	const whoGroup, classIdle = 2, 3 << 13 // of ioprio_set(2)
	pid := cmd.Process.Pid
	_ = syscall.Setpriority(syscall.PRIO_PGRP, pid, 19)
	_, _, _ = syscall.Syscall(syscall.SYS_IOPRIO_SET, whoGroup, uintptr(pid), classIdle)
}

// review returns a job held for a person, as it was saved.
func (m *Manager) review(id string) (Job, bool) {
	raw, ok := m.deps.Store.Review(id)
	var j Job
	return j, ok && json.Unmarshal(raw, &j) == nil
}

// rippedFile finds what a title of a disc was ripped to. held says the
// disc waits for a person to check its titles.
func (m *Manager) rippedFile(id string, titleID int) (o Output, uhd, held bool, err error) {
	j, held := m.review(id)
	if !held {
		var ok bool
		if j, ok = m.Record(id); !ok {
			return o, false, false, errors.New("disc not found")
		}
	}
	o = outputOf(j, titleID)
	if o.Path == "" {
		return o, false, held, errors.New("title not ripped yet")
	}
	var st fs.FileInfo
	var missing error
	if !m.lookAtLibrary(func() { st, missing = os.Stat(o.Path) }) {
		return o, false, held, errors.New("library folder is not responding")
	}
	switch {
	case errors.Is(missing, fs.ErrNotExist) && o.Import == "imported":
		return o, false, held, errors.New("file already moved to the library")
	case errors.Is(missing, fs.ErrNotExist) && o.Import == libraryKept:
		return o, false, held, errors.New("rip was deleted, library file kept")
	case missing != nil:
		return o, false, held, fmt.Errorf("cannot read file: %w", missing)
	case !st.Mode().IsRegular():
		return o, false, held, fmt.Errorf("%s is not a file", o.Path)
	}
	for _, t := range j.Titles {
		if t.ID == titleID {
			uhd = is4K(t)
			if o.Duration <= 0 {
				o.Duration = t.Duration
			}
		}
	}
	return o, uhd, held, nil
}

// outputOf returns the file of a title, or nothing. A film put together
// from several discs also lists files of the other discs, whose titles have
// numbers of their own: extras, and parts that are not joined.
func outputOf(j Job, titleID int) Output {
	extra := false
	if j.Selection != nil {
		for _, p := range j.Selection.Picks {
			extra = extra || p.Title.ID == titleID && p.Extra != ""
		}
	}
	var fits, other []Output
	for _, o := range j.Outputs {
		switch {
		case o.TitleID != titleID:
		case (o.Extra != "") == extra:
			fits = append(fits, o)
		default:
			other = append(other, o)
		}
	}
	if j.Part != nil && !extra && j.Part.Number >= 1 && j.Part.Number <= len(fits) {
		return fits[j.Part.Number-1]
	}
	return append(append(fits, other...), Output{})[0]
}

// fileInput is an ffmpeg input option for a path: "file:" keeps a name
// with a colon in it from being read as a protocol.
func fileInput(path string) string { return "file:" + path }

// fileThumbnail is a still from a ripped file, kept while the disc waits
// to be checked.
func (m *Manager) fileThumbnail(ctx context.Context, id string, titleID, place int) ([]byte, error) {
	if err := m.PicturesAvailable(); err != nil {
		return nil, err
	}
	o, _, held, err := m.rippedFile(id, titleID)
	if err != nil {
		return nil, err
	}
	ctx, done, err := m.readFiles(ctx, id)
	if err != nil {
		return nil, err
	}
	defer done()
	// One at a time: a page asks for all of them at once.
	select {
	case m.stillSlot <- struct{}{}:
		defer func() { <-m.stillSlot }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if b, err := os.ReadFile(m.thumbFile(id, titleID, place)); err == nil {
		return b, nil // made while this waited
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	jpg, err := still(func(args ...string) *exec.Cmd { return m.ffmpegCmd(ctx, args...) }, lowPriority, stillWidth,
		"-ss", seconds(time.Duration(float64(o.Duration)*stillPlaces[place])), "-i", fileInput(o.Path))
	if err != nil {
		return nil, err
	}
	if held {
		m.keepStill(id, titleID, place, jpg)
	}
	return jpg, nil
}

// filePreview streams a ripped file, from start.
func (m *Manager) filePreview(ctx context.Context, id string, titleID int, start time.Duration, w io.Writer) error {
	if err := m.PicturesAvailable(); err != nil {
		return err
	}
	o, uhd, _, err := m.rippedFile(id, titleID)
	if err != nil {
		return err
	}
	ctx, done, err := m.readFiles(ctx, id)
	if err != nil {
		return err
	}
	defer done()
	wait := time.NewTimer(playWait)
	defer wait.Stop()
	select {
	case m.playSlots <- struct{}{}:
		defer func() { <-m.playSlots }()
	case <-ctx.Done():
		return ctx.Err()
	case <-wait.C:
		return fmt.Errorf("limit of %d previews reached, close one first", maxPlaying)
	}
	return m.stream(ctx, m.ffmpegCmd(ctx, streamArgs(uhd, "-ss", seconds(start), "-i", fileInput(o.Path))...), lowPriority, w)
}

// fileReads are the previews reading one job's files.
type fileReads struct {
	reads map[*context.CancelFunc]bool
	// held counts who is moving the files; nothing new is read then.
	held int
	// idle is closed when the last read ends, for a mover that waits.
	idle chan struct{}
}

// readFiles registers a read of a job's files, so that holdFiles can end it.
func (m *Manager) readFiles(ctx context.Context, id string) (context.Context, func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.fileReads[id]
	if r == nil {
		r = &fileReads{reads: map[*context.CancelFunc]bool{}}
		m.fileReads[id] = r
	}
	if r.held > 0 {
		return nil, nil, errors.New("files are being moved")
	}
	ctx, cancel := context.WithCancel(ctx)
	r.reads[&cancel] = true
	m.previewed.Store(time.Now().UnixNano())
	return ctx, func() {
		cancel()
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(r.reads, &cancel)
		if len(r.reads) > 0 {
			return
		}
		if r.idle != nil {
			close(r.idle)
			r.idle = nil
		}
		if r.held == 0 {
			delete(m.fileReads, id)
		}
	}, nil
}

// holdFiles ends the previews of a job's files and keeps new ones out until
// release is called: a file share may refuse to move a file that is open.
func (m *Manager) holdFiles(id string) (release func()) {
	m.mu.Lock()
	r := m.fileReads[id]
	if r == nil {
		r = &fileReads{reads: map[*context.CancelFunc]bool{}}
		m.fileReads[id] = r
	}
	r.held++
	var idle chan struct{}
	if len(r.reads) > 0 {
		if r.idle == nil {
			r.idle = make(chan struct{})
		}
		idle = r.idle
		for c := range r.reads {
			(*c)()
		}
	}
	m.mu.Unlock()
	if idle != nil {
		select {
		case <-idle:
		case <-time.After(10 * time.Second): // move them anyway
		}
	}
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if r.held--; r.held == 0 && len(r.reads) == 0 {
			delete(m.fileReads, id)
		}
	}
}

func (m *Manager) previewDir(id string) string {
	return filepath.Join(m.Config().StateDir(), "previews", filepath.Base(id))
}

// forgetStills removes the stills kept for a job.
func (m *Manager) forgetStills(id string) { _ = os.RemoveAll(m.previewDir(id)) }

// cleanStills removes the stills of discs that no longer wait for anyone,
// left by a restart.
func (m *Manager) cleanStills() {
	dirs, _ := os.ReadDir(m.previewDir(""))
	for _, d := range dirs {
		if _, held := m.deps.Store.Review(d.Name()); !held && !strings.HasPrefix(d.Name(), ".") {
			m.forgetStills(d.Name())
		}
	}
}
