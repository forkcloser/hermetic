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
	"strings"
)

// ErrNotFound is the error for a command the environment does not provide.
var ErrNotFound = errors.New("command not found")

const (
	windows        = "windows"
	executableBits = 0o111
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
		for _, candidate := range candidates(name) {
			if file := filepath.Join(dir, candidate); dir != "" && runnable(file) {
				return file, nil
			}
		}
	}

	return "", fmt.Errorf("%w: %s", ErrNotFound, name)
}

// candidates is the file names a command name may have on this system.
func candidates(name string) []string {
	if runtime.GOOS == windows && filepath.Ext(name) == "" {
		return []string{name, name + ".exe"}
	}

	return []string{name}
}

func runnable(file string) bool {
	info, err := os.Stat(file)
	if err != nil {
		return false
	}

	return info.Mode().IsRegular() && (runtime.GOOS == windows || info.Mode().Perm()&executableBits != 0)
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
