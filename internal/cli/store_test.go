package cli_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/store/storetest"
)

func TestStorePruneSparesWhatAProjectRunsFrom(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")
	rigged.must("install")

	environ := rigged.environ("PATH=/usr/bin:/bin")
	greeted := "MODE=plain WHERE=" + rigged.project + " GOFLAGS=unset TOKEN=unset SECRET=unset\n"

	// What a project prepared within the window runs from is spared, and so is
	// what was committed a moment ago, whoever it is for.
	for _, arguments := range [][]string{{"store", "prune", "--dry-run"}, {"store", "prune"}} {
		if said := rigged.must(arguments...); !strings.Contains(said, "remove 0 trees and 0 downloads, ") &&
			!strings.Contains(said, "removed 0 trees and 0 downloads, ") {
			t.Errorf("%v = %q", arguments, said)
		}
	}

	if ran := rigged.child(environ, "exec", "--offline", "--", "greet"); ran != (outcome{0, greeted, ""}) {
		t.Errorf("exec --offline after a pruning: %+v", ran)
	}

	// With no window, nothing is anybody's.
	if would := rigged.must(
		"store",
		"prune",
		"--unused-for",
		"0",
		"--dry-run",
	); !strings.HasPrefix(
		would,
		"would remove 1 trees and 1 downloads, ",
	) {
		t.Errorf("store prune --unused-for 0 --dry-run = %q", would)
	}

	if removed := rigged.must(
		"store",
		"prune",
		"--unused-for",
		"0",
	); !strings.HasPrefix(
		removed,
		"removed 1 trees and 1 downloads, ",
	) {
		t.Errorf("store prune --unused-for 0 = %q", removed)
	}

	if ran := rigged.child(environ, "exec", "--offline", "--", "greet"); ran.status != cli.ExitOffline {
		t.Errorf("exec --offline with the tree gone: %+v; want exit %d", ran, cli.ExitOffline)
	}

	// What was removed is fetched again, and is the same.
	rigged.must("install")

	if ran := rigged.child(environ, "exec", "--offline", "--", "greet"); ran != (outcome{0, greeted, ""}) {
		t.Errorf("exec --offline, installed again: %+v", ran)
	}

	if invalid := rigged.hermetic(
		rigged.environ(),
		"store",
		"prune",
		"--unused-for",
		"soon",
	); invalid.status != cli.ExitFailure ||
		!strings.Contains(invalid.stderr, "is not a period") {
		t.Errorf("store prune --unused-for soon: %+v", invalid)
	}
}

// A root is a directory whatever its name holds: a pruning under one named as a
// file pattern spares and removes by what that root holds, never by what the
// roots its name would match do.
func TestStorePruneIsOfTheRootItRunsUnder(t *testing.T) {
	t.Parallel()

	beside := t.TempDir()
	storetest.Writable(t, beside)

	rigged := newRig(t)

	under := func(name string) rig {
		other := rigged
		other.home = filepath.Join(beside, name)

		return other
	}

	// The root named as a pattern holds the tool, which no project of its own
	// runs from: a lock prepares nothing.
	named := under("r[0-9]")
	named.must("lock")

	// The root that pattern matches holds the same tool, and a project that
	// runs from it.
	matched := under("r1")
	matched.must("install")

	environ := matched.environ("PATH=/usr/bin:/bin")
	greeted := "MODE=plain WHERE=" + matched.project + " GOFLAGS=unset TOKEN=unset SECRET=unset\n"

	// What the named root holds settled long ago.
	long := time.Now().Add(-48 * time.Hour)

	for _, dir := range []string{"store", "downloads"} {
		if err := filepath.WalkDir(filepath.Join(named.home, dir), func(path string, _ fs.DirEntry, err error) error {
			return errors.Join(err, os.Chtimes(path, long, long))
		}); err != nil {
			t.Fatal(err)
		}
	}

	// The project of the other root spares nothing here.
	if removed := named.must("store", "prune", "--unused-for", "12h"); !strings.HasPrefix(
		removed, "removed 1 trees and 1 downloads, ",
	) {
		t.Errorf("store prune under the root r[0-9], whose tool no project of its own runs from = %q", removed)
	}

	// Nothing of the other root is this one's to remove, and a name that is no
	// pattern at all is a root like another.
	for _, emptied := range []rig{named, under("r[x")} {
		if removed := emptied.must("store", "prune", "--unused-for", "0"); !strings.HasPrefix(
			removed, "removed 0 trees and 0 downloads, ",
		) {
			t.Errorf("store prune under the root %s, which holds nothing = %q", filepath.Base(emptied.home), removed)
		}
	}

	if ran := matched.child(environ, "exec", "--offline", "--", "greet"); ran != (outcome{0, greeted, ""}) {
		t.Errorf("exec --offline under the root beside, after the prunings: %+v", ran)
	}
}

