package mkv

import (
	"io"
	"os"
)

// CutOff reports whether a file ends before its own header says it does, as
// a copy that was interrupted. It is false for a file that does not say, such
// as one that is no MKV file.
func CutOff(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return false, err
	}
	return info.Mode().IsRegular() && cutOff(f, info.Size()), nil
}

func cutOff(r io.ReaderAt, size int64) bool {
	head, err := elementAt(r, 0, size)
	if err != nil || head.id != idEBML || head.size < 0 {
		return false
	}
	seg, err := elementAt(r, head.end(), size)
	return err == nil && seg.id == idSegment && seg.size > 0 && seg.end() > size
}
