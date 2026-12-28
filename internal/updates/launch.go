package updates

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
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

// Stuck counts the threads of this process that wait for a device or a share
// and cannot be stopped until it answers. Restart would block on them.
func Stuck() (n int) {
	tasks, _ := filepath.Glob("/proc/self/task/*/stat")
	for _, task := range tasks {
		stat, _ := os.ReadFile(task)
		where, _ := os.ReadFile(filepath.Join(filepath.Dir(task), "wchan"))
		if stuck(string(stat), string(where)) {
			n++
		}
	}
	return n
}

// stuck reads the state in "123 (name) D 1 …", whatever the name contains.
// where is the kernel function the thread waits in: those of NFS that a
// restart can end, like rpc_wait_bit_killable, say so. A request that a FUSE
// file system has begun has no end either, but its state does not tell.
func stuck(stat, where string) bool {
	return strings.HasPrefix(stat[strings.LastIndex(stat, ")")+1:], " D ") && !strings.Contains(where, "killable") ||
		strings.Contains(where, "request_wait_answer")
}
