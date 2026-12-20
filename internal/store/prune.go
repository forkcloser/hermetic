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

// Prune removes the entries no digest of keep names and that were committed
// before a moment, and says what they were; with dry, it removes nothing and says
// the same.
//
// An entry committed since that moment is spared whatever keep says: its writer
// may not have said yet what it is for. An entry leaves the store by one rename,
// so that none is ever half there, and what a pruning that died leaves is what
// any dead writer leaves.
func (s *Store) Prune(ctx context.Context, keep map[digest.Digest]bool, before time.Time, dry bool) (Pruned, error) {
	var removed Pruned

	for _, kind := range []string{trees, blobs} {
		done, err := s.working(ctx, kind)
		if err != nil {
			return Pruned{}, err
		}

		count, size, err := s.unkept(kind, keep, before, dry)

		done()

		if err != nil {
			return Pruned{}, err
		}

		removed.Bytes += size

		if kind == trees {
			removed.Trees = count
		} else {
			removed.Blobs = count
		}
	}

	return removed, nil
}

// unkept removes the entries of one kind, and returns their count and size.
func (s *Store) unkept(kind string, keep map[digest.Digest]bool, before time.Time, dry bool) (int, int64, error) {
	// <algorithm>/<two digits>/<digest>
	entries, err := filepath.Glob(filepath.Join(s.kind(kind), "*", "*", "*"))
	if err != nil {
		return 0, 0, fmt.Errorf("list the store: %w", err)
	}

	var (
		count int
		total int64
	)

	for _, path := range entries {
		algorithm := filepath.Base(filepath.Dir(filepath.Dir(path)))

		// What has no digest for a name is not an entry, and not the store's to
		// remove.
		name, err := digest.Parse(algorithm + ":" + filepath.Base(path))
		if err != nil || keep[name] {
			continue
		}

		info, err := os.Lstat(path)
		if err != nil || !info.ModTime().Before(before) {
			continue
		}

		total += size(path)
		count++

		if dry {
			continue
		}

		if err := s.remove(kind, name, path); err != nil {
			return 0, 0, err
		}
	}

	return count, total, nil
}

// remove takes one entry out of the store.
func (s *Store) remove(kind string, name digest.Digest, path string) error {
	// The record first: an entry never outlives the word that it was checked.
	if err := os.Remove(s.mark(kind, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove %s from the store: %w", name, err)
	}

	// A directory moves to another only when it can be written.
	if kind == trees {
		if err := os.Chmod(path, directoryMode); err != nil { // #nosec G302 -- a directory, on its way out.
			return fmt.Errorf("remove %s from the store: %w", name, err)
		}
	}

	aside, err := xos.MkdirTemp(s.temporary(kind), "pruned-")
	if err != nil {
		return fmt.Errorf("remove %s from the store: %w", name, err)
	}

	if err := xos.Rename(path, filepath.Join(aside, "entry")); err != nil {
		return fmt.Errorf("remove %s from the store: %w", name, err)
	}

	discard(aside)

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
