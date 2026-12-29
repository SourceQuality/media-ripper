// Package mkv takes the newest part of a Matroska file that is still being
// written, so a picture can be made from it without reading the rest.
package mkv

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"
)

// Element ids, with their length marker, as they stand in the file.
const (
	idEBML    = 0x1A45DFA3
	idSegment = 0x18538067
	idInfo    = 0x1549A966
	idTracks  = 0x1654AE6B
	idCluster = 0x1F43B675
	idCues    = 0x1C53BB6B

	idTimecodeScale = 0x2AD7B1
	idTimecode      = 0xE7
)

var clusterID = binary.BigEndian.AppendUint32(nil, idCluster)

// ErrNotYet means the file does not hold a picture yet: it has only just
// been started, or it is not laid out as expected.
var ErrNotYet = errors.New("the file has no complete video data yet")

// maxHead is the most that is read of the file's description (its Info and
// Tracks), which is a few kilobytes in practice.
const maxHead = 4 << 20

// Tail is the end of a growing file, as a small file of its own.
type Tail struct {
	// Data is a playable Matroska file: the original's description of its
	// tracks, then its newest clusters.
	Data []byte
	// At is where in the title Data starts.
	At time.Duration
}

// Newest reads the description at the start of the file and at most window
// bytes at its end. Nothing in between is touched, however large the file.
func Newest(r io.ReaderAt, size, window int64) (Tail, error) {
	h, err := readHead(r, size)
	if err != nil {
		return Tail{}, err
	}
	start := max(h.clusters, size-window)
	if size-start < 16 {
		return Tail{}, ErrNotYet
	}
	buf := make([]byte, size-start)
	n, err := r.ReadAt(buf, start)
	if err != nil && err != io.EOF {
		return Tail{}, err
	}
	buf = buf[:n]
	at, timecode := findCluster(buf)
	if at < 0 {
		return Tail{}, ErrNotYet
	}
	out := make([]byte, 0, len(h.ebml)+12+len(h.info)+len(h.tracks)+len(buf)-at)
	out = append(out, h.ebml...)
	out = binary.BigEndian.AppendUint32(out, idSegment)
	// A size of all ones: unknown, as in a live stream.
	out = append(out, 0x01, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF)
	out = append(out, h.info...)
	out = append(out, h.tracks...)
	out = append(out, buf[at:]...)
	openClusters(out[len(out)-(len(buf)-at):])
	return Tail{Data: out, At: time.Duration(timecode) * h.scale}, nil
}

// openClusters gives the clusters in b without a size yet an unknown one.
// MakeMKV writes a size of zero until a cluster is complete, and ffmpeg takes
// that for an empty cluster and what follows for damage.
func openClusters(b []byte) {
	for {
		i := bytes.Index(b, clusterID)
		if i < 0 {
			return
		}
		size, n := vint(b[i+len(clusterID):])
		if _, ok := clusterAt(b[i:]); ok && size == 0 {
			field := b[i+len(clusterID):][:n]
			for k := range field {
				field[k] = 0xFF
			}
			field[0] >>= n - 1
		}
		b = b[i+len(clusterID):]
	}
}

type head struct {
	ebml, info, tracks []byte
	scale              time.Duration // of the clusters' timecodes
	clusters           int64         // where the first cluster starts
}

// unfinished is how a file starts that MakeMKV is still writing. The EBML
// header, the segment and the index come in the place of it (1207 bytes, the
// rest of them zero) when the file is complete. The description of the tracks
// is behind it from the start.
const unfinished = "This file was not properly finalized"

// maxUnfinished is where the description has to have started by.
const maxUnfinished = 64 << 10

// matroska is an EBML header that says no more than what the file is.
var matroska = append([]byte{0x1A, 0x45, 0xDF, 0xA3, 0x8B, 0x42, 0x82, 0x88}, "matroska"...)

func readHead(r io.ReaderAt, size int64) (head, error) {
	start := make([]byte, len(unfinished))
	n, err := r.ReadAt(start, 0)
	if err != nil && err != io.EOF {
		return head{}, err
	}
	if n > 0 && string(start[:n]) == unfinished[:n] {
		return unfinishedHead(r, size)
	}
	h := head{scale: time.Millisecond}
	e, err := elementAt(r, 0, size)
	if err != nil {
		return h, err
	}
	if e.id != idEBML || e.size < 0 {
		return h, errors.New("not a Matroska file")
	}
	if h.ebml, err = read(r, 0, e.end()); err != nil {
		return h, err
	}
	seg, err := elementAt(r, e.end(), size)
	if err != nil {
		return h, err
	}
	if seg.id != idSegment {
		return h, errors.New("not a Matroska file")
	}
	// The segment's own size is not to be trusted: it is filled in when the
	// file is finished.
	err = h.describe(r, seg.data, size)
	return h, err
}

// unfinishedHead reads the description of a file whose start MakeMKV has yet
// to write. It is looked for, and has to lead to the first cluster.
func unfinishedHead(r io.ReaderAt, size int64) (head, error) {
	buf := make([]byte, min(size, maxUnfinished))
	n, err := r.ReadAt(buf, 0)
	if err != nil && err != io.EOF {
		return head{}, err
	}
	err = ErrNotYet
	for _, id := range []uint32{idInfo, idTracks} {
		want := binary.BigEndian.AppendUint32(nil, id)
		for from := 0; ; from += len(want) {
			i := bytes.Index(buf[from:n], want)
			if i < 0 {
				break
			}
			from += i
			h := head{ebml: matroska, scale: time.Millisecond}
			if err = h.describe(r, int64(from), size); err == nil {
				return h, nil
			}
		}
	}
	return head{}, err
}

