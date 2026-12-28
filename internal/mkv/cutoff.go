package mkv

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// CutOff reports whether a file ends before its own header says it does, as
// a copy that was interrupted, and its size. It is false for a file that does
// not say, such as one of another kind. An .mkv file without a header is cut
// off when it is too short for one, and an error otherwise.
func CutOff(path string) (cut bool, size int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return false, 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return false, 0, err
	}
	if !info.Mode().IsRegular() {
		return false, 0, nil
	}
	cut, err = cutOff(f, info.Size())
	if errors.Is(err, errNoHeader) {
		if !strings.EqualFold(filepath.Ext(path), ".mkv") {
			err = nil
		} else if info.Size() < headerSize {
			cut, err = true, nil
		}
	}
	return cut, info.Size(), err
}

var errNoHeader = errors.New("no MKV header")

// headerSize is more than the header up to the file's length takes.
const headerSize = 4096

func cutOff(r io.ReaderAt, size int64) (bool, error) {
	if size > 0 {
		if _, err := r.ReadAt(make([]byte, 1), 0); err != nil {
			return false, err // the disk or the share, not the file
		}
	}
	head, err := elementAt(r, 0, size)
	if err != nil || head.id != idEBML || head.size < 0 {
		return false, errNoHeader
	}
	seg, err := elementAt(r, head.end(), size)
	if err != nil || seg.id != idSegment {
		return false, errNoHeader
	}
	return seg.size > 0 && seg.end() > size, nil
}
