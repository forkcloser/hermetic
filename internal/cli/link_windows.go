//go:build windows

package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	xos "go.farcloser.world/xos"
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

// linkedNames is the names of the links directory: its executables, each a
// name with the extension of one.
func linkedNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read the links directory: %w", err)
	}

	var names []string

	for _, entry := range entries {
		name := entry.Name()

		if cut := len(name) - len(windowsExe); cut > 0 && entry.Type().IsRegular() &&
			strings.EqualFold(name[cut:], windowsExe) {
			names = append(names, name[:cut])
		}
	}

	return names, nil
}

// leads reports whether the link of a name is the launcher: the same file, or
// where the volume has no hard link, the same bytes. One made from a launcher
// since replaced is neither.
func leads(launcher, path string) bool {
	path += windowsExe

	installed, err := os.Stat(launcher)
	if err != nil {
		return false
	}

	linked, err := os.Stat(path)
	if err != nil {
		return false
	}

	if os.SameFile(installed, linked) {
		return true
	}

	if installed.Size() != linked.Size() {
		return false
	}

	want, err := xos.ReadFile(launcher) // #nosec G304 -- the launcher hermetic installed.
	if err != nil {
		return false
	}

	got, err := xos.ReadFile(path) // #nosec G304 -- a file of the root's own links directory.

	return err == nil && bytes.Equal(want, got)
}
