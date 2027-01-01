package cli_test

import (
	"bytes"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/root"
	"github.com/forkcloser/hermetic/internal/store/storetest"
	"github.com/forkcloser/hermetic/internal/tooltest"
)

func TestVerifyHoldsWhatASourceServesTodayToTheLock(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	lockPath := filepath.Join(rigged.project, manifest.Directory, "hermetic.lock")

	if unlocked := rigged.hermetic(rigged.environ(), "verify"); unlocked.status != cli.ExitStale {
		t.Errorf("verify, with no lock: %+v; want exit %d", unlocked, cli.ExitStale)
	}

	rigged.must("lock")

	locked, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}

	before := rigged.publisher.Requests(rigged.asset)

	if verified := rigged.must("verify"); verified != "greet: what its source serves is what the lock records\n" {
		t.Errorf("verify = %q", verified)
	}

	// From the source, whatever the store holds.
	if fetched := rigged.publisher.Requests(rigged.asset) - before; fetched != 1 {
		t.Errorf("verify fetched the file %d times; want once", fetched)
	}

	gives := rigged.hermetic(rigged.environ(), "verify", "--no-opt-outs")
	if gives.status != cli.ExitUnverified ||
		!strings.Contains(gives.stderr, "greet gives up authenticity: a test's tool, signed by nobody") {
		t.Errorf("verify --no-opt-outs: %+v; want exit %d, naming what is given up", gives, cli.ExitUnverified)
	}

	if unknown := rigged.hermetic(rigged.environ(), "verify", "nothing"); unknown.status != cli.ExitUnknown {
		t.Errorf("verify of a package the project has not: %+v; want exit %d", unknown, cli.ExitUnknown)
	}

	// The publisher replaces the file of a version already released.
	rigged.publisher.Set(rigged.asset, []byte("#!/bin/sh\necho replaced\n"))

	replaced := rigged.hermetic(rigged.environ(), "verify", "greet")
	if replaced.status != cli.ExitUnverified ||
		!strings.Contains(replaced.stderr, "greet resolves today to what the lock does not record") {
		t.Errorf("verify, the file replaced: %+v; want exit %d", replaced, cli.ExitUnverified)
	}

	if after, err := os.ReadFile(lockPath); err != nil || !bytes.Equal(after, locked) {
		t.Errorf("verify wrote the lock: %v\n%s", err, after)
	}
}

