package store

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	xos "github.com/forkcloser/go-xos"
)

// An entry is on disk before the store says it checked it: a mark that survived a
// power loss its entry did not would vouch for content that is no longer there.
//
// A tree is many files, and flushing each one through to the platter is slow
// where the platform makes that a separate, costly step. So each file and each
// directory is handed over to the disk as it is finished, with [handOver], and
// one [settle] at the end makes all of it durable.

// settle makes durable everything handed over to the disk so far, through the
// directory at path.
func settle(path string) error {
	return flushDirectory(path, (*os.File).Sync)
}

// flushDirectory flushes the directory at path: the names it holds, not what they
// name. It does nothing where a directory cannot be flushed.
func flushDirectory(path string, flush func(*os.File) error) error {
	if !flushesDirectories {
		return nil
	}

	directory, err := xos.Open(path) // #nosec G304 -- a path of the store's own making.
	if err != nil {
		return fmt.Errorf("flush %s: %w", path, err)
	}

	defer directory.Close() //nolint:errcheck // read only: nothing to lose at close.

	if err := flush(directory); err != nil {
		return fmt.Errorf("flush %s: %w", path, err)
	}

	return nil
}

// persist makes durable an entry this store did not write: one restored from
// elsewhere may still be in memory alone when it is checked, and a mark must not
// outlive the content it vouches for. It does nothing where a read-only file
// cannot be flushed.
func persist(path string) error {
	if !flushesReadOnly {
		return nil
	}

	err := filepath.WalkDir(path, func(visited string, item fs.DirEntry, err error) error {
		// A link is a name in its directory, flushed with it.
		if err != nil || !(item.Type().IsRegular() || (item.IsDir() && flushesDirectories)) {
			return err
		}

		// #nosec G304 G122 -- flushed, neither read nor written: a swapped link loses nothing.
		file, err := xos.Open(visited)
		if err != nil {
			return err //nolint:wrapcheck // wrapped below, with the entry.
		}

		defer file.Close() //nolint:errcheck // read only: nothing to lose at close.

		return handOver(file)
	})
	if err != nil {
		return fmt.Errorf("flush %s: %w", path, err)
	}

	return settle(filepath.Dir(path))
}
