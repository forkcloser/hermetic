// Package project finds the project a directory belongs to, and reads its files.
//
// A directory's project is the nearest manifest above it, within its repository:
// the search stops at the repository's boundary, a ".git" file or directory, so a
// worktree or a clone nested in another repository is its own project and inherits
// nothing. A process that names its project outright has that one, wherever it is.
package project

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
)

var (
	// ErrNone is the error for a directory that belongs to no project.
	ErrNone = errors.New("no project here")
	// ErrNotLocked is the error for a project that has no lock yet.
	ErrNotLocked = errors.New("the project is not locked")
)

const gitName = ".git"

// Project is a project on disk.
type Project struct {
	// Dir is the project's directory, the one holding ".hermetic", as a physical
	// path.
	Dir string
	// Repository is the directory the project's approval and state are bound to:
	// its repository's git directory, which worktrees share, or Dir outside any
	// repository. A physical path.
	Repository string
	// Manifest is the project's manifest.
	Manifest manifest.Manifest
}

// Find returns the project of the directory start, or the one named when named is
// not empty.
func Find(start, named string) (Project, error) {
	dir := named

	if dir == "" {
		found, err := nearest(start)
		if err != nil {
			return Project{}, err
		}

		dir = found
	}

	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return Project{}, fmt.Errorf("%w: %w", ErrNone, err)
	}

	content, err := os.ReadFile(manifestPath(dir)) // #nosec G304 -- the manifest of the project asked for.
	if errors.Is(err, fs.ErrNotExist) {
		return Project{}, fmt.Errorf("%w: %s has no %s", ErrNone, dir, filepath.Join(manifest.Directory, manifest.File))
	}

	if err != nil {
		return Project{}, fmt.Errorf("read the manifest: %w", err)
	}

	parsed, err := manifest.Parse(content)
	if err != nil {
		return Project{}, fmt.Errorf("%s: %w", manifestPath(dir), err)
	}

	bound, err := repository(dir)
	if err != nil {
		return Project{}, err
	}

	return Project{Dir: dir, Repository: bound, Manifest: parsed}, nil
}

// Lock reads the project's lock, and checks that it was resolved for the
// manifest: a project whose lock is stale is not usable until it is locked again.
func (p Project) Lock() (lockfile.Lock, error) {
	lock, err := p.LockAsWritten()
	if err != nil {
		return lockfile.Lock{}, err
	}

	if err := lock.Check(p.Manifest); err != nil {
		return lockfile.Lock{}, fmt.Errorf("%s: %w", p.LockPath(), err)
	}

	return lock, nil
}

// LockAsWritten reads the project's lock, whatever manifest it was resolved for.
// A project with none is [ErrNotLocked].
func (p Project) LockAsWritten() (lockfile.Lock, error) {
	content, err := os.ReadFile(p.LockPath()) // #nosec G304 -- the lock beside the project's manifest.
	if errors.Is(err, fs.ErrNotExist) {
		return lockfile.Lock{}, fmt.Errorf("%w: %s is missing; to make it: hermetic lock", ErrNotLocked, p.LockPath())
	}

	if err != nil {
		return lockfile.Lock{}, fmt.Errorf("read the lock: %w", err)
	}

	lock, err := lockfile.Parse(content)
	if err != nil {
		return lockfile.Lock{}, fmt.Errorf("%s: %w", p.LockPath(), err)
	}

	return lock, nil
}

// LockPath is where the project's lock is, or will be.
func (p Project) LockPath() string {
	return filepath.Join(p.Dir, manifest.Directory, lockfile.File)
}

// ManifestPath is where the project's manifest is.
func (p Project) ManifestPath() string {
	return manifestPath(p.Dir)
}

func manifestPath(dir string) string {
	return filepath.Join(dir, manifest.Directory, manifest.File)
}

// nearest is the closest directory at or above start that holds a manifest,
// looking no further up than the repository start is in.
func nearest(start string) (string, error) {
	for dir := start; ; dir = filepath.Dir(dir) {
		if exists(manifestPath(dir)) {
			return dir, nil
		}

		if exists(filepath.Join(dir, gitName)) || filepath.Dir(dir) == dir {
			return "", fmt.Errorf("%w: no %s at or above %s in its repository",
				ErrNone, filepath.Join(manifest.Directory, manifest.File), start)
		}
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)

	return err == nil
}

// repository is the directory a project in dir is bound to: the git directory of
// the repository dir is in, the one its worktrees share, or dir itself outside any
// repository. The location of that directory is the one thing a cloned repository
// cannot choose for itself.
func repository(dir string) (string, error) {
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
	content, err := os.ReadFile(file) // #nosec G304 -- git's own pointer files, in the repository asked about.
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
