// Package drive talks to optical drives through the Linux CD-ROM ioctl
// interface. It needs no udev, no mount and no helper binaries, which keeps it
// working inside containers that only receive the block device.
package drive

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
)

// Status mirrors the kernel's CDS_* drive status values.
type Status int

const (
	NoInfo   Status = 0
	NoDisc   Status = 1
	TrayOpen Status = 2
	NotReady Status = 3
	DiscOK   Status = 4
)

func (s Status) String() string {
	switch s {
	case NoInfo:
		return "no-info"
	case NoDisc:
		return "no-disc"
	case TrayOpen:
		return "tray-open"
	case NotReady:
		return "not-ready"
	case DiscOK:
		return "disc-ok"
	}
	return fmt.Sprintf("status(%d)", int(s))
}

// Drive is the small surface the pipeline needs. The Linux implementation is
// the only real one; tests use fakes.
type Drive interface {
	Path() string
	Status() (Status, error)
	Eject() error
	CloseTray() error
	Lock(locked bool) error
	// Fingerprint returns a cheap, stable identifier for the inserted disc
	// together with its volume label (which may be empty).
	Fingerprint() (fp string, label string, err error)
}

const (
	ioctlDriveStatus = 0x5326 // CDROM_DRIVE_STATUS
	ioctlEject       = 0x5309 // CDROMEJECT
	ioctlCloseTray   = 0x5319 // CDROMCLOSETRAY
	ioctlLockDoor    = 0x5329 // CDROM_LOCKDOOR
	cdslCurrent      = 0x7fffffff
	sectorSize       = 2048
)

type linuxDrive struct{ path string }

// Open returns a Drive for a device node such as /dev/sr0. The device is not
// kept open between calls so the kernel can still handle the eject button.
func Open(path string) (Drive, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	return &linuxDrive{path: path}, nil
}

// Model names the drive as the kernel reports it, e.g. "HL-DT-ST BD-RE
// BU40N", or "" when sysfs has nothing for path.
func Model(path string) string { return modelFrom("/sys/class/block", path) }

func modelFrom(sysBlock, path string) string {
	real, err := filepath.EvalSymlinks(path) // /dev/cdrom -> /dev/sr0
	if err != nil {
		real = path
	}
	dir := filepath.Join(sysBlock, filepath.Base(real), "device")
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return ""
		}
		return strings.Join(strings.Fields(string(b)), " ")
	}
	return strings.TrimSpace(read("vendor") + " " + read("model"))
}

// Port names where a drive is attached, from sysfs: the USB port above its
// SCSI host, or the SCSI address of any other drive. A USB drive that resets
// can come back as another /dev/srN (while something still holds the old node
// open) but on the same port. "" when sysfs has nothing for path.
func Port(path string) string { return portFrom("/sys/class/block", path) }

func portFrom(sysBlock, path string) string {
	real, err := filepath.EvalSymlinks(path) // /dev/cdrom -> /dev/sr0
	if err != nil {
		real = path
	}
	dev, err := filepath.EvalSymlinks(filepath.Join(sysBlock, filepath.Base(real), "device"))
	if err != nil {
		return ""
	}
	// Only a USB drive gets another host each time. Drives on one SCSI
	// adapter share theirs.
	if i := strings.Index(dev, "/host"); i > 0 && strings.Contains(dev[:i], "/usb") {
		return dev[:i]
	}
	return dev
}

// Discover lists /dev/sr* nodes in order.
func Discover() []string {
	matches, _ := filepath.Glob("/dev/sr[0-9]*")
	sort.Strings(matches)
	return matches
}

func (d *linuxDrive) Path() string { return d.path }

// Present reports whether the device node exists. It sends the drive nothing,
// and the node goes away when a USB drive disconnects.
func (d *linuxDrive) Present() bool {
	_, err := os.Stat(d.path)
	return !errors.Is(err, os.ErrNotExist)
}

func (d *linuxDrive) fd() (int, error) {
	fd, err := syscall.Open(d.path, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("open %s: %w", d.path, err)
	}
	return fd, nil
}

func (d *linuxDrive) ioctl(req uintptr, arg uintptr) (int, error) {
	fd, err := d.fd()
	if err != nil {
		return 0, err
	}
	defer syscall.Close(fd)
	r, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), req, arg)
	if errno != 0 {
		return int(r), fmt.Errorf("ioctl %#x on %s: %w", req, d.path, errno)
	}
	return int(r), nil
}

func (d *linuxDrive) Status() (Status, error) {
	r, err := d.ioctl(ioctlDriveStatus, cdslCurrent)
	if err != nil {
		return NoInfo, err
	}
	return Status(r), nil
}

func (d *linuxDrive) Eject() error {
	_ = d.Lock(false)
	if _, err := d.ioctl(ioctlEject, 0); err != nil {
		return err
	}
	// The ioctl can report success while the drive refuses to open, e.g.
	// when a desktop has automounted the disc. Check the tray really moved.
	if err := confirmEjected(d.Status, ejectWait, ejectPoll); err != nil {
		if mp := mountPoint(d.path); mp != "" {
			return fmt.Errorf("eject %s: %w; the disc is mounted at %s (desktop automount?)", d.path, err, mp)
		}
		return fmt.Errorf("eject %s: %w", d.path, err)
	}
	return nil
}

