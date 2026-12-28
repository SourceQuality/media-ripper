package updates

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const (
	fetchTimeout = 30 * time.Minute
	maxBuildSize = 500 << 20
)

// asset is a release's program for one kind of machine.
type asset struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	State  string `json:"state"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"` // "sha256:…", computed by GitHub
}

// assetName is what `make release` calls this machine's program.
func assetName() string {
	arch := runtime.GOARCH
	if arch == "arm" {
		arch = "armv7"
	}
	return "media-ripper-" + runtime.GOOS + "-" + arch
}

var releaseTag = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

// installable says why a release cannot be installed on this machine, nil
// when it can.
func (r *Release) installable() error {
	switch {
	case !releaseTag.MatchString(r.Tag): // it becomes a file name
		return fmt.Errorf("unexpected version name %q", r.Tag)
	case r.asset == nil || r.asset.State != "uploaded":
		return errors.New("release has no " + assetName())
	case !strings.HasPrefix(r.asset.Digest, "sha256:"):
		return errors.New("release has no checksum")
	case r.asset.Size <= 0 || r.asset.Size > maxBuildSize:
		return fmt.Errorf("unexpected size: %d bytes", r.asset.Size)
	}
	return nil
}

// build is the release's program once it is downloaded.
func (r *Release) build() Build {
	b := Build{Version: r.Tag, File: "media-ripper-" + r.Tag}
	if r.asset != nil {
		b.SHA256 = strings.TrimPrefix(r.asset.Digest, "sha256:")
	}
	return b
}

// fetch downloads a release's program next to the current one, checks it and
// tries it out. Nothing uses it yet.
func (w *Watcher) fetch(ctx context.Context, r *Release) (Build, error) {
	if err := r.installable(); err != nil {
		return Build{}, err
	}
	b := r.build()
	if err := os.MkdirAll(w.Dir.Path, 0o700); err != nil {
		return Build{}, err
	}
	if err := ours(w.Dir.Path, os.ModeDir); err != nil {
		return Build{}, err
	}
	if w.Dir.verify(b) != nil { // not there yet from before a restart
		if err := w.download(ctx, r, b); err != nil {
			return Build{}, err
		}
		if err := w.Dir.verify(b); err != nil {
			return Build{}, err
		}
	}
	if err := tryOut(ctx, w.Dir.file(b), b.Version); err != nil {
		_ = os.Remove(w.Dir.file(b))
		return Build{}, err
	}
	return b, nil
}

func (w *Watcher) download(ctx context.Context, r *Release, b Build) error {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	// Through the API, which also serves a private repository.
	req, err := w.request(ctx, w.Settings(), fmt.Sprintf("/releases/assets/%d", r.asset.ID), "application/octet-stream")
	if err != nil {
		return err
	}
	client := http.Client{}
	if w.HTTP != nil {
		client = *w.HTTP
	}
	client.Timeout = 0 // the context's is long enough for a slow line
	resp, err := client.Do(req)
	if err != nil {
		return plain(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("github: %s", resp.Status)
	}
	f, err := os.CreateTemp(w.Dir.Path, "download-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // gone already once it is renamed
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, r.asset.Size+1))
	if err == nil && n != r.asset.Size {
		err = fmt.Errorf("incomplete download, %d of %d bytes", n, r.asset.Size)
	}
	if err == nil && hex.EncodeToString(h.Sum(nil)) != b.SHA256 {
		err = errors.New("checksum mismatch")
	}
	if err == nil {
		err = f.Chmod(0o755)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), w.Dir.file(b))
}

// tryOut runs a downloaded program once: it has to start on this machine and
// be the version it is said to be.
func tryOut(ctx context.Context, path, version string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for try := 0; ; try++ {
		out, err := exec.CommandContext(ctx, path, "version").Output()
		// Another program started at the wrong moment can hold the file open
		// for writing until it runs.
		if errors.Is(err, syscall.ETXTBSY) && try < 20 {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		if err != nil {
			return fmt.Errorf("%s does not run: %w", filepath.Base(path), err)
		}
		if got := strings.TrimSpace(string(out)); got != version {
			return fmt.Errorf("%s says it is version %q", filepath.Base(path), got)
		}
		return nil
	}
}
