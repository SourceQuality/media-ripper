package drive

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

type memImage []byte

func (m memImage) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(m)) {
		return 0, errEOF
	}
	n := copy(p, m[off:])
	if n < len(p) {
		return n, errEOF
	}
	return n, nil
}

func isoImage(label string) memImage {
	img := make([]byte, 300*sectorSize)
	pvd := img[16*sectorSize:]
	pvd[0] = 1
	copy(pvd[1:], "CD001")
	pvd[6] = 1
	copy(pvd[40:72], []byte(label + "                                ")[:32])
	term := img[17*sectorSize:]
	term[0] = 255
	copy(term[1:], "CD001")
	return img
}

func udfImage(label string) memImage {
	img := make([]byte, 300*sectorSize)
	avdp := img[256*sectorSize:]
	binary.LittleEndian.PutUint16(avdp[0:], 2)
	binary.LittleEndian.PutUint32(avdp[16:], sectorSize*2)
	binary.LittleEndian.PutUint32(avdp[20:], 32)
	pvd := img[32*sectorSize:]
	binary.LittleEndian.PutUint16(pvd[0:], 1)
	d := pvd[24:56]
	d[0] = 8
	copy(d[1:], label)
	d[31] = byte(len(label) + 1)
	return img
}

func TestFingerprintISO(t *testing.T) {
	fp, label, err := FingerprintReader(isoImage("THE_MATRIX"))
	if err != nil {
		t.Fatal(err)
	}
	if label != "THE_MATRIX" {
		t.Fatalf("label = %q", label)
	}
	fp2, _, _ := FingerprintReader(isoImage("OTHER_DISC"))
	if fp == fp2 || len(fp) != 32 {
		t.Fatalf("fingerprints should differ: %s %s", fp, fp2)
	}
	fp3, _, _ := FingerprintReader(isoImage("THE_MATRIX"))
	if fp != fp3 {
		t.Fatal("fingerprint not stable")
	}
}

func TestFingerprintUDF(t *testing.T) {
	_, label, err := FingerprintReader(udfImage("FRIENDS_S1_D2"))
	if err != nil {
		t.Fatal(err)
	}
	if label != "FRIENDS_S1_D2" {
		t.Fatalf("label = %q", label)
	}
}

// readerFunc fails or changes reads of the disc under it.
type readerFunc func(p []byte, off int64) (int, error)

func (f readerFunc) ReadAt(p []byte, off int64) (int, error) { return f(p, off) }

// A drive that disconnects while its disc is read does not turn that into
// another disc. A disc that is damaged there still has its fingerprint.
func TestFingerprintOfAHalfReadDisc(t *testing.T) {
	img := udfImage("FRIENDS_S1_D2")
	whole, _, _ := FingerprintReader(img)
	// after answers reads of the anchor, sector 256, by how often it was read.
	after := func(gone func(p []byte, off int64, n int) (int, error)) readerFunc {
		n := 0
		return func(p []byte, off int64) (int, error) {
			if off == 256*sectorSize {
				n++
			}
			return gone(p, off, n)
		}
	}
	for name, r := range map[string]readerFunc{
		"read error": after(func(p []byte, off int64, n int) (int, error) {
			if n > 0 {
				return 0, syscall.EIO
			}
			return img.ReadAt(p, off)
		}),
		"reads as empty": after(func(p []byte, off int64, n int) (int, error) {
			if n > 0 {
				return 0, io.EOF
			}
			return img.ReadAt(p, off)
		}),
	} {
		if fp, _, err := FingerprintReader(r); err == nil {
			t.Errorf("%s: %s, the disc is %s", name, fp, whole)
		}
	}
	once := after(func(p []byte, off int64, n int) (int, error) {
		if off == 256*sectorSize && n == 1 {
			return 0, syscall.EIO
		}
		return img.ReadAt(p, off)
	})
	if fp, label, err := FingerprintReader(once); err != nil || fp != whole || label != "FRIENDS_S1_D2" {
		t.Errorf("one read error: %s %q %v, want %s", fp, label, err, whole)
	}
	damaged := readerFunc(func(p []byte, off int64) (int, error) {
		if off == 256*sectorSize {
			return 0, syscall.EIO
		}
		return img.ReadAt(p, off)
	})
	fp, _, err := FingerprintReader(damaged)
	if again, _, _ := FingerprintReader(damaged); err != nil || fp == "" || fp != again {
		t.Errorf("damaged: %q, %q %v", fp, again, err)
	}
}

