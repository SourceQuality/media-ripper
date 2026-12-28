package updates

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// The service must not be able to write the program it was installed as, and
// in Docker that program belongs to the image. So an update is a second copy,
// in the service's own folder, which the installed program starts in its own
// place (see Launch). The installed program can stay as old as it is: all it
// has to understand is state.json, so its fields keep their meaning.

// maxStarts is how often a new version may start without staying up for
// healthyAfter. After that the version before it is used again.
const maxStarts = 3

// Dir is where updates are kept. An empty Path means nowhere: there are none,
// and none can be installed.
type Dir struct{ Path string }

// Build is a downloaded version.
type Build struct {
	Version string `json:"version"`
	File    string `json:"file"` // its name in the directory
	SHA256  string `json:"sha256"`
}

// Notice is something to tell people about an update.
type Notice struct {
	Version string `json:"version"`
	// Failed: Version did not start, and the one before it runs again.
	Failed bool `json:"failed,omitempty"`
}

type state struct {
	// Current is started instead of the installed program, and Previous when
	// Current does not work. Nil is the installed program itself.
	Current  *Build `json:"current,omitempty"`
	Previous *Build `json:"previous,omitempty"`
	// Confirmed: Current has stayed up. Until then Starts counts its starts.
	Confirmed bool `json:"confirmed"`
	Starts    int  `json:"starts"`
	// Skip is the newest version that did not start or was rolled back. It
	// and those before it are not installed unless a person asks for it.
	Skip string `json:"skip,omitempty"`
	// Newest is the newest version that ran here. The config file can have
	// settings that older ones do not know.
	Newest string  `json:"newest,omitempty"`
	Notice *Notice `json:"notice,omitempty"`
}

// fallBack returns to the version before Current.
func (s *state) fallBack() {
	s.Current, s.Previous = s.Previous, nil
	s.Confirmed, s.Starts = true, 0
}

// avoid keeps a version from being installed by itself.
func (s *state) avoid(version string) {
	if s.Skip == "" || Newer(s.Skip, version) {
		s.Skip = version
	}
}

func (d Dir) stateFile() string { return filepath.Join(d.Path, "state.json") }

// load reads the state; without one there are no updates.
func (d Dir) load() (state, error) {
	var s state
	if d.Path == "" {
		return s, nil
	}
	data, err := os.ReadFile(d.stateFile())
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &s)
	}
	if err != nil {
		return state{}, fmt.Errorf("read updates: %w", err)
	}
	return s, nil
}

func (d Dir) save(s state) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(d.Path, "state-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // gone already once it is renamed
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), d.stateFile())
}

// prune removes every file but the state and the builds in use.
func (d Dir) prune(s state) {
	keep := map[string]bool{filepath.Base(d.stateFile()): true}
	for _, b := range []*Build{s.Current, s.Previous} {
		if b != nil {
			keep[filepath.Base(b.File)] = true
		}
	}
	entries, _ := os.ReadDir(d.Path)
	for _, e := range entries {
		if !keep[e.Name()] && !e.IsDir() {
			_ = os.Remove(filepath.Join(d.Path, e.Name()))
		}
	}
}

func (d Dir) file(b Build) string { return filepath.Join(d.Path, filepath.Base(b.File)) }

// errNotOurs is a build that another user could have changed. Running it
// would run that user's code as this one, root for example.
var errNotOurs = errors.New("belongs to another user")

// verify checks that a build is the file that was downloaded.
func (d Dir) verify(b Build) error {
	if err := ours(d.Path, os.ModeDir); err != nil {
		return err
	}
	if err := ours(d.file(b), 0); err != nil {
		return err
	}
	sum, err := fileSum(d.file(b))
	if err != nil {
		return err
	}
	if sum != b.SHA256 {
		return fmt.Errorf("%s is damaged", d.file(b))
	}
	return nil
}

// ours checks that nobody else can change path, which has to be of the type
// given.
func ours(path string, typ os.FileMode) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if st.Mode().Type() != typ {
		return fmt.Errorf("%s has the wrong file type", path)
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); !ok || int(sys.Uid) != os.Geteuid() {
		return fmt.Errorf("%s %w", path, errNotOurs)
	}
	if st.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s can be changed by other users", path)
	}
	return nil
}

func fileSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// pick returns the build to run instead of the installed program, nil for
// none. service is the daemon, whose starts count; anything else only gets a
// version that is known to work.
func (d Dir) pick(installed string, service bool) (*Build, error) {
	s, err := d.load()
	if err != nil {
		return nil, err
	}
	for s.Current != nil {
		b := *s.Current
		if !Newer(installed, b.Version) {
			// This version or a newer one was installed by hand.
			if service {
				s = state{Confirmed: true, Skip: s.Skip, Newest: s.Newest, Notice: s.Notice}
				if err := d.save(s); err != nil {
					return nil, err
				}
				d.prune(s)
			}
			return nil, nil
		}
		err := d.verify(b)
		if errors.Is(err, errNotOurs) {
			return nil, err
		}
		if err == nil && s.Confirmed {
			return &b, nil
		}
		if !service {
			return nil, err
		}
		if err == nil && s.Starts < maxStarts {
			s.Starts++
			if err := d.save(s); err != nil {
				return nil, err // starts that are not counted could go on forever
			}
			return &b, nil
		}
		if err == nil {
			s.avoid(b.Version)
			s.Notice = &Notice{Version: b.Version, Failed: true}
		}
		s.fallBack()
		if err := d.save(s); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// use makes b the version to run from the next start on. running is the
// version that does it, which is kept to return to.
func (d Dir) use(b Build, running string) error {
	s, err := d.load()
	if err != nil {
		s = state{}
	}
	prev := s.Current
	if prev != nil && *prev == b {
		return nil // done already
	}
	if prev != nil && prev.Version != running {
		prev = nil // the installed program is running
	}
	next := state{Current: &b, Previous: prev, Newest: s.Newest}
	for _, v := range []string{running, b.Version} {
		if _, known := parse(next.Newest); !known || Newer(next.Newest, v) {
			next.Newest = v
		}
	}
	return d.save(next)
}

// trial reports whether running is an update that has yet to stay up.
func (d Dir) trial(running string) bool {
	s, err := d.load()
	return err == nil && s.Current != nil && s.Current.Version == running && !s.Confirmed
}

// confirm notes that running works.
func (d Dir) confirm(running string) error {
	s, err := d.load()
	if err != nil || s.Current == nil || s.Current.Version != running || s.Confirmed {
		return err
	}
	s.Confirmed, s.Starts, s.Notice = true, 0, &Notice{Version: running}
	if err := d.save(s); err != nil {
		return err
	}
	d.prune(s)
	return nil
}

// Stopped takes back the start of a version that was told to stop before it
// was confirmed: that says nothing about whether it works.
func (d Dir) Stopped(running string) {
	if s, err := d.load(); err == nil && d.trial(running) && s.Starts > 0 {
		s.Starts--
		_ = d.save(s)
	}
}

// takeNotice returns what there is to tell, once.
func (d Dir) takeNotice() *Notice {
	s, err := d.load()
	if err != nil || s.Notice == nil {
		return nil
	}
	n := s.Notice
	s.Notice = nil
	if d.save(s) != nil {
		return nil
	}
	return n
}

// skips reports whether version is not to be installed by itself.
func (d Dir) skips(version string) bool {
	s, err := d.load()
	return err == nil && s.Skip != "" && !Newer(s.Skip, version)
}

// NewerRan reports whether a newer version than this one has run here, or
// may have: the app must start without knowing.
func (d Dir) NewerRan(version string) bool {
	s, err := d.load()
	return err != nil || Newer(version, s.Newest)
}

// RollBack makes the version before the last update the one to run, and says
// which that is. installed is the installed program's version.
func (d Dir) RollBack(installed string) (from, to string, err error) {
	s, err := d.load()
	if err != nil {
		return "", "", err
	}
	if s.Current == nil {
		return "", "", fmt.Errorf("no update found in %s; run this as the user of the service", d.Path)
	}
	if err := d.verify(*s.Current); errors.Is(err, errNotOurs) {
		return "", "", err
	}
	from, to = s.Current.Version, installed
	s.fallBack()
	s.avoid(from)
	s.Notice = nil
	if s.Current != nil {
		to = s.Current.Version
	}
	return from, to, d.save(s)
}
