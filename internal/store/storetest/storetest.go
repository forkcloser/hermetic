// Package storetest helps tests that keep a store in a temporary directory.
package storetest

import (
	"io/fs"
	"os"
	"testing"
)

const writable = 0o755

// Writable has dir made writable again when the test ends. A store's entries are
// read-only, directories included, and [testing.T.TempDir] cannot remove what it
// cannot write. Call it after the TempDir that holds dir, so that it runs before
// the removal.
func Writable(t *testing.T, dir string) {
	t.Helper()

	t.Cleanup(func() {
		under, err := os.OpenRoot(dir)
		if err != nil {
			return
		}

		defer under.Close() //nolint:errcheck // a directory handle: nothing to lose at close.

		_ = fs.WalkDir(under.FS(), ".", func(name string, item fs.DirEntry, err error) error {
			if err == nil && item.IsDir() {
				_ = under.Chmod(name, writable)
			}

			return nil
		})
	})
}
