package mkv

import (
	"io"
	"os"
)

// CutOff reports whether a file ends before its own header says it does, as
// a copy that was interrupted, and its size. It is false for a file that does
// not say, such as one that is no MKV file.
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
	return cut, info.Size(), err
}

func cutOff(r io.ReaderAt, size int64) (bool, error) {
	if size > 0 {
		if _, err := r.ReadAt(make([]byte, 1), 0); err != nil {
			return false, err // the disk or the share, not the file
		}
	}
	head, err := elementAt(r, 0, size)
	if err != nil || head.id != idEBML || head.size < 0 {
		return false, nil
	}
	seg, err := elementAt(r, head.end(), size)
	return err == nil && seg.id == idSegment && seg.size > 0 && seg.end() > size, nil
}
