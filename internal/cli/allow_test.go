package cli_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/tooltest"
)

// installed is a directory holding hermetic and the launcher that ships beside
// it, as an installation does: hermetic is this test binary, the launcher is
// built.
func installed(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()

	build := exec.CommandContext(t.Context(), "go", "build", "-o", filepath.Join(dir, "hermetic-launch"+tooltest.Exe()),
		"github.com/forkcloser/hermetic/cmd/hermetic-launch")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the launcher: %v\n%s", err, output)
	}

	return itself(t, dir)
}

// itself puts this test binary in dir under hermetic's name, and returns where.
//
// It is linked, not written: a file this process has open for writing while
// another test starts a child is open in that child too, and running it then
// fails with "text file busy". A copy is what is left where the two
// directories are not on one file system.
func itself(t *testing.T, dir string) string {
	t.Helper()

	placed := filepath.Join(dir, "hermetic"+tooltest.Exe())
	if os.Link(os.Args[0], placed) == nil {
		return placed
	}

	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}

	if err = os.WriteFile(placed, self, 0o755); err != nil {
		t.Fatal(err)
	}

	return placed
}

// basePath is what follows a caller's own directories on its PATH: where Unix
// keeps a shell, and nothing on Windows, whose tools here need none.
func basePath() string {
	if runtime.GOOS == "windows" {
		return ""
	}

	return string(os.PathListSeparator) + "/usr/bin:/bin"
}

// run runs a file as its own process in a directory, as a shell does a typed
// name.
func run(t *testing.T, dir string, environ []string, file string, args ...string) outcome {
	t.Helper()

	var stdout, stderr bytes.Buffer

	command := exec.CommandContext(t.Context(), file, args...)
	command.Dir = dir
	command.Env = environ
	command.Stdout, command.Stderr = &stdout, &stderr

	err := command.Run()

	if exit, exited := errors.AsType[*exec.ExitError](err); exited {
		return outcome{exit.ExitCode(), stdout.String(), said(stderr.String())}
	}

	if err != nil {
		t.Fatal(err)
	}

	return outcome{0, stdout.String(), said(stderr.String())}
}

func TestATypedNameRunsSealedOnceTheProjectIsAllowed(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	hermetic := installed(t)
	links := filepath.Join(rigged.home, "bin")
	typed := filepath.Join(links, "greet"+tooltest.Exe())

	// What the name means when hermetic stands aside.
	elsewhere := t.TempDir()
	if err := os.WriteFile(
		filepath.Join(elsewhere, "greet"+tooltest.Exe()),
		tooltest.Program(t, "#!/bin/sh\necho elsewhere\n"),
		0o755,
	); err != nil {
		t.Fatal(err)
	}

	within := filepath.Join(rigged.project, "deep", "inside")
	if err := os.MkdirAll(within, 0o755); err != nil {
		t.Fatal(err)
	}

	path := "PATH=" + links + string(os.PathListSeparator) + elsewhere + basePath()
	caller := rigged.environ("TOKEN=secret", "SECRET=not asked for", path)
	asked := append([]string{asHermetic + "=1"}, caller...)

	allowed := run(t, rigged.project, asked, hermetic, "allow")
	if allowed.status != 0 {
		t.Fatalf("allow: %+v", allowed)
	}

	for _, shown := range []string{
		"tool greet v1.0.0", "runs as greet", "gives up authenticity: a test's tool, signed by nobody",
		"sets MODE=plain", "passes the caller's TOKEN", "adds to PATH {project}/scripts", "allowed: " + rigged.project,
	} {
		if !strings.Contains(allowed.stdout, shown) {
			t.Errorf("allow did not show %q:\n%s", shown, allowed.stdout)
		}
	}

	sealed := outcome{0, "MODE=plain WHERE=" + rigged.project + " GOFLAGS=unset TOKEN=secret SECRET=unset\n", ""}

	// The first call has nothing to replay, and asks hermetic.
	if first := run(t, within, asked, typed); first != sealed {
		t.Errorf("the name, typed first: %+v; want %+v", first, sealed)
	}

	// The next has: with nothing to make this binary be hermetic, a call that
	// reached it would run the tests instead.
	if next := run(t, within, caller, typed); next != sealed {
		t.Errorf("the name, typed again: %+v; want %+v", next, sealed)
	}

	if failed := run(
		t,
		within,
		append([]string{"STATUS=7"}, caller...),
		typed,
	); failed.status != 7 ||
		failed.stderr != "" {
		t.Errorf("the name, exiting 7: %+v", failed)
	}

	// Outside any project the name is whatever comes next.
	if outside := run(t, elsewhere, caller, typed); outside != (outcome{0, "elsewhere\n", ""}) {
		t.Errorf("the name, typed outside the project: %+v", outside)
	}

	// A manifest that decides something else was not allowed.
	rigged.manifest(`version = "v1.0.0"` + "\n" + `outside-links = ["a/change/nobody/allowed"]`)
	rigged.must("lock")

	changed := run(t, within, asked, typed)
	if changed.status != 0 || changed.stdout != "elsewhere\n" || !strings.Contains(changed.stderr, "hermetic allow") {
		t.Errorf("the name, after the manifest changed: %+v", changed)
	}

	// The launcher stands aside by itself from then on, and says the same at
	// each call: with nothing to make this binary be hermetic, a call that
	// reached it would run the tests instead.
	if again := run(t, within, caller, typed); again != (outcome{0, "elsewhere\n", changed.stderr}) {
		t.Errorf("the name, typed again after the manifest changed: %+v; want it said again: %q", again, changed.stderr)
	}

	if again := run(t, rigged.project, asked, hermetic, "allow"); again.status != 0 {
		t.Fatalf("allow again: %+v", again)
	}

	if back := run(t, within, asked, typed); back != sealed {
		t.Errorf("the name, allowed again: %+v; want %+v", back, sealed)
	}

	if taken := run(t, rigged.project, asked, hermetic, "disallow"); taken.status != 0 {
		t.Fatalf("disallow: %+v", taken)
	}

	gone := run(t, within, asked, typed)
	if gone.status != 0 || gone.stdout != "elsewhere\n" || !strings.Contains(gone.stderr, "nobody allowed it yet") {
		t.Errorf("the name, once disallowed: %+v", gone)
	}

	// With nothing next, the name is not found, as a shell says it.
	alone := rigged.environ("PATH=" + links)

	missing := run(t, elsewhere, alone, typed)
	if missing.status != cli.ExitNotFound || missing.stderr != "hermetic: command not found: greet\n" {
		t.Errorf("the name, with nothing next: %+v", missing)
	}
}