// stored is every file and directory of a root's store and of its downloads, by
// its path under the root.
func stored(t *testing.T, home string) []string {
	t.Helper()

	var found []string

	for _, dir := range []string{"store", "downloads"} {
		err := filepath.WalkDir(filepath.Join(home, dir), func(path string, _ fs.DirEntry, err error) error {
			if err != nil {
				return err
			}

			under, err := filepath.Rel(home, path)
			found = append(found, filepath.ToSlash(under))

			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	return found
}

// verify looks at what the sources serve and keeps none of it: a root that held
// the project's tools holds what it held, and one that held nothing holds
// nothing, though the file was fetched for it.
func TestVerifyLeavesTheStoreAsItFoundIt(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	before := stored(t, rigged.home)

	rigged.must("verify")

	if after := stored(t, rigged.home); !slices.Equal(after, before) {
		t.Errorf("verify left the store holding\n%s\nwant what it held:\n%s",
			strings.Join(after, "\n"), strings.Join(before, "\n"))
	}

	// Another root, whose store holds nothing.
	empty := t.TempDir()
	storetest.Writable(t, empty)

	elsewhere := []string{root.HomeVariable + "=" + empty, "HOME=" + empty}
	fetched := rigged.publisher.Requests(rigged.asset)

	if verified := rigged.hermetic(elsewhere, "verify"); verified.status != 0 {
		t.Fatalf("verify, in a root that holds nothing: %+v", verified)
	}

	if rigged.publisher.Requests(rigged.asset) == fetched {
		t.Error("verify, in a root that holds nothing, did not fetch the file")
	}

	// A store that holds nothing is its directories and the files its locks
	// are taken on.
	for _, path := range stored(t, empty) {
		info, err := os.Lstat(filepath.Join(empty, path))
		if err != nil {
			t.Fatal(err)
		}

		if !info.IsDir() && !strings.HasSuffix(path, ".lock") ||
			strings.HasPrefix(path, "store/tmp/") || strings.HasPrefix(path, "downloads/tmp/") {
			t.Errorf("verify left %s in a store that held nothing", path)
		}
	}
}

// A verify that is killed leaves what it had fetched to the next command that
// opens the store, which removes it as it does what any writer left.
func TestWhatAVerifyThatWasKilledLeftIsRemoved(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	trusted := filepath.Join(t.TempDir(), "publisher.pem")
	if err := os.WriteFile(trusted, rigged.publisher.Certificate, 0o600); err != nil {
		t.Fatal(err)
	}

	// The publisher takes the request for the file and never answers it: the
	// verify is then in the middle of its check.
	asked := make(chan struct{})

	once := sync.OnceFunc(func() { close(asked) })

	rigged.publisher.Handle(rigged.asset, func(_ http.ResponseWriter, request *http.Request) {
		once()
		<-request.Context().Done()
	})

	command := exec.CommandContext(t.Context(), os.Args[0], "verify")
	command.Dir = rigged.project
	command.Env = slices.Concat(rigged.environ(trusting+"="+trusted), []string{asHermetic + "=1"})

	if err := tooltest.Start(command); err != nil {
		t.Fatal(err)
	}

	select {
	case <-asked:
	case <-t.Context().Done():
		t.Fatal("verify never asked for the file")
	}

	if err := command.Process.Kill(); err != nil {
		t.Fatal(err)
	}

	_ = command.Wait()

	temporary := filepath.Join(rigged.home, "store", "tmp")

	if left, err := os.ReadDir(temporary); err != nil || len(left) == 0 {
		t.Fatalf("a verify killed at its check left %v in %s, %v; want its scratch store", left, temporary, err)
	}

	// The sweep is of the first command that finds the dead writer's lock free,
	// and Windows gives back the locks of a process that ended in its own time,
	// which may be after the process is seen to have ended.
	for patience := time.Now().Add(time.Minute); ; {
		rigged.must("install")

		left, err := os.ReadDir(temporary)
		if err != nil {
			t.Fatal(err)
		}

		if len(left) == 0 {
			break
		}

		if time.Now().After(patience) {
			t.Fatalf("the commands after a verify that was killed left %v in %s", left, temporary)
		}
	}
}

// What hermetic says in several rows is written a row each: a line break of its
// own is not one of a file's.
func TestAnErrorOfSeveralRowsIsWrittenARowEach(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	gives := rigged.hermetic(rigged.environ(), "verify", "--no-opt-outs")
	if want := "error: protections are given up\n" +
		"greet gives up authenticity: a test's tool, signed by nobody\n"; gives.stderr != want {
		t.Errorf("verify --no-opt-outs said %q, want %q", gives.stderr, want)
	}

	lockPath := filepath.Join(rigged.project, manifest.Directory, lockfile.File)
	locked := rigged.read(lockPath)

	resized := strings.Replace(locked, "size = ", "size = 1", 1)
	if err := os.WriteFile(lockPath, []byte(resized), 0o600); err != nil {
		t.Fatal(err)
	}

	differs := rigged.hermetic(rigged.environ(), "verify")
	rows := strings.Split(strings.TrimSuffix(differs.stderr, "\n"), "\n")

	if differs.status != cli.ExitUnverified ||
		!slices.Contains(
			rows,
			"error: nothing authenticates the tool: greet resolves today to what the lock does not record",
		) ||
		!slices.Contains(rows, "locked:") || !slices.Contains(rows, "today:") ||
		!slices.Contains(rows, `version = "v1.0.0"`) || strings.Contains(differs.stderr, `\n`) {
		t.Errorf("verify, the lock recording another size: %+v; want a row for each line of the two entries", differs)
	}

	if err := os.WriteFile(lockPath, []byte(locked), 0o600); err != nil {
		t.Fatal(err)
	}

	faulty := strings.NewReplacer(`MODE = "plain"`, `"1 bad" = "plain"`, `"{project}/scripts"`, `"/elsewhere"`).
		Replace(rigged.manifestText())
	rigged.write(faulty)

	refused := rigged.hermetic(rigged.environ(), "allow")
	rows = strings.Split(strings.TrimSuffix(refused.stderr, "\n"), "\n")

	if refused.status != cli.ExitFailure || len(rows) != 2 ||
		!strings.HasPrefix(rows[0], "error: ") || !strings.Contains(rows[0], `"1 bad" is not a variable's name`) ||
		!strings.Contains(rows[1], `"/elsewhere"`) || strings.Contains(refused.stderr, `\n`) {
		t.Errorf("allow, of a manifest with two faults: %+v; want a row a fault", refused)
	}
}
