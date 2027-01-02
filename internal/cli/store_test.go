package cli_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"go.farcloser.world/filesystem/flock"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/store/storetest"
	"github.com/forkcloser/hermetic/internal/tooltest"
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

// begun starts hermetic as its own process, and returns what gives what it
// left once it has ended.
func (r rig) begun(environ []string, args ...string) (ended <-chan struct{}, result func() outcome) {
	r.t.Helper()

	var stdout, stderr bytes.Buffer

	command := exec.CommandContext(r.t.Context(), os.Args[0], args...)
	command.Dir = r.project
	command.Env = slices.Concat(environ, []string{asHermetic + "=1"})
	command.Stdout, command.Stderr = &stdout, &stderr

	if err := tooltest.Start(command); err != nil {
		r.t.Fatal(err)
	}

	var (
		err  error
		done = make(chan struct{})
	)

	go func() {
		defer close(done)

		err = command.Wait()
	}()

	return done, func() outcome {
		r.t.Helper()

		<-done

		return left(r.t, command, err, &stdout, &stderr)
	}
}

// A pruning keeps the records of use to itself from when it reads them to the
// end of its removal. A project prepared meanwhile waits: its record is not
// one the pruning read too early to spare its tree by.
func TestAProjectPreparedWhileStorePruneRunsIsPreparedAfterIt(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	// What fetches the tool again is started sealed, and trusts the test's
	// publisher by what the project passes it.
	rigged.write(strings.Replace(rigged.manifestText(), `pass-env = ["TOKEN",`,
		`pass-env = ["`+trusting+`", "TOKEN",`, 1))
	rigged.must("lock")
	rigged.must("install")

	trusted := filepath.Join(t.TempDir(), "publisher.pem")
	if err := os.WriteFile(trusted, rigged.publisher.Certificate, 0o600); err != nil {
		t.Fatal(err)
	}

	environ := rigged.environ("PATH=/usr/bin:/bin", trusting+"="+trusted)
	greeted := "MODE=plain WHERE=" + rigged.project + " GOFLAGS=unset TOKEN=unset SECRET=unset\n"

	// The pruning is stopped where it removes: another holds the lock of the
	// prunings, as a pruning under way does.
	another, err := flock.TryExclusive(filepath.Join(rigged.home, "store", "pruners.lock"))
	if err != nil {
		t.Fatal(err)
	}

	stopped, pruned := rigged.begun(environ, "store", "prune", "--unused-for", "0")

	// It has read the records once nobody else can have their lock.
	for {
		mine, busy := flock.TryExclusive(filepath.Join(rigged.home, "using"))
		if errors.Is(busy, flock.ErrLockWouldBlock) {
			break
		}

		if busy == nil {
			_ = mine.Unlock()
		}

		select {
		case <-stopped:
			t.Fatalf("the pruning ended with the lock of the prunings held by another: %+v", pruned())
		case <-time.After(time.Millisecond):
		}
	}

	ended, prepared := rigged.begun(environ, "exec", "--", "greet")

	// A project that did not wait has ended by now, its tree about to be
	// removed: the one that waits cannot end before the pruning does.
	select {
	case <-ended:
		t.Errorf("exec ended while the pruning held the records: %+v", prepared())
	case <-time.After(2 * time.Second):
	}

	if err = another.Unlock(); err != nil {
		t.Fatal(err)
	}

	if removed := pruned(); removed.status != 0 ||
		!strings.HasPrefix(removed.stdout, "removed 1 trees and 1 downloads, ") {
		t.Errorf("store prune --unused-for 0, once let go: %+v", removed)
	}

	// The project finds the store as the pruning left it, and fetches.
	if ran := prepared(); ran.status != 0 || ran.stdout != greeted {
		t.Errorf("exec, prepared while the pruning ran: %+v", ran)
	}

	if ran := rigged.child(environ, "exec", "--offline", "--", "greet"); ran.status != 0 || ran.stdout != greeted {
		t.Errorf("exec --offline after the pruning: %+v; want the tree held", ran)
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
