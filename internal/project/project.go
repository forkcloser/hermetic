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
	"slices"

	"github.com/forkcloser/hermetic/internal/locate"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/textfile"
)

var (
	// ErrNone is the error for a directory that belongs to no project.
	ErrNone = locate.ErrNone
	// ErrNoGlobal is the error for a root that has no global manifest.
	ErrNoGlobal = errors.New("no global manifest")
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
	// Within is where the project is in its working tree ([locate.Bound]): what
	// tells it from another project of the same repository.
	Within string
	// Manifest is the project's effective manifest: its own, with the packages
	// of every manifest it includes.
	Manifest manifest.Manifest
	// Global is whether the project is a root's global manifest: its files
	// are in Dir itself, and Repository is Dir.
	Global bool
	// Units is the manifests the project is made of, each with its own lock
	// beside it: those it includes, the deepest first, then its own, last.
	Units []Unit
	// unit is the one of Units a command writes; the project's own when nil.
	unit *Unit
}

// Unit is one manifest of a project, and where its lock is.
type Unit struct {
	// Include is the unit's path as an include names it; empty for the
	// project's own manifest.
	Include string
	// ManifestPath and LockPath are where its two files are.
	ManifestPath, LockPath string
	// Manifest is the unit's own manifest, as its file has it: what its lock
	// is resolved for, on the platforms it names.
	Manifest manifest.Manifest
	// Frozen is whether the project includes the unit as a file that is not
	// its own to change, itself or through an include that is.
	Frozen bool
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

	if _, err = os.Lstat(manifestPath(dir)); errors.Is(err, fs.ErrNotExist) {
		return Project{}, fmt.Errorf("%w: %s has no %s", ErrNone, dir, filepath.Join(manifest.Directory, manifest.File))
	}

	found, err := assemble(dir, own(dir, false))
	if err != nil {
		return Project{}, err
	}

	if found.Repository, found.Within, err = locate.Bound(dir); err != nil {
		return Project{}, err
	}

	return found, nil
}

// Global returns the global manifest of a root as a project: dir is the
// directory that holds it, the root's own for what its principal wrote. Its
// two files are in that directory itself, with no directory of their own, and
// it is bound to that directory, whatever repository the directory is in. A
// root that has none is [ErrNoGlobal].
func Global(dir string) (Project, error) {
	if _, err := os.Lstat(GlobalManifestPath(dir)); errors.Is(err, fs.ErrNotExist) {
		return Project{}, fmt.Errorf("%w: %s is not there", ErrNoGlobal, GlobalManifestPath(dir))
	}

	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return Project{}, fmt.Errorf("%w: %w", ErrNoGlobal, err)
	}

	found, err := assemble(dir, own(dir, true))
	if err != nil {
		return Project{}, err
	}

	found.Repository, found.Within, found.Global = dir, ".", true

	return found, nil
}

// GlobalManifestPath is where the global manifest of a root is, or would be,
// in the directory that holds it.
func GlobalManifestPath(dir string) string {
	return filepath.Join(dir, manifest.File)
}

// own is the unit of a project's own manifest: in the project's ".hermetic",
// or, for a global manifest, in the directory itself.
func own(dir string, global bool) Unit {
	if global {
		return Unit{ManifestPath: GlobalManifestPath(dir), LockPath: filepath.Join(dir, lockfile.File)}
	}

	return Unit{ManifestPath: manifestPath(dir), LockPath: filepath.Join(dir, manifest.Directory, lockfile.File)}
}

// assemble reads the manifests of the project in dir, from its own.
func assemble(dir string, own Unit) (Project, error) {
	found, read := Project{Dir: dir}, loading{dir: dir}

	var err error

	if found.Manifest, err = read.read(&own); err != nil {
		return Project{}, err
	}

	// Of the project whole, with what it includes: a name two of its packages
	// provide is refused by whatever reads it, before a lock is written for it.
	if err = found.Manifest.Clash(); err != nil {
		return Project{}, fmt.Errorf("%s: %w", own.ManifestPath, err)
	}

	found.Units = slices.Concat(read.units, []Unit{own})

	return found, nil
}

// In is the project as a command that writes one of its manifests sees it: the
// unit an include names, or the project's own for the empty path. Its manifest
// and lock paths are that unit's.
func (p Project) In(include string) (Project, bool) {
	for index := range p.Units {
		if p.Units[index].Include == include {
			p.unit = &p.Units[index]

			return p, true
		}
	}

	return p, false
}

