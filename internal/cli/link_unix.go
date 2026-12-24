//go:build unix

package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	xos "go.farcloser.world/xos"
)

// linkName makes path a symbolic link to the launcher, replacing a link that
// leads elsewhere and nothing else: a file in the links directory that hermetic
// did not make is somebody's.
func linkName(launcher, path string) error {
	info, err := os.Lstat(path)

	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("look at %s: %w", path, err)
	case info.Mode()&fs.ModeSymlink == 0:
		return fmt.Errorf("%w: %s is there and is not a link", fs.ErrExist, path)
	default:
		if target, err := os.Readlink(path); err == nil && target == launcher {
			return nil
		}
	}

	// Made aside and renamed: a name is never missing while it is replaced.
	aside := path + ".new"

	if err := os.Remove(aside); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("replace %s: %w", path, err)
	}

	if err := os.Symlink(launcher, aside); err != nil {
		return fmt.Errorf("make %s: %w", path, err)
	}

	if err := xos.Rename(aside, path); err != nil {
		return fmt.Errorf("make %s: %w", path, err)
	}

	return nil
}

// linkedNames is the names of the links directory hermetic made: its symbolic
// links. Any other file there is somebody's.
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
		if entry.Type()&fs.ModeSymlink != 0 {
			names = append(names, entry.Name())
		}
	}

	return names, nil
}

// leads reports whether the link of a name is one to the launcher.
func leads(launcher, path string) bool {
	target, err := os.Readlink(path)

	return err == nil && target == launcher
}

// runnable reports whether a program of the root has the mode it is written
// with.
func runnable(file string) bool {
	info, err := os.Stat(file)
	if err != nil {
		return false
	}

	return info.Mode().Perm() == executableMode
}
