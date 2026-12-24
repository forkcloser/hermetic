package location_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/forkcloser/hermetic/internal/location"
)

// link makes a symbolic link, or skips the test where none can be made.
func link(t *testing.T, target, at string) {
	t.Helper()

	if err := os.Symlink(target, at); err != nil {
		t.Skipf("no symbolic link can be made here: %v", err)
	}
}

// A location is made beneath its root, which is made too when it is not
// there, and its path is the root's with what is under it.
func TestALocationIsMadeBeneathItsRoot(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "kept", "state")
	made := location.Location{Root: root, Under: "go/mod"}

	if got, want := made.Dir(), filepath.Join(root, "go", "mod"); got != want {
		t.Errorf("Dir = %q, want %q", got, want)
	}

	// Twice: one that is there is not an error.
	for range 2 {
		if err := made.Make(); err != nil {
			t.Fatal(err)
		}
	}

	if info, err := os.Stat(made.Dir()); err != nil || !info.IsDir() {
		t.Errorf("Make did not make %s: %v", made.Dir(), err)
	}
}

// A symbolic link on the way is followed while it stays beneath the root, and
// the location is refused when the link leads out of it, by a relative path
// or by an absolute one, with nothing made where the link leads.
func TestALocationIsNotMadePastALinkOutOfItsRoot(t *testing.T) {
	t.Parallel()

	root, outside := t.TempDir(), t.TempDir()

	if err := os.Mkdir(filepath.Join(root, "real"), 0o755); err != nil {
		t.Fatal(err)
	}

	link(t, "real", filepath.Join(root, "inside"))
	link(t, outside, filepath.Join(root, "absolute"))
	link(t, filepath.Join("..", filepath.Base(outside)), filepath.Join(root, "relative"))

	if err := (location.Location{Root: root, Under: "inside/made"}).Make(); err != nil {
		t.Errorf("Make, through a link that stays beneath the root = %v", err)
	}

	if info, err := os.Stat(filepath.Join(root, "real", "made")); err != nil || !info.IsDir() {
		t.Errorf("the location was not made through the link: %v", err)
	}

	for _, under := range []string{"absolute/made", "relative/made", "absolute", "relative"} {
		if err := (location.Location{Root: root, Under: under}).Make(); err == nil {
			t.Errorf("Make of %s, past a link out of the root, made it", under)
		}
	}

	if left, err := os.ReadDir(outside); err != nil || len(left) != 0 {
		t.Errorf("where the links lead holds %v, %v; want nothing made there", left, err)
	}
}