// describe reads the elements from pos to the first cluster.
func (h *head) describe(r io.ReaderAt, pos, size int64) error {
	for {
		e, err := elementAt(r, pos, size)
		if err != nil {
			return err
		}
		if e.id == idCluster {
			h.clusters = pos
			break
		}
		if e.size < 0 {
			return fmt.Errorf("element %X of unknown length before the video data", e.id)
		}
		if e.end() > size {
			return ErrNotYet
		}
		switch e.id {
		case idInfo:
			if h.info, err = read(r, pos, e.end()); err != nil {
				return err
			}
			h.scale = timecodeScale(h.info[e.data-pos:])
		case idTracks:
			if h.tracks, err = read(r, pos, e.end()); err != nil {
				return err
			}
		}
		pos = e.end()
	}
	if h.tracks == nil {
		return errors.New("the video data starts before the tracks are described")
	}
	return nil
}

func read(r io.ReaderAt, from, to int64) ([]byte, error) {
	if to-from > maxHead {
		return nil, fmt.Errorf("a description of %d bytes is not believable", to-from)
	}
	b := make([]byte, to-from)
	if n, err := r.ReadAt(b, from); n < len(b) {
		if err == nil || err == io.EOF {
			err = ErrNotYet
		}
		return nil, err
	}
	return b, nil
}

type element struct {
	id   uint32
	data int64 // where its contents start
	size int64 // of its contents; -1 when unknown
}

func (e element) end() int64 { return e.data + e.size }

func elementAt(r io.ReaderAt, pos, size int64) (element, error) {
	var b [12]byte
	n, err := r.ReadAt(b[:], pos)
	if err != nil && err != io.EOF {
		return element{}, err
	}
	id, idLen := elementID(b[:n])
	if idLen == 0 {
		if n < 4 || pos >= size {
			return element{}, ErrNotYet
		}
		return element{}, fmt.Errorf("no Matroska element at byte %d", pos)
	}
	length, lenLen := vint(b[idLen:n])
	if lenLen == 0 {
		return element{}, ErrNotYet
	}
	if length > 1<<50 {
		return element{}, fmt.Errorf("an element of %d bytes at byte %d", length, pos)
	}
	return element{id: id, data: pos + int64(idLen+lenLen), size: length}, nil
}

// elementID reads an element id, which keeps its length marker.
func elementID(b []byte) (id uint32, n int) {
	if len(b) == 0 {
		return 0, 0
	}
	for n = 1; n <= 4 && b[0]&(0x80>>(n-1)) == 0; n++ {
	}
	if n > 4 || len(b) < n {
		return 0, 0
	}
	for _, c := range b[:n] {
		id = id<<8 | uint32(c)
	}
	return id, n
}

// vint reads a length; -1 stands for the reserved "unknown".
func vint(b []byte) (v int64, n int) {
	if len(b) == 0 {
		return 0, 0
	}
	for n = 1; n <= 8 && b[0]&(0x80>>(n-1)) == 0; n++ {
	}
	if n > 8 || len(b) < n {
		return 0, 0
	}
	mask := byte(0xFF >> n)
	ones := b[0]&mask == mask
	v = int64(b[0] & mask)
	for _, c := range b[1:n] {
		ones = ones && c == 0xFF
		v = v<<8 | int64(c)
	}
	if ones {
		return -1, n
	}
	return v, n
}

func timecodeScale(info []byte) time.Duration {
	for len(info) > 0 {
		id, n := elementID(info)
		size, m := vint(info[min(n, len(info)):])
		if n == 0 || m == 0 || size < 0 || int64(n+m)+size > int64(len(info)) {
			break
		}
		if id == idTimecodeScale {
			if v := uintOf(info[n+m : int64(n+m)+size]); v > 0 && v < uint64(time.Hour) {
				return time.Duration(v)
			}
			break
		}
		info = info[int64(n+m)+size:]
	}
	return time.Millisecond
}

func uintOf(b []byte) (v uint64) {
	if len(b) > 8 {
		return 0
	}
	for _, c := range b {
		v = v<<8 | uint64(c)
	}
	return v
}

// findCluster returns where the first whole cluster header in b starts, and
// its timecode; -1 when there is none. b starts anywhere in the file, so
// the id can also turn up inside video data: what follows has to make sense.
func findCluster(b []byte) (at int, timecode int64) {
	for from := 0; ; {
		i := bytes.Index(b[from:], clusterID)
		if i < 0 {
			return -1, 0
		}
		from += i
		if tc, ok := clusterAt(b[from:]); ok {
			return from, tc
		}
		from += len(clusterID)
	}
}

func clusterAt(b []byte) (timecode int64, ok bool) {
	size, n := vint(b[4:])
	if n == 0 {
		return 0, false
	}
	body := b[4+n:]
	if size > 0 && size < int64(len(body))-4 {
		// It ends in here: another cluster, or the index, has to follow.
		if id, _ := elementID(body[size:]); id != idCluster && id != idCues && id != 0xEC {
			return 0, false
		}
	}
	// The timecode comes first, or after a checksum and other small things.
	for i := 0; i < 5; i++ {
		id, n := elementID(body)
		if n == 0 {
			return 0, false
		}
		size, m := vint(body[n:])
		if m == 0 || size < 0 || size > 64 || int64(n+m)+size > int64(len(body)) {
			return 0, false
		}
		val := body[n+m : int64(n+m)+size]
		switch id {
		case idTimecode:
			if size == 0 || size > 8 {
				return 0, false
			}
			return int64(uintOf(val)), true
		case 0xBF, 0xEC, 0xA7, 0xAB, 0x5854: // checksum, void, position, previous size, silent tracks
		default:
			return 0, false
		}
		body = body[int64(n+m)+size:]
	}
	return 0, false
}
