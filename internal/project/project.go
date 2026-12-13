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
	"path/filepath"

	xos "github.com/forkcloser/go-xos"

	"github.com/forkcloser/hermetic/internal/locate"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
)

var (
	// ErrNone is the error for a directory that belongs to no project.
	ErrNone = locate.ErrNone
	// ErrNotLocked is the error for a project that has no lock yet.
	ErrNotLocked = errors.New("the project is not locked")
)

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
		found, err := locate.Nearest(start)
		if err != nil {
			return Project{}, err
		}

		dir = found
	}

	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return Project{}, fmt.Errorf("%w: %w", ErrNone, err)
	}

	content, err := xos.ReadFile(manifestPath(dir)) // #nosec G304 -- the manifest of the project asked for.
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

	bound, err := locate.Repository(dir)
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
	content, err := xos.ReadFile(p.LockPath()) // #nosec G304 -- the lock beside the project's manifest.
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
