// Package storetest helps tests that keep a store in a temporary directory.
package storetest

import (
	"io/fs"
	"testing"

	xos "go.farcloser.world/xos"
)

// The mode of a directory that can be removed, and the bits that let one be
// written.
const (
	removable = 0o755
	writable  = 0o222
)

// Writable has dir made writable again when the test ends. A store's entries are
// read-only, directories included, and [testing.T.TempDir] cannot remove what it
// cannot write. Call it after the TempDir that holds dir, so that it runs before
// the removal.
func Writable(t *testing.T, dir string) {
	t.Helper()

	t.Cleanup(func() {
		under, err := xos.OpenRoot(dir)
		if err != nil {
			return
		}

		defer under.Close() //nolint:errcheck // a directory handle: nothing to lose at close.

		_ = fs.WalkDir(under.FS(), ".", func(name string, item fs.DirEntry, err error) error {
			if err == nil && item.IsDir() {
				_ = under.Chmod(name, removable)
			}

			return nil
		})
	})
}
