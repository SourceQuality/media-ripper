package mkv

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestCutOff(t *testing.T) {
	whole := cat(ebml, el(idSegment, cat(info, tracks, cluster(0, make([]byte, 5000)))))
	unknown := cat(ebml, binary.BigEndian.AppendUint32(nil, idSegment), []byte{0x01, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, info, tracks)
	for name, tc := range map[string]struct {
		data []byte
		want bool
	}{
		"whole":                 {whole, false},
		"one byte short":        {whole[:len(whole)-1], true},
		"cut off early":         {whole[:100], true},
		"cut off in its header": {whole[:len(ebml)+6], false},
		"longer":                {cat(whole, []byte{1, 2, 3}), false},
		"of unknown length":     {unknown, false},
		"being written":         {segment(info, tracks), false},
		"empty":                 {nil, false},
		"zeros":                 {make([]byte, 5000), false},
		"something else":        {[]byte("hello, this is not a film at all"), false},
	} {
		p := filepath.Join(t.TempDir(), "a.mkv")
		if err := os.WriteFile(p, tc.data, 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := CutOff(p); got != tc.want || err != nil {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
	if cut, err := CutOff(filepath.Join(t.TempDir(), "none.mkv")); cut || err == nil {
		t.Errorf("no file: %v %v", cut, err)
	}
}
