//go:build !windows

package storetest

import (
	"os"
	"path/filepath"
	"testing"
)

// Hold makes the system refuse to move an entry of a store out of its
// directory until the function it returns is called, as Windows does for the
// tree a running program was started from.
func Hold(t *testing.T, entry string) (release func()) {
	t.Helper()

	if os.Geteuid() == 0 {
		t.Skip("the system refuses root nothing a directory's mode does")
	}

	// A directory that cannot be written loses no entry.
	parent := filepath.Dir(entry)

	was, err := os.Lstat(parent)
	if err != nil {
		t.Fatal(err)
	}

	mode := func(mode os.FileMode) {
		if err := os.Chmod(parent, mode); err != nil {
			t.Fatal(err)
		}
	}

	mode(was.Mode().Perm() &^ writable)

	return func() { mode(was.Mode().Perm()) }
}
