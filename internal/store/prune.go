package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	xos "go.farcloser.world/xos"

	"github.com/forkcloser/hermetic/internal/digest"
)

// Pruned is what a pruning removed, or would have.
type Pruned struct {
	// Trees and Blobs count the entries; Bytes is the size of their files.
	Trees, Blobs int
	Bytes        int64
}

// ErrLeft is the error of a pruning that removed what it could and left
// entries the system would not let go of.
var ErrLeft = errors.New("the store still holds what it could not remove")

// Prune removes the entries no digest of keep names and that were committed
// before a moment, and says what they were; with dry, it removes nothing and says
// the same.
//
// An entry committed since that moment is spared whatever keep says: its writer
// may not have said yet what it is for. An entry leaves the store by one rename,
// so that none is ever half there, and what a pruning that died leaves is what
// any dead writer leaves.
//
// One pruning runs at a time, and another waits for it, with the context: an
// entry is one pruning's to remove and to count.
//
// An entry the system refuses to move stays as it was, checked: Windows holds
// the tree a running program was started from. The rest is removed and counted,
// and the error is [ErrLeft], with each entry left and why.
//
// A pruning that fails says what it had removed by then, with its error.
func (s *Store) Prune(ctx context.Context, keep map[digest.Digest]bool, before time.Time, dry bool) (Pruned, error) {
	var (
		removed Pruned
		left    []error
	)

	for _, kind := range []string{trees, blobs} {
		done, err := s.pruning(ctx, kind)
		if err != nil {
			return removed, err
		}

		swept, err := s.unkept(kind, keep, before, dry)

		done()

		if err != nil {
			return removed, err
		}

		removed.Bytes += swept.bytes
		left = append(left, swept.left...)

		if kind == trees {
			removed.Trees = swept.count
		} else {
			removed.Blobs = swept.count
		}
	}

	if len(left) != 0 {
		return removed, fmt.Errorf("%w: %w", ErrLeft, errors.Join(left...))
	}

	return removed, nil
}

// swept is what pruning one kind of entry did: the count and size of those it
// removed, and an error for each it could not.
type swept struct {
	count int
	bytes int64
	left  []error
}

// unkept removes the entries of one kind.
func (s *Store) unkept(kind string, keep map[digest.Digest]bool, before time.Time, dry bool) (swept, error) {
	entries, err := s.entries(kind)
	if err != nil {
		return swept{}, err
	}

	var did swept

	for _, path := range entries {
		name, info, stale := unkeptAt(path, keep, before)
		if !stale {
			continue
		}

		held := size(path)

		if !dry {
			removed, err := s.remove(kind, name, path, info.Mode().Perm())
			if err != nil {
				did.left = append(did.left, err)
			}

			if !removed {
				continue
			}
		}

		did.bytes += held
		did.count++
	}

	return did, nil
}

// entries is the paths the entries of one kind are at, among whatever else is
// beside them: <algorithm>/<two digits>/<digest>.
func (s *Store) entries(kind string) ([]string, error) {
	const levels = 3

	// The directories are read, one level after the other: the store's own
	// path is no pattern, whatever its name holds.
	level := []string{s.kind(kind)}

	for range levels {
		var below []string

		for _, dir := range level {
			// What the blobs' directory holds is listed beneath it: an entry
			// found through a link out of it is not the store's to remove.
			if kind == blobs {
				if err := s.within(dir); err != nil {
					return nil, err
				}
			}

			held, err := listed(dir)
			if err != nil {
				return nil, err
			}

			below = append(below, held...)
		}

		level = below
	}

	return level, nil
}

// within refuses a path under the blobs' directory that leads out of it.
func (s *Store) within(path string) error {
	name, err := filepath.Rel(s.places.Blobs, path)
	if err != nil {
		return fmt.Errorf("list the store: %w", err)
	}

	err = s.beneath(func(downloads *os.Root) error {
		_, looked := downloads.Stat(name)

		return looked //nolint:wrapcheck // wrapped by beneath.
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("list the store: %w", err)
	}

	return nil
}

// listed is the paths of what a directory holds, and none when it is not there
// or is not a directory.
func listed(dir string) ([]string, error) {
	held, err := xos.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		if found, looked := os.Stat(dir); looked == nil && !found.IsDir() {
			return nil, nil
		}

		return nil, fmt.Errorf("list the store: %w", err)
	}

	paths := make([]string, 0, len(held))

	for _, each := range held {
		paths = append(paths, filepath.Join(dir, each.Name()))
	}

	return paths, nil
}

// unkeptAt is the entry at a path of the store, as it is listed, and whether a
// pruning removes it.
func unkeptAt(path string, keep map[digest.Digest]bool, before time.Time) (digest.Digest, fs.FileInfo, bool) {
	algorithm := filepath.Base(filepath.Dir(filepath.Dir(path)))

	// What has no digest for a name is not an entry, and not the store's to
	// remove.
	name, err := digest.Parse(algorithm + ":" + filepath.Base(path))
	if err != nil || keep[name] {
		return digest.Digest{}, nil, false
	}

	info, err := os.Lstat(path)
	if err != nil || !info.ModTime().Before(before) {
		return digest.Digest{}, nil, false
	}

	return name, info, true
}

// remove takes one entry out of the store, or leaves it as it was: mode is the
// one it has. It reports whether the entry left by this call.
func (s *Store) remove(kind string, name digest.Digest, path string, mode fs.FileMode) (bool, error) {
	err := s.aside(kind, name, path)
	if err == nil {
		return true, nil
	}

	// Nothing of the store's but a pruning takes an entry out, so one that is
	// gone was taken from outside: it is not left.
	if _, gone := os.Lstat(path); errors.Is(gone, fs.ErrNotExist) {
		return false, nil
	}

	// The entry never moved, and stays as it was.
	if kind == trees {
		return false, errors.Join(err, os.Chmod(path, mode))
	}

	return false, err
}

// aside moves an entry out of the store, and discards it.
func (s *Store) aside(kind string, name digest.Digest, path string) error {
	// A directory moves to another only when it can be written.
	if kind == trees {
		if err := os.Chmod(path, directoryMode); err != nil { // #nosec G302 -- a directory, on its way out.
			return fmt.Errorf("remove %s from the store: %w", name, err)
		}
	}

	aside, err := os.MkdirTemp(s.temporary(kind), "pruned-")
	if err != nil {
		return fmt.Errorf("remove %s from the store: %w", name, err)
	}

	defer discard(aside)

	if err := xos.Rename(path, filepath.Join(aside, "entry")); err != nil {
		return fmt.Errorf("remove %s from the store: %w", name, err)
	}

	return nil
}

// size is the size of the files of an entry, as well as it can be read.
func size(path string) int64 {
	var total int64

	_ = filepath.WalkDir(path, func(_ string, each fs.DirEntry, err error) error {
		if err != nil || !each.Type().IsRegular() {
			return nil //nolint:nilerr // a size is said as well as it can be read.
		}

		if info, err := each.Info(); err == nil {
			total += info.Size()
		}

		return nil
	})

	return total
}
