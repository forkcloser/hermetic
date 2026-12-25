//go:build unix

package cli

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"syscall"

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

	// Made aside and renamed: a name is never missing while it is replaced. The
	// name aside is no other's: another process may be linking the same name,
	// and one that shares this directory from another container may have this
	// one's number. It starts with a dot, which no name does: one left there is
	// never taken for a name.
	aside := filepath.Join(
		filepath.Dir(path),
		fmt.Sprintf(".%s.%d.%s.new", filepath.Base(path), os.Getpid(), rand.Text()),
	)

	if err := os.Symlink(launcher, aside); err != nil {
		return fmt.Errorf("make %s: %w", path, err)
	}

	if err := xos.Rename(aside, path); err != nil {
		_ = os.Remove(aside)

		return fmt.Errorf("make %s: %w", path, err)
	}

	return nil
}

// asidePattern is the name of a link made aside, and the process it is of.
var asidePattern = regexp.MustCompile(`^\..+\.(\d+)\.[A-Z2-7]{26}\.new$`)

// isLink reports whether an entry of the links directory is what hermetic
// makes there, a symbolic link. Anything else is somebody's, whatever its name.
func isLink(entry fs.DirEntry) bool {
	return entry.Type()&fs.ModeSymlink != 0
}

// gone reports whether no process has this number any more. One this user
// may not signal is there.
func gone(pid int) bool {
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

// linkedNames is the names of the links directory hermetic made: its symbolic
// links, but those made aside. Any other file there is somebody's.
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
		if isLink(entry) && !asidePattern.MatchString(entry.Name()) {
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
