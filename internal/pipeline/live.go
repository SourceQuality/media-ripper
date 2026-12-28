package pipeline

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/sourcequality/media-ripper/internal/mkv"
)

// The live picture shows how far a rip has come. It must not cost the rip
// anything, so:
//   - it never touches the disc: the drive has one head, and the rip has it.
//     It is made from the end of the file MakeMKV is writing, which is still
//     in memory, and reads a few megabytes of it;
//   - it is made when a page asks for it, and only then;
//   - one is made at a time, at the lowest priority, on one thread, and at
//     least ten times as long is waited before the next as it took.

const (
	liveEvery   = 10 * time.Second // between two pictures of a rip
	liveRetry   = 30 * time.Second // after one could not be made
	liveTimeout = 20 * time.Second
	liveWidth   = 640
)

// liveWindows is how much of the end of the file is read. The first is
// enough for DVDs and Blu-rays; at 4K bitrates a picture may need more.
var liveWindows = []int64{8 << 20, 32 << 20, 64 << 20}

// ErrNoPicture means the file being written cannot be shown; the rip itself
// is not affected.
var ErrNoPicture = errors.New("no picture can be made of this title while it is being ripped")

// LivePicture is a recent frame of the title being ripped.
type LivePicture struct {
	JPEG []byte
	// Title is the title it is from, At how far into it.
	Title int
	At    time.Duration
	Taken time.Time
	// Next is when it is worth asking again. It is set without a picture too.
	Next time.Time
}

// ripView is the title a job is ripping and the last picture made of it.
// All but dir and title is guarded by Manager.liveMaking.
type ripView struct {
	dir    string
	title  int
	last   LivePicture
	next   time.Time // no new picture before this
	window int       // of liveWindows: the one that worked
	failed bool      // logged once per title
}

// watchRip says which folder a title is being ripped to, until the
// returned function is called.
func (j *Job) watchRip(dir string, title int) (done func()) {
	v := &ripView{dir: dir, title: title}
	j.set(func(j *Job) { j.view = v })
	return func() { j.set(func(j *Job) { j.view = nil }) }
}

// LivePicture returns a recent picture of the title a job is ripping. ok is
// false when there is none (yet): MakeMKV reads the disc's structure for a
// while before it writes. Asking often is harmless: until the next is due,
// the last one is returned.
func (m *Manager) LivePicture(ctx context.Context, id string) (p LivePicture, ok bool, err error) {
	job := m.recentJob(id)
	if job == nil {
		return p, false, errors.New("no such job")
	}
	if err := m.PicturesAvailable(); err != nil {
		return p, false, err
	}
	var v *ripView
	job.set(func(j *Job) { v = j.view })
	if v == nil {
		return LivePicture{Next: time.Now().Add(liveEvery)}, false, nil
	}
	select {
	case m.liveMaking <- struct{}{}:
		defer func() { <-m.liveMaking }()
	case <-ctx.Done():
		return p, false, ctx.Err()
	}
	if now := time.Now(); !now.Before(v.next) {
		made, err := m.takeLive(ctx, v)
		took := time.Since(now)
		switch {
		case err == nil:
			v.last = made
			v.next = time.Now().Add(max(liveEvery, 10*took))
		case ctx.Err() != nil: // the page went away
		case errors.Is(err, mkv.ErrNotYet):
			v.next = time.Now().Add(liveEvery)
		default:
			v.next = time.Now().Add(max(liveRetry, 10*took))
			if !v.failed {
				v.failed = true
				job.logf("no live picture of title %d: %v", v.title, err)
			}
		}
	}
	p = v.last
	p.Next = v.next
	if ok = len(p.JPEG) > 0; !ok && v.failed {
		return p, false, ErrNoPicture
	}
	return p, ok, nil
}

// takeLive makes a picture from the end of the file being written.
func (m *Manager) takeLive(ctx context.Context, v *ripView) (LivePicture, error) {
	path, size := growingFile(v.dir)
	if path == "" {
		return LivePicture{}, mkv.ErrNotYet
	}
	f, err := os.Open(path)
	if err != nil {
		return LivePicture{}, err
	}
	defer f.Close()
	ctx, cancel := context.WithTimeout(ctx, liveTimeout)
	defer cancel()
	for ; ; v.window++ {
		var tail mkv.Tail
		var jpg []byte
		if tail, err = mkv.Newest(f, size, liveWindows[v.window]); err == nil {
			jpg, err = still(func(args ...string) *exec.Cmd {
				cmd := m.ffmpegCmd(ctx, args...)
				cmd.Stdin = bytes.NewReader(tail.Data)
				return cmd
			}, lowPriority, liveWidth, "-threads", "1", "-f", "matroska", "-i", "pipe:0")
		}
		if err == nil {
			return LivePicture{JPEG: jpg, Title: v.title, At: tail.At, Taken: time.Now()}, nil
		}
		if ctx.Err() != nil || size <= liveWindows[v.window] || v.window == len(liveWindows)-1 {
			return LivePicture{}, err
		}
	}
}

// growingFile is the file MakeMKV is writing to a title's folder.
func growingFile(dir string) (path string, size int64) {
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if !strings.EqualFold(filepath.Ext(f.Name()), ".mkv") {
			continue
		}
		if st, err := f.Info(); err == nil && st.Mode().IsRegular() && st.Size() > size {
			path, size = filepath.Join(dir, f.Name()), st.Size()
		}
	}
	return path, size
}