func TestANameIsLinkedBeforeTheProjectIsAllowed(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	links := filepath.Join(rigged.home, "bin")
	typed := filepath.Join(links, "greet"+tooltest.Exe())

	elsewhere := t.TempDir()
	if err := os.WriteFile(
		filepath.Join(elsewhere, "greet"+tooltest.Exe()),
		tooltest.Program(t, "#!/bin/sh\necho elsewhere\n"),
		0o755,
	); err != nil {
		t.Fatal(err)
	}

	path := "PATH=" + links + string(os.PathListSeparator) + elsewhere + basePath()
	caller := rigged.environ(path)
	asked := append([]string{asHermetic + "=1"}, caller...)

	if _, err := os.Lstat(typed); err == nil {
		t.Fatal("the name is linked before any command worked on the project")
	}

	// A command that works on the project links its names: nobody allowed
	// anything yet.
	rigged.must("lock")

	if _, err := os.Lstat(typed); err != nil {
		t.Fatalf("lock did not link the name: %v", err)
	}

	// The link grants nothing: the name is what comes next, and hermetic says
	// why, where before it had no part in the call.
	stood := run(t, rigged.project, asked, typed)
	if stood.status != 0 || stood.stdout != "elsewhere\n" || !strings.Contains(stood.stderr, "nobody allowed it yet") {
		t.Errorf("the name, linked and not allowed: %+v", stood)
	}

	if again := run(t, rigged.project, caller, typed); again != stood {
		t.Errorf("the name, typed again: %+v; want the same said again: %+v", again, stood)
	}

	rigged.must("allow")

	if sealed := run(
		t,
		rigged.project,
		asked,
		typed,
	); sealed.status != 0 ||
		!strings.HasPrefix(sealed.stdout, "MODE=plain") {
		t.Errorf("the name, once allowed: %+v", sealed)
	}
}

func TestAllowKeepsTheApprovalWhenItCannotLink(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	// A hermetic installed alone, with no launcher beside it.
	alone := itself(t, t.TempDir())

	refused := run(t, rigged.project, append([]string{asHermetic + "=1"}, rigged.environ()...), alone, "allow")
	if refused.status != cli.ExitFailure || !strings.Contains(refused.stderr, "install the launcher") {
		t.Errorf("allow with no launcher to install: %+v", refused)
	}

	if !strings.Contains(refused.stdout, "allowed: "+rigged.project) {
		t.Errorf("allow did not say it allowed:\n%s", refused.stdout)
	}

	approvals, err := filepath.Glob(filepath.Join(rigged.home, "projects", "*", "approval.json"))
	if err != nil || len(approvals) != 1 {
		t.Errorf("approvals kept: %v, %v; want one", approvals, err)
	}
}
