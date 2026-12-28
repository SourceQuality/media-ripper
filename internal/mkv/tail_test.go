package mkv

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
	"time"
)

func el(id uint32, body []byte) []byte {
	idb := binary.BigEndian.AppendUint32(nil, id)
	for idb[0] == 0 {
		idb = idb[1:]
	}
	size := binary.BigEndian.AppendUint64(nil, uint64(len(body))|1<<56)
	return append(append(idb, size...), body...)
}

func cat(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func cluster(ms uint64, payload []byte) []byte {
	return el(idCluster, cat(el(idTimecode, binary.BigEndian.AppendUint64(nil, ms)), el(0xA3, payload)))
}

var (
	ebml   = el(idEBML, []byte("matroska header"))
	info   = el(idInfo, el(idTimecodeScale, []byte{0x0F, 0x42, 0x40}))
	tracks = el(idTracks, []byte("tracks"))
	void   = el(0xEC, make([]byte, 200))
)

// segment is a file whose segment size is still zero, as while it is written.
func segment(parts ...[]byte) []byte {
	return cat(ebml, binary.BigEndian.AppendUint32(nil, idSegment), []byte{0x01, 0, 0, 0, 0, 0, 0, 0}, cat(parts...))
}

// counter notes how much of a file is read.
type counter struct {
	*bytes.Reader
	n int64
}

func (c *counter) ReadAt(p []byte, off int64) (int, error) {
	n, err := c.Reader.ReadAt(p, off)
	c.n += int64(n)
	return n, err
}

func TestNewestTakesTheLastClusters(t *testing.T) {
	payload := bytes.Repeat([]byte{7}, 50_000)
	var clusters []byte
	for i := range uint64(100) {
		clusters = append(clusters, cluster(i*1000, payload)...)
	}
	file := segment(void, info, tracks, clusters)
	file = file[:len(file)-10_000] // the last cluster is half written
	r := &counter{Reader: bytes.NewReader(file)}
	tail, err := Newest(r, int64(len(file)), 200_000)
	if err != nil {
		t.Fatal(err)
	}
	// 200 kB from the end holds the last three whole headers and the one cut.
	if tail.At != 96*time.Second && tail.At != 97*time.Second {
		t.Errorf("at %s", tail.At)
	}
	if r.n > 210_000 {
		t.Errorf("read %d bytes of a %d byte file", r.n, len(file))
	}
	if !bytes.HasPrefix(tail.Data, ebml) || !bytes.Contains(tail.Data, tracks) || !bytes.HasSuffix(file, tail.Data[len(tail.Data)-100_000:]) {
		t.Error("the tail is not the file's description and its end")
	}
	// It parses as a file of its own, and holds all of what follows.
	again, err := Newest(bytes.NewReader(tail.Data), int64(len(tail.Data)), 1<<20)
	if err != nil || again.At != tail.At {
		t.Errorf("read again: at %s, %v", again.At, err)
	}
}

func TestNewestOfAShortFile(t *testing.T) {
	file := segment(info, tracks, cluster(0, []byte("video")), cluster(40, []byte("more video")))
	tail, err := Newest(bytes.NewReader(file), int64(len(file)), 1<<20)
	if err != nil || tail.At != 0 {
		t.Errorf("at %s, %v", tail.At, err)
	}
	if n := bytes.Count(tail.Data, []byte{0x1F, 0x43, 0xB6, 0x75}); n != 2 {
		t.Errorf("%d clusters", n)
	}
}

func TestNewestSkipsAClusterIDInsideVideo(t *testing.T) {
	fake := binary.BigEndian.AppendUint32(nil, idCluster)
	file := segment(info, tracks, cluster(0, cat(make([]byte, 5000), fake, bytes.Repeat([]byte{0x55}, 5000))), cluster(9000, make([]byte, 100)))
	tail, err := Newest(bytes.NewReader(file), int64(len(file)), 5500)
	if err != nil || tail.At != 9*time.Second {
		t.Errorf("at %s, %v", tail.At, err)
	}
}

func TestNewestTimecodeScale(t *testing.T) {
	info := el(idInfo, cat(el(0x4D80, []byte("app")), el(idTimecodeScale, []byte{0x1E, 0x84, 0x80}))) // 2 ms
	file := segment(info, tracks, cluster(500, []byte("video")))
	if tail, err := Newest(bytes.NewReader(file), int64(len(file)), 1<<20); err != nil || tail.At != time.Second {
		t.Errorf("at %s, %v", tail.At, err)
	}
}

// Nothing that can be on disk while a file is started may crash or be taken
// for a picture.
func TestNewestNotYet(t *testing.T) {
	file := segment(void, info, tracks, cluster(0, make([]byte, 500)))
	first := bytes.Index(file, binary.BigEndian.AppendUint32(nil, idCluster))
	for n := range first + 4 {
		if _, err := Newest(bytes.NewReader(file[:n]), int64(n), 1<<20); !errors.Is(err, ErrNotYet) {
			t.Fatalf("%d bytes: %v", n, err)
		}
	}
	// Space set aside but not yet written.
	padded := append(bytes.Clone(file[:first]), make([]byte, 1<<16)...)
	if _, err := Newest(bytes.NewReader(padded), int64(len(padded)), 1<<20); err == nil {
		t.Error("zeros were taken for video")
	}
	ahead := append(bytes.Clone(file), make([]byte, 1<<20)...)
	if _, err := Newest(bytes.NewReader(ahead), int64(len(ahead)), 1<<16); !errors.Is(err, ErrNotYet) {
		t.Errorf("zeros at the end: %v", err)
	}
}

func TestNewestOfSomethingElse(t *testing.T) {
	for name, file := range map[string][]byte{
		"mp4":              []byte("\x00\x00\x00\x20ftypisom and then some more bytes"),
		"no tracks":        segment(info, cluster(0, make([]byte, 100))),
		"huge description": cat(ebml, binary.BigEndian.AppendUint32(nil, idSegment), []byte{0x01, 0, 0, 0, 0, 0, 0, 0}, el(idTracks, make([]byte, maxHead+1)), cluster(0, nil)),
	} {
		if _, err := Newest(bytes.NewReader(file), int64(len(file)), 1<<20); err == nil || errors.Is(err, ErrNotYet) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func FuzzNewest(f *testing.F) {
	f.Add(segment(void, info, tracks, cluster(0, make([]byte, 50)), cluster(9, make([]byte, 50))), int64(100))
	f.Fuzz(func(t *testing.T, file []byte, window int64) {
		tail, err := Newest(bytes.NewReader(file), int64(len(file)), max(window, 1))
		if err == nil && len(tail.Data) == 0 {
			t.Error("nothing, and no error")
		}
	})
}