func TestUDFDStringUTF16(t *testing.T) {
	b := make([]byte, 32)
	b[0] = 16
	s := "Ünïcode"
	i := 1
	for _, r := range s {
		binary.BigEndian.PutUint16(b[i:], uint16(r))
		i += 2
	}
	b[31] = byte(i)
	if got := udfDString(b); got != s {
		t.Fatalf("got %q", got)
	}
}

func TestEmptyImage(t *testing.T) {
	_, label, err := FingerprintReader(memImage(bytes.Repeat([]byte{0}, 20*sectorSize)))
	if err != nil || label != "" {
		t.Fatalf("got %q %v", label, err)
	}
}

func TestConfirmEjected(t *testing.T) {
	seq := func(sts ...Status) func() (Status, error) {
		i := 0
		return func() (Status, error) {
			st := sts[min(i, len(sts)-1)]
			i++
			return st, nil
		}
	}
	cases := []struct {
		name    string
		status  func() (Status, error)
		wantErr bool
	}{
		{"opens after a moment", seq(DiscOK, NotReady, TrayOpen), false},
		{"slot loader reports no disc", seq(DiscOK, NoDisc), false},
		{"refused while mounted", seq(DiscOK), true},
		{"drive cannot report", seq(NoInfo), false},
	}
	for _, c := range cases {
		err := confirmEjected(c.status, 20*time.Millisecond, time.Millisecond)
		if (err != nil) != c.wantErr {
			t.Errorf("%s: err = %v, wantErr %v", c.name, err, c.wantErr)
		}
	}
}

func TestModelFromSysfs(t *testing.T) {
	sys := t.TempDir()
	dev := filepath.Join(sys, "sr0", "device")
	if err := os.MkdirAll(dev, 0o755); err != nil {
		t.Fatal(err)
	}
	// sysfs pads these with spaces and a newline.
	_ = os.WriteFile(filepath.Join(dev, "vendor"), []byte("HL-DT-ST\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dev, "model"), []byte("BD-RE BU40N     \n"), 0o644)
	if got := modelFrom(sys, "/dev/sr0"); got != "HL-DT-ST BD-RE BU40N" {
		t.Fatalf("model = %q", got)
	}
	if got := modelFrom(sys, "/dev/sr9"); got != "" {
		t.Fatalf("unknown drive model = %q", got)
	}
}

// A drive's port is its sysfs path above the SCSI host, which stays when it
// comes back as another /dev/srN.
func TestPortFromSysfs(t *testing.T) {
	sys := t.TempDir()
	usb := filepath.Join(sys, "devices", "pci0000:00", "usb2", "2-1", "2-1.3", "2-1.3:1.0")
	for _, n := range []struct{ node, host string }{{"sr0", "host4"}, {"sr1", "host3"}} {
		dev := filepath.Join(usb, n.host, "target", "lun")
		if err := os.MkdirAll(dev, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(sys, "block", n.node), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dev, filepath.Join(sys, "block", n.node, "device")); err != nil {
			t.Fatal(err)
		}
	}
	block := filepath.Join(sys, "block")
	a, b := portFrom(block, "/dev/sr0"), portFrom(block, "/dev/sr1")
	if a == "" || a != b || filepath.Base(a) != "2-1.3:1.0" {
		t.Fatalf("ports %q %q", a, b)
	}
	// Two drives on one SCSI adapter are not on the same port.
	for i, n := range []string{"sr2", "sr3"} {
		dev := filepath.Join(sys, "devices", "pci0000:00", "0000:03:00.0", "host6", "target"+n, "lun")
		if err := errors.Join(os.MkdirAll(dev, 0o755), os.MkdirAll(filepath.Join(sys, "block", n), 0o755),
			os.Symlink(dev, filepath.Join(sys, "block", n, "device"))); err != nil {
			t.Fatal(i, err)
		}
	}
	if a, b := portFrom(block, "/dev/sr2"), portFrom(block, "/dev/sr3"); a == "" || a == b {
		t.Fatalf("ports %q %q", a, b)
	}
	if got := portFrom(block, "/dev/sr9"); got != "" {
		t.Fatalf("unknown drive port = %q", got)
	}
}
