//go:build windows

package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	xos "github.com/forkcloser/go-xos"
)

// linkName makes path, with the extension of an executable, a hard link to the
// launcher, and a copy where the volume has none: an executable reached through
// a symbolic link needs a privilege here. A link keeps the file it was made
// from, so each is made again.
func linkName(launcher, path string) error {
	path += windowsExe

	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("replace %s: %w", path, err)
	}

	if err := os.Link(launcher, path); err == nil {
		return nil
	}

	content, err := xos.ReadFile(launcher) // #nosec G304 -- the launcher hermetic installed.
	if err != nil {
		return fmt.Errorf("make %s: %w", path, err)
	}

	return write(path, content, executableMode)
}
