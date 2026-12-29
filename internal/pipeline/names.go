package pipeline

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/sourcequality/media-ripper/internal/selector"
)

// A name that is free when a copy begins can be taken when it ends, hours
// later: by an earlier disc whose title was corrected to the same film since.
// So a file's name is chosen, or chosen again, as the file gets it.

// namesMu has one at a time look which names in the library are free and take
// one of them.
var namesMu sync.Mutex

// moveFree is moveFile to dst or, when that is taken, the next free name. With
// overwrite the file that has the name is replaced. It returns the name used.
func moveFree(ctx context.Context, src, dst string, mode os.FileMode, overwrite bool) (path string, size int64, err error) {
	return moveFileAs(ctx, src, dst, mode, func(from string, _ int64) (string, error) {
		namesMu.Lock()
		defer namesMu.Unlock()
		to := dst
		if !overwrite {
			to = uniquePath(dst)
		}
		return to, os.Rename(from, to)
	}, nil)
}

var secondName = regexp.MustCompile(`^ \(\d+\)$`)

// plainNames renames the files that had to be called "Film (2)" since another
// disc's file had their name when they were copied, and does not any more: the
// title of that disc was corrected.
func (m *Manager) plainNames(job *Job) {
	s := job.Snapshot()
	if s.Selection == nil {
		return
	}
	picks := map[int]selector.Pick{}
	for _, p := range s.Selection.Picks {
		picks[p.Title.ID] = p
	}
	namesMu.Lock()
	defer namesMu.Unlock()
	for _, o := range s.Outputs {
		p, ok := picks[o.TitleID]
		if !ok {
			continue
		}
		ext := filepath.Ext(o.Path)
		plain, err := destPath(job.rt.cfg, job.rt, s, p, ext, strings.Contains(strings.ToLower(s.DiscType), "blu"))
		if err != nil {
			continue
		}
		suffix, second := strings.CutPrefix(strings.TrimSuffix(o.Path, ext), strings.TrimSuffix(plain, ext))
		if !second || !secondName.MatchString(suffix) {
			continue
		}
		if _, err := os.Stat(plain); !errors.Is(err, os.ErrNotExist) || os.Rename(o.Path, plain) != nil {
			continue
		}
		job.logf("renamed %s → %s", filepath.Base(o.Path), filepath.Base(plain))
		was := o.Path
		o.Path = plain
		job.set(func(j *Job) {
			for i := range j.Outputs {
				if j.Outputs[i].Path == was {
					j.Outputs[i].Path = plain
				}
			}
		})
		if s.record != nil {
			if err := s.record.markDelivered(o.TitleID, o); err != nil {
				m.log.Warn("resume state", "job", job.ID, "err", err)
			}
		}
	}
}