// ErrFrozen is the error for a change to a manifest the project includes as a
// file that is not its own to change.
var ErrFrozen = errors.New("the include is frozen")

// Frozen refuses a package of an include the project has frozen: it is that
// file's to move, with its lock.
func (p Project) Frozen(name string) error {
	include := p.Manifest.From[name]

	for _, unit := range p.Units {
		if unit.Include == include && unit.Frozen {
			return fmt.Errorf("%w: %s is a package of %s, which the project includes frozen; it moves with that file, "+
				"and an entry of the project's own takes its place with overrides = %q",
				ErrFrozen, name, include, include)
		}
	}

	return nil
}

// Settled reports whether the unit's lock is the one of its manifest: the error
// is the lock's own, missing or stale.
func (u Unit) Settled() error {
	lock, err := u.lock()
	if err != nil {
		return err
	}

	return lock.Check(u.Manifest)
}

// Named is an error of a command that was writing one of the project's includes,
// with the include's path before it; the project's own manifest needs no name.
func (p Project) Named(err error) error {
	if err == nil || p.unit == nil || p.unit.Include == "" {
		return err
	}

	return fmt.Errorf("%s: %w", p.unit.Include, err)
}

// Lock reads the locks of the project's units, checks that each was resolved for
// its manifest, and returns what they hold of the project's packages, for the
// project's platforms: a project with a stale lock is not usable until it is
// locked again.
func (p Project) Lock() (lockfile.Lock, error) {
	return p.locks(true)
}

// LockAsWritten is [Project.Lock] whatever manifests the locks were resolved
// for. A project whose own manifest has no lock is [ErrNotLocked].
func (p Project) LockAsWritten() (lockfile.Lock, error) {
	return p.locks(false)
}

// lock reads the unit's lock. One that is not there is [ErrNotLocked].
func (u Unit) lock() (lockfile.Lock, error) {
	content, err := textfile.Read(u.LockPath)
	if errors.Is(err, fs.ErrNotExist) {
		return lockfile.Lock{}, fmt.Errorf("%w: %s is missing; to make it: hermetic lock", ErrNotLocked, u.LockPath)
	}

	if err != nil {
		return lockfile.Lock{}, fmt.Errorf("read the lock: %w", err)
	}

	lock, err := lockfile.Parse(content)
	if err != nil {
		return lockfile.Lock{}, fmt.Errorf("%s: %w", u.LockPath, err)
	}

	return lock, nil
}

// LockPath is where the lock a command writes is, or will be: the project's
// own, unless the project is seen as one of its units ([Project.In]).
func (p Project) LockPath() string {
	return p.written().LockPath
}

// ManifestPath is where the manifest a command writes is.
func (p Project) ManifestPath() string {
	return p.written().ManifestPath
}

// written is the unit a command writes.
func (p Project) written() Unit {
	if p.unit != nil {
		return *p.unit
	}

	units := p.units()

	return units[len(units)-1]
}

// units is the project's units: for a project made from a manifest alone, with
// no file read, its own.
func (p Project) units() []Unit {
	if len(p.Units) > 0 {
		return p.Units
	}

	unit := own(p.Dir, p.Global)
	unit.Manifest = p.Manifest

	return []Unit{unit}
}

func (p Project) locks(checked bool) (lockfile.Lock, error) {
	merged := lockfile.Lock{Tools: map[string]lockfile.Tool{}, Artifacts: map[string]lockfile.Artifact{}}

	for _, unit := range p.units() {
		lock, err := unit.lock()

		// What an include has not locked yet is not locked: the project's own
		// lock is the one whose absence is the project's.
		if !checked && unit.Include != "" && errors.Is(err, ErrNotLocked) {
			continue
		}

		if err != nil {
			return lockfile.Lock{}, err
		}

		if checked {
			if err = lock.Check(unit.Manifest); err != nil {
				return lockfile.Lock{}, fmt.Errorf("%s: %w", unit.LockPath, err)
			}
		}

		p.take(&merged, unit, lock)
	}

	return merged, nil
}

// take adds to a lock what a unit's lock holds of the packages the project takes
// from that unit, each tool for the project's platforms.
func (p Project) take(merged *lockfile.Lock, unit Unit, lock lockfile.Lock) {
	for name, locked := range lock.Tools {
		entry, taken := p.Manifest.Tools[name]
		if !taken || p.Manifest.From[name] != unit.Include {
			continue
		}

		wanted := entry.For(p.Manifest.Platforms)
		kept := locked
		kept.Assets = make(map[platform.Platform]lockfile.Asset, len(wanted))

		for _, target := range wanted {
			if asset, resolved := locked.Assets[target]; resolved {
				kept.Assets[target] = asset
			}
		}

		merged.Tools[name] = kept
	}

	for name, locked := range lock.Artifacts {
		if _, taken := p.Manifest.Artifacts[name]; taken && p.Manifest.From[name] == unit.Include {
			merged.Artifacts[name] = locked
		}
	}
}