var (
	ejectWait = 5 * time.Second
	ejectPoll = 250 * time.Millisecond
)

// confirmEjected polls the drive until the tray is open or the disc is gone.
// A drive that cannot report its status (NoInfo) is taken at its word.
func confirmEjected(status func() (Status, error), wait, poll time.Duration) error {
	deadline := time.Now().Add(wait)
	last := NoInfo
	for {
		st, err := status()
		if err == nil {
			last = st
			if st == TrayOpen || st == NoDisc {
				return nil
			}
		}
		if time.Now().After(deadline) {
			if last == NoInfo {
				return nil
			}
			return fmt.Errorf("tray did not open (status %s)", last)
		}
		time.Sleep(poll)
	}
}

// mountPoint returns where device is mounted, or "" if it is not.
func mountPoint(device string) string {
	real, err := filepath.EvalSymlinks(device)
	if err != nil {
		real = device
	}
	data, err := os.ReadFile("/proc/self/mounts")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && (f[0] == device || f[0] == real) {
			return strings.ReplaceAll(f[1], "\\040", " ")
		}
	}
	return ""
}

func (d *linuxDrive) CloseTray() error {
	_, err := d.ioctl(ioctlCloseTray, 0)
	return err
}

func (d *linuxDrive) Lock(locked bool) error {
	var v uintptr
	if locked {
		v = 1
	}
	_, err := d.ioctl(ioctlLockDoor, v)
	return err
}

func (d *linuxDrive) Fingerprint() (string, string, error) {
	f, err := os.Open(d.path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	return FingerprintReader(f)
}

// FingerprintReader hashes the volume descriptor areas of an ISO9660/UDF image
// and extracts the volume label. It reads at most a few hundred KB.
//
// A disc with a damaged area reads the same every time. One whose drive
// disconnects halfway does not, and must not pass for another disc.
func FingerprintReader(r io.ReaderAt) (fp, label string, err error) {
	fp, label, whole, err := fingerprint(r)
	for try := 0; err == nil && !whole; try++ {
		if try == 3 {
			return "", "", errors.New("read volume descriptors: not the same twice")
		}
		was := fp
		if fp, label, whole, err = fingerprint(r); fp == was {
			break
		}
	}
	return fp, label, err
}

// fingerprint is one look at the disc; whole says that nothing was missing.
func fingerprint(r io.ReaderAt) (fp, label string, whole bool, err error) {
	h := sha256.New()

	// ISO9660 volume descriptors start at sector 16.
	iso := make([]byte, 32*sectorSize)
	n, err := r.ReadAt(iso, 16*sectorSize)
	if n == 0 { // a drive that is gone can read as an empty one
		return "", "", false, fmt.Errorf("read volume descriptors: %w", err)
	}
	whole = n == len(iso)
	iso = iso[:n]
	h.Write(iso)
	if len(iso) >= sectorSize && bytes.Equal(iso[1:6], []byte("CD001")) && iso[0] == 1 {
		label = cleanLabel(string(iso[40:72]))
	}

	// UDF anchor volume descriptor pointer lives at sector 256.
	avdp := make([]byte, sectorSize)
	if n, _ := r.ReadAt(avdp, 256*sectorSize); n != sectorSize {
		whole = false
	} else {
		h.Write(avdp)
		if binary.LittleEndian.Uint16(avdp[0:2]) == 2 { // TAG_IDENT_AVDP
			vdsLen := binary.LittleEndian.Uint32(avdp[16:20])
			vdsLoc := binary.LittleEndian.Uint32(avdp[20:24])
			if vdsLen > 0 && vdsLen <= 64*sectorSize {
				vds := make([]byte, vdsLen)
				n, _ := r.ReadAt(vds, int64(vdsLoc)*sectorSize)
				whole = whole && n == len(vds)
				if n > 0 {
					vds = vds[:n]
					h.Write(vds)
					if l := udfLabel(vds); l != "" && label == "" {
						label = l
					}
				}
			}
		}
	}
	sum := h.Sum(nil)
	return hex.EncodeToString(sum[:16]), label, whole, nil
}

func udfLabel(vds []byte) string {
	for off := 0; off+sectorSize <= len(vds); off += sectorSize {
		tag := binary.LittleEndian.Uint16(vds[off : off+2])
		if tag == 1 { // TAG_IDENT_PVD
			return udfDString(vds[off+24 : off+56])
		}
		if tag == 8 { // terminating descriptor
			break
		}
	}
	return ""
}

// udfDString decodes an OSTA compressed unicode dstring.
func udfDString(b []byte) string {
	if len(b) < 2 {
		return ""
	}
	l := int(b[len(b)-1])
	if l <= 1 || l > len(b)-1 {
		return ""
	}
	data := b[1:l]
	switch b[0] {
	case 8:
		return cleanLabel(string(data))
	case 16:
		if len(data)%2 != 0 {
			data = data[:len(data)-1]
		}
		u := make([]uint16, len(data)/2)
		for i := range u {
			u[i] = binary.BigEndian.Uint16(data[2*i:])
		}
		return cleanLabel(string(utf16.Decode(u)))
	}
	return ""
}

func cleanLabel(s string) string {
	s = strings.TrimRight(s, " \x00")
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}
