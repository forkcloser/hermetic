// Package run hands the process over to a command, in an environment that is not
// the process's own.
//
// The command is looked up in the PATH of the environment it will run in, never
// in the caller's: a name the sealed environment does not provide is not found,
// whatever the host has.
package run

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// ErrNotFound is the error for a command the environment does not provide.
var ErrNotFound = errors.New("command not found")

const (
	windows        = "windows"
	executableBits = 0o111
	// defaultExtensions is what Windows takes PATHEXT to be when it is not set.
	defaultExtensions = ".com;.exe;.bat;.cmd"
)

// Look returns the file a command name stands for in an environment, in the form
// of [os.Environ]. A name holding a path separator is that path; any other is
// searched in the directories of the environment's PATH.
func Look(name string, environ []string) (string, error) {
	if strings.ContainsRune(name, filepath.Separator) || strings.Contains(name, "/") {
		if runnable(name) {
			return name, nil
		}

		return "", fmt.Errorf("%w: %s is not an executable file", ErrNotFound, name)
	}

	for _, dir := range filepath.SplitList(lookup(environ, "PATH")) {
		for _, candidate := range candidates(name, environ) {
			if file := filepath.Join(dir, candidate); dir != "" && runnable(file) {
				return file, nil
			}
		}
	}

	return "", fmt.Errorf("%w: %s", ErrNotFound, name)
}

// After returns the file a command name stands for in the directories that
// follow dir in an environment's PATH, or in all of them when dir is not among
// them; dir itself is never searched. It is what a name means to a caller once
// the links in dir stand aside.
//
// A file the name was handed over to already, as the environment says of this
// process ([Passing]), is passed over: it is a launcher that stood aside, of
// this root or another, and found again it would hand the name back. PATH may
// hold a links directory twice, around another root's.
func After(name, dir string, environ []string) (string, error) {
	entries := filepath.SplitList(lookup(environ, "PATH"))

	for index, entry := range entries {
		if same(entry, dir) {
			entries = entries[index+1:]

			break
		}
	}

	handed := tried(environ)

	for _, entry := range entries {
		if entry == "" || same(entry, dir) {
			continue
		}

		for _, candidate := range candidates(name, environ) {
			if file := filepath.Join(entry, candidate); runnable(file) && !slices.Contains(handed, file) {
				return file, nil
			}
		}
	}

	return "", fmt.Errorf("%w: %s", ErrNotFound, name)
}

// In runs argv as Command does, with its name looked up in one directory and
// not on the environment's PATH: a name of a directory the environment does
// not hold. The file is started by its path ([Under]), since on that PATH the
// bare name may stand for another file.
func In(dir string, argv, environ []string) error {
	for _, candidate := range candidates(argv[0], environ) {
		if file := filepath.Join(dir, candidate); runnable(file) {
			return File(file, append([]string{Under(file, argv[0])}, argv[1:]...), environ)
		}
	}

	return fmt.Errorf("%w: %s", ErrNotFound, argv[0])
}

// Under is what a file is started as, its argv[0], for a name that stands on
// PATH for another file, which then starts this one: a path, never the name
// alone. A program given a bare name takes itself for what the name finds on
// PATH (GCC's driver looks for its installation from there), and that is the
// other file. The path is the file's own when the name is its file's, and
// otherwise the name in the file's directory: a program that answers to
// several names reads the last element, and one that looks for what it ships
// with reads the directory.
func Under(file, name string) string {
	if own(filepath.Base(file), name) {
		return file
	}

	return filepath.Join(filepath.Dir(file), name)
}

// own reports whether a name is a file's: on Windows whatever its case, and
// with or without what the file's name ends with.
func own(base, name string) bool {
	if runtime.GOOS != windows {
		return base == name
	}

	return strings.EqualFold(base, name) || strings.EqualFold(strings.TrimSuffix(base, filepath.Ext(base)), name)
}

// same reports whether two paths name one directory, or one file, by whatever
// links.
func same(one, other string) bool {
	if filepath.Clean(one) == filepath.Clean(other) {
		return true
	}

	first, err := os.Stat(one)
	if err != nil {
		return false
	}

	second, err := os.Stat(other)

	return err == nil && os.SameFile(first, second)
}

// candidates is the file names a command name may have on this system. On
// Windows a file with no extension is not one the system starts: a name
// without one stands for the files PATHEXT makes of it, in its order.
func candidates(name string, environ []string) []string {
	if runtime.GOOS != windows || filepath.Ext(name) != "" {
		return []string{name}
	}

	extensions := lookup(environ, "PATHEXT")
	if extensions == "" {
		extensions = defaultExtensions
	}

	var names []string

	for extension := range strings.SplitSeq(extensions, string(filepath.ListSeparator)) {
		if strings.HasPrefix(extension, ".") && len(extension) > 1 {
			names = append(names, name+extension)
		}
	}

	return names
}

func runnable(file string) bool {
	info, err := os.Stat(file)
	if err != nil {
		return false
	}

	if runtime.GOOS == windows {
		return info.Mode().IsRegular() && filepath.Ext(file) != ""
	}

	return info.Mode().IsRegular() && info.Mode().Perm()&executableBits != 0
}

// lookup is the value of a variable in an environment, the last when it is set
// more than once, as the system reads it.
func lookup(environ []string, name string) string {
	value := ""

	for _, entry := range environ {
		if found, rest, _ := strings.Cut(
			entry,
			"=",
		); found == name ||
			(runtime.GOOS == windows && strings.EqualFold(found, name)) {
			value = rest
		}
	}

	return value
}
