package storetest

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"testing"

	xos "go.farcloser.world/xos"
)

// Hold makes the system refuse to move an entry of a store out of its
// directory until the function it returns is called, as Windows does for the
// tree a running program was started from.
func Hold(t *testing.T, entry string) (release func()) {
	t.Helper()

	under, err := xos.OpenRoot(entry)
	if err != nil {
		t.Fatal(err)
	}

	defer under.Close() //nolint:errcheck // a directory handle: nothing to lose at close.

	// A directory with a file of its own open does not move.
	var open *os.File

	err = fs.WalkDir(under.FS(), ".", func(name string, item fs.DirEntry, err error) error {
		if err != nil || !item.Type().IsRegular() {
			return err
		}

		if open, err = under.Open(name); err != nil {
			return fmt.Errorf("hold %s: %w", name, err)
		}

		return fs.SkipAll
	})
	if err != nil || open == nil {
		t.Fatal(errors.Join(err, fs.ErrNotExist))
	}

	return func() {
		if err := open.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
