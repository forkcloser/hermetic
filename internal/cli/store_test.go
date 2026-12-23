package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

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