// loading is a project's manifests being read: its directory, and the units
// read so far.
type loading struct {
	dir   string
	units []Unit
	// known is each include read, by its path: where it is among the units,
	// and its effective manifest.
	known map[string]known
	// within is the includes being read, each inside the one before.
	within map[string]bool
}

// known is an include read.
type known struct {
	unit      int
	effective manifest.Manifest
}

// read reads a unit's manifest and those it includes, which it adds to the
// units read, and returns the unit's effective manifest. An include that
// includes itself, however far down, is refused.
func (l *loading) read(unit *Unit) (manifest.Manifest, error) {
	content, err := textfile.Read(unit.ManifestPath)
	if err != nil {
		return manifest.Manifest{}, fmt.Errorf("read the manifest: %w", err)
	}

	if unit.Manifest, err = manifest.Parse(content); err != nil {
		return manifest.Manifest{}, fmt.Errorf("%s: %w", unit.ManifestPath, err)
	}

	if l.within == nil {
		l.known, l.within = map[string]known{}, map[string]bool{}
	}

	l.within[unit.Include] = true
	defer delete(l.within, unit.Include)

	included := make([]manifest.Included, 0, len(unit.Manifest.Includes))

	for _, each := range unit.Manifest.Includes {
		if l.within[each.Path] {
			return manifest.Manifest{}, fmt.Errorf("%w: %s: include %q includes itself",
				manifest.ErrInvalid, unit.ManifestPath, each.Path)
		}

		effective, unread := l.include(each, unit)
		if unread != nil {
			return manifest.Manifest{}, unread
		}

		included = append(included, manifest.Included{Path: each.Path, Manifest: effective})
	}

	effective, err := unit.Manifest.Merge(included)
	if err != nil {
		return manifest.Manifest{}, fmt.Errorf("%s: %w", unit.ManifestPath, err)
	}

	return effective, nil
}

// include is the effective manifest of an include of a unit. Two manifests
// may include the same one: it is one unit, and is read once. Read once for
// each path of includes that leads to it, a manifest at the bottom of a few
// levels that each include two is read a number of times that doubles with
// every level.
func (l *loading) include(each manifest.Include, from *Unit) (manifest.Manifest, error) {
	// What a frozen file includes moves with it.
	frozen := each.Frozen || from.Frozen

	if read, already := l.known[each.Path]; already {
		if frozen {
			l.freeze(each.Path)
		}

		return read.effective, nil
	}

	where, err := l.inside(each.Path)
	if err != nil {
		return manifest.Manifest{}, fmt.Errorf("%s: %w", from.ManifestPath, err)
	}

	inner := Unit{
		Include: each.Path, ManifestPath: where,
		LockPath: filepath.Join(l.dir, filepath.FromSlash(manifest.LockBeside(each.Path))),
		Frozen:   frozen,
	}

	effective, err := l.read(&inner)
	if err != nil {
		return manifest.Manifest{}, err
	}

	l.known[each.Path] = known{unit: len(l.units), effective: effective}
	l.units = append(l.units, inner)

	return effective, nil
}

// freeze makes an include read a frozen one, with what it includes: included
// twice and frozen once, a manifest is frozen.
func (l *loading) freeze(include string) {
	unit := &l.units[l.known[include].unit]
	if unit.Frozen {
		return
	}

	unit.Frozen = true

	for _, each := range unit.Manifest.Includes {
		l.freeze(each.Path)
	}
}

// inside is where an include is, which is a file of the project: a link that
// leads out of the project's directory is refused, as a path that does would
// be.
func (l *loading) inside(include string) (string, error) {
	where, err := filepath.EvalSymlinks(filepath.Join(l.dir, filepath.FromSlash(include)))
	if err != nil {
		return "", fmt.Errorf("%w: include %q: %w", manifest.ErrInvalid, include, err)
	}

	if rel, err := filepath.Rel(l.dir, where); err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%w: include %q is not a file of the project", manifest.ErrInvalid, include)
	}

	return where, nil
}

func manifestPath(dir string) string {
	return filepath.Join(dir, manifest.Directory, manifest.File)
}
