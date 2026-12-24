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
// from: one made from the launcher as it is now stays as it is, and any other
// is replaced.
func linkName(launcher, path string) error {
	file := path + windowsExe

	if sameFile(launcher, file) {
		return nil
	}

	// Made aside and renamed: a name is never missing while it is replaced. The
	// name aside is this process's own, since another may be linking the same
	// name and would remove it.
	aside := fmt.Sprintf("%s.%d.new", file, os.Getpid())

	if err := os.Remove(aside); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("replace %s: %w", file, err)
	}

	if err := os.Link(launcher, aside); err != nil {
		return copyName(launcher, path)
	}

	if err := xos.Rename(aside, file); err != nil {
		_ = os.Remove(aside)

		return fmt.Errorf("make %s: %w", file, err)
	}

	return nil
}

// copyName makes the file of a name a copy of the launcher, unless it is one.
func copyName(launcher, path string) error {
	if leads(launcher, path) {
		return nil
	}

	content, err := xos.ReadFile(launcher) // #nosec G304 -- the launcher hermetic installed.
	if err != nil {
		return fmt.Errorf("make %s: %w", path+windowsExe, err)
	}

	return write(path+windowsExe, content, executableMode)
}

// sameFile reports whether two paths are one file.
func sameFile(one, other string) bool {
	first, err := os.Stat(one)
	if err != nil {
		return false
	}

	second, err := os.Stat(other)

	return err == nil && os.SameFile(first, second)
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

// runnable is true of every file: its mode says nothing here of whether it
// runs.
func runnable(string) bool {
	return true
}
