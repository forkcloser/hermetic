//go:build windows

package cli

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"syscall"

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
	// name aside is no other's: another process may be linking the same name,
	// and one that shares this directory from another machine may have this
	// one's number.
	aside := fmt.Sprintf("%s.%d.%s.new", file, os.Getpid(), rand.Text())

	if err := os.Link(launcher, aside); err != nil {
		return copyName(launcher, path)
	}

	if err := xos.Rename(aside, file); err != nil {
		_ = os.Remove(aside)

		return fmt.Errorf("make %s: %w", file, err)
	}

	return nil
}

// asidePattern is the name of a link made aside, and the process it is of.
var asidePattern = regexp.MustCompile(`(?i)^.+\.exe\.(\d+)\.[A-Z2-7]{26}\.new$`)

// isLink reports whether an entry of the links directory is what hermetic
// makes there, a file: a hard link is one, and nothing says it apart from a
// file somebody put there. A directory is never hermetic's.
func isLink(entry fs.DirEntry) bool {
	return entry.Type().IsRegular()
}

// errInvalidParameter is the system's ERROR_INVALID_PARAMETER, which syscall
// does not name.
const errInvalidParameter = syscall.Errno(87)

// gone reports whether the process of this number has ended, or there is
// none: the system says the second by a parameter that is none, and keeps the
// number of one that ended for as long as anything holds it open. One it
// refuses to open is there.
func gone(pid int) bool {
	// #nosec G115 -- a number unfinished read as one of 31 bits.
	handle, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return errors.Is(err, errInvalidParameter)
	}

	defer func() { _ = syscall.CloseHandle(handle) }()

	ended, err := syscall.WaitForSingleObject(handle, 0)

	return err == nil && ended == syscall.WAIT_OBJECT_0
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

		if cut := len(name) - len(windowsExe); cut > 0 && isLink(entry) &&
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
