// Package locate finds the project a directory is in and the repository that
// project is bound to, by looking at directories and at git's own pointer
// files. It reads no manifest, and imports the standard library alone: the
// launcher finds a project the same way the command line does.
package locate

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	xos "github.com/forkcloser/go-xos"
)

// ErrNone is the error for a directory that is in no project.
var ErrNone = errors.New("no project here")

const (
	gitName = ".git"
	// Directory is the directory of a project that holds its manifest.
	Directory = ".hermetic"
	// File is the manifest's name in it.
	File = "hermetic.toml"
)

// ManifestPath is where the manifest of a project in dir is.
func ManifestPath(dir string) string {
	return filepath.Join(dir, Directory, File)
}

// Nearest is the closest directory at or above start that holds a manifest,
// looking no further up than the repository start is in. None is [ErrNone].
func Nearest(start string) (string, error) {
	for dir := start; ; dir = filepath.Dir(dir) {
		if exists(ManifestPath(dir)) {
			return dir, nil
		}

		if exists(filepath.Join(dir, gitName)) || filepath.Dir(dir) == dir {
			return "", fmt.Errorf("%w: no %s at or above %s in its repository",
				ErrNone, filepath.Join(Directory, File), start)
		}
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)

	return err == nil
}

// Repository is the directory a project in dir is bound to: the git directory of
// the repository dir is in, the one its worktrees share, or dir itself outside any
// repository. The location of that directory is the one thing a cloned repository
// cannot choose for itself.
func Repository(dir string) (string, error) {
	for above := dir; ; above = filepath.Dir(above) {
		git := filepath.Join(above, gitName)

		info, err := os.Lstat(git)
		if err == nil {
			if info.IsDir() {
				return physical(git)
			}

			return linkedGitDirectory(git)
		}

		if filepath.Dir(above) == above {
			return dir, nil
		}
	}
}

// linkedGitDirectory is the git directory a ".git" file leads to: the file names
// the worktree's own directory, which names the one shared with the repository it
// was added to. A submodule's has no such second step, and is its own.
func linkedGitDirectory(file string) (string, error) {
	own, err := pointer(file, "gitdir: ")
	if err != nil {
		return "", err
	}

	shared, err := pointer(filepath.Join(own, "commondir"), "")
	if errors.Is(err, fs.ErrNotExist) {
		return physical(own)
	}

	if err != nil {
		return "", err
	}

	return physical(shared)
}

// pointer reads a file that holds a path after a prefix, and returns that path,
// taken from the file's directory when it is relative.
func pointer(file, prefix string) (string, error) {
	content, err := xos.ReadFile(file) // #nosec G304 -- git's own pointer files, in the repository asked about.
	if err != nil {
		return "", fmt.Errorf("read %s: %w", file, err)
	}

	target, found := strings.CutPrefix(strings.TrimSpace(string(content)), prefix)
	if !found || target == "" {
		return "", fmt.Errorf("%w: %s is not a git pointer file", ErrNone, file)
	}

	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(file), target)
	}

	return target, nil
}

func physical(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", path, err)
	}

	return resolved, nil
}
