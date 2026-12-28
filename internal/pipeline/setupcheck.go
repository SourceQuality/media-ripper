package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/sourcequality/media-ripper/internal/arr"
	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/postprocess"
)

// SetupItem is one line of the setup check.
type SetupItem struct {
	Name   string `json:"name"`
	State  string `json:"state"` // ok, warn, bad, off or later (could not be looked at now)
	Detail string `json:"detail"`
}

// SetupCheck looks at everything a rip depends on, for the settings page:
// what works, what does not, and what to do about it.
func (m *Manager) SetupCheck(ctx context.Context) []SetupItem {
	rt := m.rt.Load()
	cfg := rt.cfg
	checks := []func() SetupItem{
		func() SetupItem { return m.checkMakeMKV(ctx, rt) },
		m.checkDrives,
		m.checkLibrary,
		func() SetupItem {
			free, _, err := diskSpace(cfg.Workspace)
			switch {
			case err != nil:
				return SetupItem{"Working folder", "bad", err.Error()}
			case free < 60e9:
				return SetupItem{"Working folder", "warn", fmt.Sprintf("%s has %s free; a Blu-ray can need 50 GB, a 4K disc 90 GB", cfg.Workspace, gb(free))}
			}
			return SetupItem{"Working folder", "ok", fmt.Sprintf("%s, %s free", cfg.Workspace, gb(free))}
		},
		func() SetupItem { return checkApp(ctx, "Radarr", rt.radarr) },
		func() SetupItem { return checkApp(ctx, "Sonarr", rt.sonarr) },
		func() SetupItem { return m.checkSheet(ctx, cfg) },
		func() SetupItem {
			if cfg.Metadata.Provider != "none" && (cfg.Metadata.TMDBAPIKey != "" || rt.radarr != nil || rt.sonarr != nil) {
				return SetupItem{"Identifying discs", "ok", "a title source is set up"}
			}
			return SetupItem{"Identifying discs", "warn", "no TMDB key, Radarr or Sonarr is set up, so discs keep their label as a name"}
		},
		func() SetupItem {
			if postprocess.CanJoin() {
				return SetupItem{"Films on several discs", "ok", "mkvmerge is installed; the discs can be joined into one file"}
			}
			return SetupItem{"Films on several discs", "warn", "mkvmerge is missing, so discs cannot be joined; install mkvtoolnix"}
		},
		func() SetupItem {
			if err := m.PicturesAvailable(); err != nil {
				return SetupItem{"Stills and previews", "warn", err.Error()}
			}
			if err := m.PreviewsAvailable(); err != nil {
				return SetupItem{"Stills and previews", "warn", "of ripped files only, not of a disc being labelled: " + err.Error()}
			}
			return SetupItem{"Stills and previews", "ok", "ffmpeg can read ripped files and discs"}
		},
		func() SetupItem {
			if !cfg.Metadata.OCR.Enabled {
				return SetupItem{"Title card reading", "off", "off in the settings"}
			}
			if _, err := exec.LookPath(cfg.Metadata.OCR.Tesseract); err != nil {
				return SetupItem{"Title card reading", "warn", cfg.Metadata.OCR.Tesseract + " is not installed"}
			}
			return SetupItem{"Title card reading", "ok", "tesseract is installed"}
		},
	}
	out := make([]SetupItem, len(checks))
	var wg sync.WaitGroup
	for i, c := range checks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = c()
		}()
	}
	wg.Wait()
	return out
}

func (m *Manager) checkMakeMKV(ctx context.Context, rt *runtime) SetupItem {
	for _, d := range m.Snapshot().Drives {
		if d.Job != nil && !d.Job.Stage.Terminal() {
			return SetupItem{"MakeMKV", "later", "not checked while a disc is being ripped; check again when the drives are idle"}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	version, err := rt.mk.Probe(ctx)
	if err != nil {
		return SetupItem{"MakeMKV", "bad", err.Error()}
	}
	detail := "version " + version + ", key accepted"
	if more, warn := m.betaKeyState(); warn {
		return SetupItem{"MakeMKV", "warn", detail + ". " + more}
	} else if more != "" {
		detail += ". " + more
	}
	return SetupItem{"MakeMKV", "ok", detail}
}

func (m *Manager) checkDrives() SetupItem {
	var names []string
	for _, d := range m.Snapshot().Drives {
		if d.LastError != "" {
			return SetupItem{"Drives", "bad", d.Path + ": " + d.LastError}
		}
		name := d.Path
		if d.Model != "" {
			name = d.Model + " (" + d.Path + ")"
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return SetupItem{"Drives", "bad", "no optical drive found"}
	}
	return SetupItem{"Drives", "ok", strings.Join(names, ", ")}
}

func (m *Manager) checkLibrary() SetupItem {
	st := m.storage.get()
	switch st.State {
	case "":
		return SetupItem{"Library folder", "warn", "not checked yet; try again in a minute"}
	case "ok":
		return SetupItem{"Library folder", "ok", fmt.Sprintf("%s, %s free", st.Path, gb(st.FreeBytes))}
	case "slow":
		return SetupItem{"Library folder", "warn", fmt.Sprintf("%s answers slowly (%.1f s)", st.Path, float64(st.LatencyMS)/1000)}
	}
	return SetupItem{"Library folder", "bad", st.Path + ": " + st.Error}
}

func checkApp(ctx context.Context, name string, c *arr.Client) SetupItem {
	if c == nil {
		return SetupItem{name, "off", "not set up"}
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	a, err := c.About(ctx)
	if err != nil {
		return SetupItem{name, "bad", err.Error()}
	}
	if c.Cfg.AddMissing && c.Cfg.RootFolder != "" && len(a.RootFolders) > 0 {
		found := false
		for _, r := range a.RootFolders {
			found = found || strings.TrimRight(r, "/") == strings.TrimRight(c.Cfg.RootFolder, "/")
		}
		if !found {
			return SetupItem{name, "warn", fmt.Sprintf("root folder %s is not one of its own: %s", c.Cfg.RootFolder, strings.Join(a.RootFolders, ", "))}
		}
	}
	return SetupItem{name, "ok", "version " + a.Version}
}

// TestApp connects to Radarr or Sonarr with settings that are not saved yet.
// The saved key is only ever sent to the saved address.
func (m *Manager) TestApp(ctx context.Context, kind arr.Kind, url, key string) (arr.About, error) {
	cfg := m.Config()
	saved := cfg.Arr.Radarr
	switch kind {
	case arr.Radarr:
	case arr.Sonarr:
		saved = cfg.Arr.Sonarr
	default:
		return arr.About{}, errors.New("unknown app")
	}
	url = strings.TrimSpace(url)
	if url == "" {
		return arr.About{}, errors.New("fill in the URL first")
	}
	if key == "" {
		if strings.TrimRight(url, "/") != strings.TrimRight(saved.URL, "/") {
			return arr.About{}, errors.New("the URL has changed: enter the API key too")
		}
		key = saved.APIKey
	}
	if key == "" {
		return arr.About{}, errors.New("fill in the API key first")
	}
	return arr.New(kind, config.ArrApp{Enabled: true, URL: url, APIKey: key}, 15*time.Second, m.log).About(ctx)
}
