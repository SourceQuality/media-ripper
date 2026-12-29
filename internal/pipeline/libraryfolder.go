package pipeline

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/sourcequality/media-ripper/internal/arr"
)

// Radarr and Sonarr often run in a container, where the library has another
// path. This machine then finds it only through path_map.

var errLibraryAway = errors.New("library folder is not responding")

// notChecked is why a library file could not be read.
type notChecked string

func (e notChecked) Error() string { return string(e) }

func isNotChecked(err error) bool {
	_, ok := err.(notChecked)
	return ok
}

// noLibraryFolder is an error when a library folder of the app is not on this
// machine. It names the path_map line that is missing where a folder of that
// name is next to one that is mapped. It must run within a time limit.
func noLibraryFolder(client *arr.Client, root string) error {
	local := client.LocalPath(root)
	if _, err := os.Stat(local); root == "" || !errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	for _, dir := range client.Nearby(root) {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return fmt.Errorf("library folder %s not found, add Path mapping %s = %s", local, dir, root)
		}
	}
	return fmt.Errorf("library folder %s not found, check Path mapping", local)
}

// whyUnread says why a file in a library folder of the app can't be read.
func whyUnread(client *arr.Client, root, path string, err error) error {
	if away := noLibraryFolder(client, root); away != nil {
		return notChecked(away.Error())
	}
	if p := (*fs.PathError)(nil); errors.As(err, &p) {
		err = p.Err
	}
	return notChecked(fmt.Sprintf("cannot read %s: %v", client.LocalPath(path), err))
}

// findLibraryFolder is noLibraryFolder within the time limit.
func (m *Manager) findLibraryFolder(client *arr.Client, root string) error {
	var gone error
	if !m.lookWithin(libraryCheckWait, func() { gone = noLibraryFolder(client, root) }) {
		return errLibraryAway
	}
	return gone
}