// A pruning that cannot list what the root's projects run from does not know
// what they would have it spare: it fails, and removes nothing.
func TestStorePruneFailsWhenItCannotListWhatIsUsed(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a directory's mode keeps this user out of nothing")
	}

	rigged := newRig(t)
	rigged.must("lock")
	rigged.must("install")

	projects := filepath.Join(rigged.home, "projects")

	repositories, err := os.ReadDir(projects)
	if err != nil || len(repositories) != 1 {
		t.Fatalf("the directories of the root's projects: %v, %v; want the one of this project", repositories, err)
	}

	checkouts := filepath.Join(projects, repositories[0].Name(), "checkouts")

	environ := rigged.environ("PATH=/usr/bin:/bin")
	greeted := "MODE=plain WHERE=" + rigged.project + " GOFLAGS=unset TOKEN=unset SECRET=unset\n"

	// A directory closed to its user, and one that lists its entries and lets
	// none of them be looked at.
	for _, closed := range []struct {
		dir  string
		mode fs.FileMode
	}{{projects, 0}, {projects, 0o400}, {checkouts, 0}, {checkouts, 0o400}} {
		if err := os.Chmod(closed.dir, closed.mode); err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = os.Chmod(closed.dir, 0o755) })

		failed := rigged.hermetic(rigged.environ(), "store", "prune", "--unused-for", "0")
		if failed.status != cli.ExitFailure || failed.stdout != "" ||
			!strings.Contains(failed.stderr, "read what is used") {
			t.Errorf("store prune with %s at mode %o: %+v", closed.dir, closed.mode, failed)
		}

		if err := os.Chmod(closed.dir, 0o755); err != nil {
			t.Fatal(err)
		}

		if ran := rigged.child(environ, "exec", "--offline", "--", "greet"); ran != (outcome{0, greeted, ""}) {
			t.Errorf("exec --offline after the pruning that failed: %+v", ran)
		}
	}
}

// A pruning that removed entries and then met a directory of the store it could
// not list says what it removed, then what stopped it, and fails.
func TestStorePruneSaysWhatItRemovedBeforeItFailed(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a directory's mode keeps this user out of nothing")
	}

	rigged := newRig(t)
	rigged.must("lock")

	downloads := filepath.Join(rigged.home, "downloads", "blobs", "sha256")
	if err := os.Chmod(downloads, 0); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.Chmod(downloads, 0o755) })

	failed := rigged.hermetic(rigged.environ(), "store", "prune", "--unused-for", "0")
	if failed.status != cli.ExitFailure || !strings.HasPrefix(failed.stdout, "removed 1 trees and 0 downloads, ") ||
		!strings.Contains(failed.stderr, "list the store") {
		t.Errorf("store prune with the downloads closed: %+v", failed)
	}

	if err := os.Chmod(downloads, 0o755); err != nil {
		t.Fatal(err)
	}

	if removed := rigged.must("store", "prune", "--unused-for", "0"); !strings.HasPrefix(
		removed, "removed 0 trees and 1 downloads, ",
	) {
		t.Errorf("store prune once the downloads are open = %q", removed)
	}
}

// A pruning that meets an entry the system will not let go of says what it
// removed, then what it left, and fails: the store is not what was asked for.
func TestStorePruneSaysWhatItLeft(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")
	rigged.must("install")

	entries, err := filepath.Glob(filepath.Join(rigged.home, "store", "trees", "*", "*", "*"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("the trees of the store: %v, %v; want the one of greet", entries, err)
	}

	release := storetest.Hold(t, entries[0])

	left := rigged.hermetic(rigged.environ(), "store", "prune", "--unused-for", "0")
	if left.status != cli.ExitFailure || !strings.HasPrefix(left.stdout, "removed 0 trees and 1 downloads, ") ||
		!strings.Contains(left.stderr, "the store still holds what it could not remove") ||
		!strings.Contains(left.stderr, filepath.Base(entries[0])) {
		t.Errorf("store prune with a tree the system holds: %+v", left)
	}

	release()

	if removed := rigged.must("store", "prune", "--unused-for", "0"); !strings.HasPrefix(
		removed, "removed 1 trees and 0 downloads, ",
	) {
		t.Errorf("store prune once the system let go = %q", removed)
	}
}
