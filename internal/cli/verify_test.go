package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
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
