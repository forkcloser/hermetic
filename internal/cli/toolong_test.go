package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/textfile"
)

// named is a name a tool is run by, one of many that make a file long. What
// reads a manifest or a lock compares each name of a table with the others,
// in a time that grows with the square of their number and that the race
// detector multiplies, and a command run in this process keeps every test's
// children from starting meanwhile ([tooltest.Writing]): the names are long,
// so that few of them make the length.
func named(index int) string {
	return fmt.Sprintf("n%05d%s", index, strings.Repeat("x", 150))
}

// A lock says each name a tool is run by once for each platform, so a
// manifest hermetic reads can ask for a lock it would not: that lock is not
// written, where it would stop every command of the project, lock among them.
func TestALockTooLongToBeReadIsNotWritten(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	other := "linux/arm64"
	if host.String() == other {
		other = "linux/amd64"
	}

	system, architecture, _ := strings.Cut(other, "/")
	// A script, which Linux runs whatever this system is: the program this
	// system runs is, on Windows, one built for Windows, which a lock refuses
	// for Linux.
	rigged.publisher.Set("/greet/v1.0.0/greet-"+system+"-"+architecture, []byte(greet))

	var names strings.Builder

	const many = 900

	for index := range many {
		fmt.Fprintf(&names, `%s = "greet-{os}-{arch}{exe}", `, named(index))
	}

	written := filepath.Join(rigged.project, manifest.Directory, manifest.File)
	content := rigged.read(written)
	content = strings.Replace(content, `platforms = ["`+host.String()+`"]`,
		`platforms = ["`+host.String()+`", "`+other+`"]`, 1)
	content = strings.Replace(content, `provides = { `, `provides = { `+names.String(), 1)

	if len(content) > textfile.Most || !strings.Contains(content, other) || !strings.Contains(content, named(many-1)) {
		t.Fatalf("the manifest holds %d bytes; want one hermetic reads, of two platforms and many names", len(content))
	}

	if err := os.WriteFile(written, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	lock := filepath.Join(rigged.project, manifest.Directory, lockfile.File)

	refused := rigged.hermetic(rigged.environ(), "lock")
	if refused.status != cli.ExitFailure || !strings.Contains(refused.stderr, lock+" would hold") ||
		!strings.Contains(refused.stderr, fmt.Sprintf("holds %d at most", textfile.Most)) ||
		!strings.Contains(refused.stderr, "a manifest it includes") {
		t.Errorf("lock: %+v; want it refused, with the bound and what a project does past it", refused)
	}

	if _, err := os.Stat(lock); !os.IsNotExist(err) {
		t.Errorf("a lock was written: %v", err)
	}

	// The project is as it was: what reads it says it is not locked.
	if unlocked := rigged.hermetic(rigged.environ(), "install"); unlocked.status != cli.ExitStale {
		t.Errorf("install after the refusal: %+v; want a project that is not locked", unlocked)
	}
}

// An add whose lock would be too long to be read writes neither file: the
// manifest written alone would leave a project that is not locked, and that no
// lock can be written for.
func TestAnAddWhoseLockWouldBeTooLongWritesNothing(t *testing.T) {
	t.Parallel()

	rigged, _ := unaddedRig(t)
	rigged.must("add", greetRepository+"@1.0.0", "--name", "old", "--opt-out", "authenticity=none")

	lock := filepath.Join(rigged.project, manifest.Directory, lockfile.File)
	first := rigged.manifestText()

	// The tool's one file under more names, each the length of the others: the
	// lock grows by as much for each.
	locked := func(names int) int {
		t.Helper()

		var more strings.Builder

		for index := range names {
			fmt.Fprintf(&more, `%s = "greet-{version}/bin/greet`+placed()+`", `, named(index))
		}

		content := strings.Replace(first, `provides = { greet = `, `provides = { `+more.String()+`salute = `, 1)
		if content == first {
			t.Fatalf("the manifest names its tool's program another way:\n%s", first)
		}

		rigged.write(content)
		rigged.must("lock")

		return len(rigged.read(lock))
	}

	one, many := locked(1), locked(101)
	each := (many - one) / 100
	most := 1 + (textfile.Most-one)/each

	if held := locked(most); held > textfile.Most || held+each <= textfile.Most {
		t.Fatalf("a lock of %d names holds %d bytes; want the longest one hermetic reads", most, held)
	}

	wrote, held := rigged.manifestText(), rigged.read(lock)

	refused := rigged.hermetic(rigged.environ(), "add", greetRepository, "--opt-out", "authenticity=none")
	if refused.status != cli.ExitFailure || !strings.Contains(refused.stderr, lock+" would hold") {
		t.Errorf("add: %+v; want it refused for the lock it would write", refused)
	}

	if rigged.manifestText() != wrote || rigged.read(lock) != held {
		t.Errorf("add wrote: the manifest is changed, %v; the lock is, %v",
			rigged.manifestText() != wrote, rigged.read(lock) != held)
	}

	// The project is the one that was locked.
	if installed := rigged.hermetic(rigged.environ(), "install"); installed.status != 0 {
		t.Errorf("install after the refusal: %+v", installed)
	}
}
