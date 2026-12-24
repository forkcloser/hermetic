package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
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
