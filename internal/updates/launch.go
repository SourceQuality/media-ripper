package updates

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

const (
	// launcherEnv tells an update which program started it.
	launcherEnv = "MR_LAUNCHER"
	// updatedEnv tells a program that it was started again for an update.
	updatedEnv = "MR_UPDATED"
)

// Process is how this process came to run.
type Process struct {
	// Installed is the installed program, which a restart begins with.
	Installed string
	// Updated: this is the start that follows an update.
	Updated bool
}

var execProcess = syscall.Exec // tests

// Launch replaces this process with the update to run instead, if there is
// one: same process, same arguments. It returns when this program is the one
// to run; the error, if any, is why an update was not used.
func (d Dir) Launch(version string, service bool) (Process, error) {
	p := Process{Installed: os.Getenv(launcherEnv), Updated: os.Getenv(updatedEnv) != ""}
	launched := p.Installed != ""
	if !launched {
		self, err := os.Executable()
		if err != nil {
			return p, err
		}
		p.Installed = self
		// An update that was started by its own path is not the installed
		// program.
		if filepath.Dir(self) != filepath.Clean(d.Path) {
			b, err := d.pick(version, service)
			if err != nil {
				return p, err
			}
			if b != nil {
				err := execProcess(d.file(*b), os.Args, append(os.Environ(), launcherEnv+"="+self))
				return p, errors.Join(errors.New("cannot start "+d.file(*b)), err)
			}
		}
	}
	// Not for the programs this one starts.
	_ = os.Unsetenv(launcherEnv)
	_ = os.Unsetenv(updatedEnv)
	return p, nil
}

// Restart replaces this process with a new start of the installed program,
// which picks the version to run. It returns only when that fails.
func (p Process) Restart() error {
	return execProcess(p.Installed, os.Args, append(os.Environ(), updatedEnv+"=1"))
}
