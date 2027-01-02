package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/releasetest"
	"github.com/forkcloser/hermetic/internal/store/storetest"
	"github.com/forkcloser/hermetic/internal/tooltest"
)

const greetRepository = "acme/greet"

func march(day int) time.Time {
	return time.Date(2026, time.March, day, 12, 0, 0, 0, time.UTC)
}

// releasedRig is a project whose one tool is released on a GitHub the rig plays:
// 1.0.0 and 1.1.0 long ago, 1.2.0 yesterday, and a 2.0.0 that is not for general
// use. The project is at 1.0.0, locked.
func releasedRig(t *testing.T) rig {
	t.Helper()

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	publisher := releasetest.Serve(t, nil)
	publisher.Publish(t, greetRepository,
		releasetest.Release{Tag: "v2.0.0-rc.1", Published: march(2), Prerelease: true},
		releasetest.Release{Tag: "v1.2.0", Published: march(19)},
		releasetest.Release{Tag: "v1.1.0", Published: march(10)},
		releasetest.Release{Tag: "v1.0.0", Published: march(1)},
	)

	for _, version := range []string{"1.0.0", "1.1.0", "1.2.0"} {
		publisher.Set(
			"/"+greetRepository+"/releases/download/v"+version+"/greet-"+host.OS()+"-"+host.Arch()+tooltest.Exe(),
			tooltest.Program(t, "#!/bin/sh\necho greet "+version+"\n"),
		)
	}

	projectDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	home := t.TempDir()
	storetest.Writable(t, home)

	rigged := rig{
		t: t, publisher: publisher, project: projectDir, home: home,
		now: func() time.Time { return march(20) },
	}

	rigged.write(`schema = 1
platforms = ["` + host.String() + `"]

[tools.greet]
source = "` + publisher.URL + `/` + greetRepository + `/releases/download/{tag}/greet-{os}-{arch}{exe}"
version = "1.0.0"   # the audited one
tag = "v{version}"
unpack = "none"
provides = { greet = "greet-{os}-{arch}{exe}" }
opt-out.authenticity = "a test's tool, signed by nobody"
`)
	rigged.must("lock")

	return rigged
}

func (r rig) manifestPath() string {
	return filepath.Join(r.project, manifest.Directory, manifest.File)
}

func (r rig) write(content string) {
	r.t.Helper()

	if err := os.MkdirAll(filepath.Dir(r.manifestPath()), 0o755); err != nil {
		r.t.Fatal(err)
	}

	if err := os.WriteFile(r.manifestPath(), []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r rig) read(path string) string {
	r.t.Helper()

	content, err := os.ReadFile(path)
	if err != nil {
		r.t.Fatal(err)
	}

	return string(content)
}

// locked is the version of greet in the lock.
func (r rig) locked() string {
	r.t.Helper()

	lock, err := lockfile.Parse([]byte(r.read(filepath.Join(r.project, manifest.Directory, lockfile.File))))
	if err != nil {
		r.t.Fatal(err)
	}

	return lock.Tools["greet"].Version
}

func TestUpdateTakesTheLatestPastTheCooldown(t *testing.T) {
	t.Parallel()

	rigged := releasedRig(t)
	before := rigged.read(rigged.manifestPath())

	ran := rigged.hermetic(rigged.environ(), "update")
	if ran.status != 0 || ran.stdout != "greet 1.0.0 → 1.1.0\n" {
		t.Fatalf("update: status %d, stdout %q, stderr %q", ran.status, ran.stdout, ran.stderr)
	}

	if !strings.Contains(ran.stderr, "greet 1.2.0 was published 24 hours ago, inside the cooldown of 3 days; "+
		"it is taken from 2026-03-22T12:00:00Z") {
		t.Errorf("the version that waits is not said: %q", ran.stderr)
	}

	// The version's bytes, and no other: the comment is still there.
	if got, want := rigged.read(rigged.manifestPath()), strings.Replace(before, `"1.0.0"`, `"1.1.0"`, 1); got != want {
		t.Errorf("the manifest:\n%s\nwant:\n%s", got, want)
	}

	if got := rigged.locked(); got != "1.1.0" {
		t.Errorf("locked: %s", got)
	}

	if greeted := rigged.child(rigged.environ(), "exec", "--", "greet"); greeted.stdout != "greet 1.1.0\n" {
		t.Errorf("greet: status %d, says %q, %q", greeted.status, greeted.stdout, greeted.stderr)
	}

	// Again: nothing is later and past the cooldown, and nothing changes.
	ran = rigged.hermetic(rigged.environ(), "update", "greet")
	if ran.status != 0 || ran.stdout != "" || !strings.Contains(ran.stderr, "greet 1.1.0 is the latest") {
		t.Errorf("a second update: status %d, stdout %q, stderr %q", ran.status, ran.stdout, ran.stderr)
	}
}

func TestUpdateTakesTheVersionNamedAndSaysItIsYoung(t *testing.T) {
	t.Parallel()

	for _, arguments := range [][]string{{"update", "greet@1.2.0"}, {"update", "--no-cooldown"}} {
		rigged := releasedRig(t)

		ran := rigged.hermetic(rigged.environ(), arguments...)
		if ran.status != 0 || ran.stdout != "greet 1.0.0 → 1.2.0\n" ||
			!strings.Contains(
				ran.stderr,
				"greet 1.2.0 was published 24 hours ago, inside the cooldown of 3 days; taken",
			) {
			t.Errorf("%v: status %d, stdout %q, stderr %q", arguments, ran.status, ran.stdout, ran.stderr)
		}

		if got := rigged.locked(); got != "1.2.0" {
			t.Errorf("%v: locked %s", arguments, got)
		}
	}
}

func TestLockLeavesADecisionToUpdate(t *testing.T) {
	t.Parallel()

	rigged := releasedRig(t)

	// A bump as a bot writes it: the version, edited in the manifest.
	bump := func(version string) {
		content := rigged.read(rigged.manifestPath())
		rigged.write(strings.Replace(content, `version = "`+rigged.locked()+`"`, `version = "`+version+`"`, 1))
	}

	bump("1.2.0")

	ran := rigged.hermetic(rigged.environ(), "lock")
	if ran.status != cli.ExitFailure || !strings.Contains(ran.stderr, "hermetic update greet@1.2.0") {
		t.Fatalf("lock, of a version inside the cooldown: status %d, %q", ran.status, ran.stderr)
	}

	if got := rigged.locked(); got != "1.0.0" {
		t.Errorf("a lock that failed wrote %s", got)
	}

	rigged.must("update", "greet@1.2.0")

	if got := rigged.locked(); got != "1.2.0" {
		t.Errorf("after the decision: locked %s", got)
	}

	bump("1.1.0")

	for _, command := range [][]string{{"lock"}, {"update", "greet@1.1.0"}} {
		ran = rigged.hermetic(rigged.environ(), command...)
		if ran.status != cli.ExitFailure ||
			!strings.Contains(ran.stderr, "hermetic update --allow-downgrade greet@1.1.0") {
			t.Errorf("%v, of an older version: status %d, %q", command, ran.status, ran.stderr)
		}
	}

	rigged.must("update", "--allow-downgrade", "greet@1.1.0")

	if got := rigged.locked(); got != "1.1.0" {
		t.Errorf("after the downgrade: locked %s", got)
	}
}

func TestUpdateWritesNothingWhenItFails(t *testing.T) {
	t.Parallel()

	rigged := releasedRig(t)
	before := rigged.read(rigged.manifestPath())

	for arguments, status := range map[string]int{
		"greet@9.9.9":       cli.ExitFailure,
		"greet@1/0":         cli.ExitFailure,
		"other":             cli.ExitUnknown,
		"greet greet@1.1.0": cli.ExitUsage,
	} {
		ran := rigged.hermetic(rigged.environ(), append([]string{"update"}, strings.Fields(arguments)...)...)
		if ran.status != status {
			t.Errorf("update %s: status %d, want %d: %q", arguments, ran.status, status, ran.stderr)
		}

		if rigged.read(rigged.manifestPath()) != before || rigged.locked() != "1.0.0" {
			t.Errorf("update %s changed the project", arguments)
		}
	}
}

// A tool at a date is told of the latest later one that is past the cooldown,
// with the command that takes it, and of the one inside it with no command:
// taking a version by name gives the cooldown up.
func TestALaterDateInsideTheCooldownIsSaidAndNotNamed(t *testing.T) {
	t.Parallel()

	rigged := releasedRig(t)

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	rigged.publisher.Publish(t, greetRepository,
		releasetest.Release{Tag: "v2026-12-01", Published: march(19)},
		releasetest.Release{Tag: "v2026-11-01", Published: march(10)},
		releasetest.Release{Tag: "v2026-10-01", Published: march(1)},
	)
	rigged.publisher.Set(
		"/"+greetRepository+"/releases/download/v2026-10-01/greet-"+host.OS()+"-"+host.Arch()+tooltest.Exe(),
		tooltest.Program(t, "#!/bin/sh\necho greet 2026-10-01\n"),
	)
	rigged.write(strings.Replace(rigged.read(rigged.manifestPath()), `version = "1.0.0"`, `version = "2026-10-01"`, 1))
	rigged.must("lock")

	before := rigged.read(rigged.manifestPath())

	const told = "greet 2026-10-01 is not for general use (a pre-release, by its name or its publisher's word), " +
		"and no later version is: an update takes none. 2026-11-01 is later; to take it: " +
		"hermetic update greet@2026-11-01. 2026-12-01 is later, published 24 hours ago, inside the cooldown of " +
		"3 days until 2026-03-22T12:00:00Z"

	if got := rigged.must("outdated"); got != told+"\n" {
		t.Errorf("outdated: %q; want %q", got, told)
	}

	ran := rigged.hermetic(rigged.environ(), "update")
	if ran.status != 0 || ran.stdout != "" || !strings.Contains(ran.stderr, told) ||
		rigged.read(rigged.manifestPath()) != before {
		t.Errorf("update: %+v; want nothing taken, and %q", ran, told)
	}

	// With the one past the cooldown gone, the one inside it is named by no
	// command.
	rigged.publisher.Publish(t, greetRepository,
		releasetest.Release{Tag: "v2026-12-01", Published: march(19)},
		releasetest.Release{Tag: "v2026-10-01", Published: march(1)},
	)

	if got := rigged.must("outdated"); strings.Contains(got, "hermetic update") ||
		!strings.Contains(got, "takes none. 2026-12-01 is later, published 24 hours ago, inside the cooldown") {
		t.Errorf("outdated, every later one inside the cooldown: %q", got)
	}
}

func TestOutdated(t *testing.T) {
	t.Parallel()

	rigged := releasedRig(t)
	before := rigged.read(rigged.manifestPath())

	want := "greet 1.0.0 → 1.1.0, published 10 days ago\n" +
		"greet 1.2.0 was published 24 hours ago, inside the cooldown of 3 days; it is taken from 2026-03-22T12:00:00Z\n"

	if got := rigged.must("outdated"); got != want {
		t.Errorf("got %q, want %q", got, want)
	}

	if rigged.read(rigged.manifestPath()) != before || rigged.locked() != "1.0.0" {
		t.Error("outdated changed the project")
	}
}

func TestAToolWhoseVersionsAreNotListed(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	if got := rigged.must("outdated"); !strings.Contains(got, "greet v1.0.0: ") ||
		!strings.Contains(got, "hermetic lists no versions of "+rigged.publisher.URL) {
		t.Errorf("outdated: %q", got)
	}

	// Among every tool it is said and left; named, it is what failed.
	if ran := rigged.hermetic(rigged.environ(), "update"); ran.status != 0 ||
		!strings.Contains(ran.stderr, "hermetic update greet@<version>") {
		t.Errorf("update: status %d, %q", ran.status, ran.stderr)
	}

	if ran := rigged.hermetic(rigged.environ(), "update", "greet"); ran.status != cli.ExitFailure {
		t.Errorf("update greet: status %d, %q", ran.status, ran.stderr)
	}
}

// A lock that cannot be read is not taken for none: locking from nothing would
// hold no file to the digest it had, the one its publisher replaced included.
func TestALockThatCannotBeReadStopsWhatWritesIt(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	path := filepath.Join(rigged.project, ".hermetic", "hermetic.lock")
	conflicted := "<<<<<<< ours\n" + rigged.read(path)

	if err := os.WriteFile(path, []byte(conflicted), 0o644); err != nil {
		t.Fatal(err)
	}

	rigged.publisher.Set(rigged.asset, tooltest.Program(t, "#!/bin/sh\necho replaced\n"))

	for _, command := range [][]string{{"lock"}, {"update", "greet@v1.0.0"}, {"remove", "greet"}} {
		refused := rigged.hermetic(rigged.environ(), command...)
		if refused.status != cli.ExitFailure || !strings.Contains(refused.stderr, "hermetic.lock") ||
			!strings.Contains(refused.stderr, "remove it") {
			t.Errorf("%v with a lock that cannot be read: %+v; want exit %d, naming the lock and what to do",
				command, refused, cli.ExitFailure)
		}

		if left := rigged.read(path); left != conflicted {
			t.Errorf("%v wrote a lock over the one it could not read:\n%s", command, left)
		}
	}

	// With the lock removed, as the refusal says, locking starts from nothing.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	rigged.must("lock")
}

// A file its publisher replaced for the version locked is refused when the
// package is resolved again, and taken by the decision that names it.
func TestUpdateTakesAReplacedFileByName(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	before := rigged.must("show", "greet")

	rigged.publisher.Set(rigged.asset, tooltest.Program(t, "#!/bin/sh\necho replaced\n"))
	rigged.manifest(`version = "v1.0.0"` + "\n" + `outside-links = ["dev/fd"]`)

	refused := rigged.hermetic(rigged.environ(), "lock")
	if refused.status != cli.ExitUnverified ||
		!strings.Contains(refused.stderr, "hermetic update --allow-replaced greet@v1.0.0") {
		t.Fatalf("lock of a replaced file: %+v; want exit %d, naming the command", refused, cli.ExitUnverified)
	}

	if unnamed := rigged.hermetic(rigged.environ(), "update", "--allow-replaced"); unnamed.status != cli.ExitUsage {
		t.Errorf("update --allow-replaced with no tool: %+v", unnamed)
	}

	rigged.must("update", "--allow-replaced", "greet@v1.0.0")

	if after := rigged.must("show", "greet"); after == before {
		t.Error("the lock holds the file it held")
	}

	rigged.must("verify")
}

// A version that its tag also writes beside it (3, tagged v3.3) is taken: the
// release its file is in is the one the tag names.
func TestUpdateTakesAVersionItsTagWritesTwice(t *testing.T) {
	t.Parallel()

	const repository = "acme/twice"

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	rigged := releasedRig(t)
	rigged.publisher.Publish(t, repository,
		releasetest.Release{Tag: "v3.3", Published: march(10)},
		releasetest.Release{Tag: "v3.2", Published: march(1)},
	)

	for _, version := range []string{"2", "3"} {
		rigged.publisher.Set(
			"/"+repository+"/releases/download/v3."+version+"/greet-"+host.OS()+"-"+host.Arch()+tooltest.Exe(),
			tooltest.Program(t, "#!/bin/sh\necho greet "+version+"\n"),
		)
	}

	rigged.write(`schema = 1
platforms = ["` + host.String() + `"]

[tools.greet]
source = "` + rigged.publisher.URL + `/` + repository + `/releases/download/{tag}/greet-{os}-{arch}{exe}"
version = "2"
tag = "v3.{version}"
unpack = "none"
provides = { greet = "greet-{os}-{arch}{exe}" }
opt-out.authenticity = "a test's tool, signed by nobody"
`)
	rigged.must("lock")

	ran := rigged.hermetic(rigged.environ(), "update")
	if ran.status != 0 || ran.stdout != "greet 2 → 3\n" {
		t.Fatalf("update: status %d, stdout %q, stderr %q", ran.status, ran.stdout, ran.stderr)
	}

	if got := rigged.locked(); got != "3" {
		t.Errorf("the lock has greet at %q", got)
	}
}

func TestUpdateAcceptsASignerForTheToolsNamedAndGivesUpNothingElse(t *testing.T) {
	t.Parallel()

	// With no tool named it would be every tool's signer that is accepted.
	rigged := releasedRig(t)

	unnamed := rigged.hermetic(rigged.environ(), "update", "--accept-signer")
	if unnamed.status != cli.ExitUsage ||
		!strings.Contains(unnamed.stderr, "--accept-signer takes the tools it is for") {
		t.Errorf("update --accept-signer, no tool named: %+v; want exit %d", unnamed, cli.ExitUsage)
	}

	if got := rigged.locked(); got != "1.0.0" {
		t.Errorf("an update that was not understood locked %s", got)
	}

	// A version a bot wrote in the manifest, inside the cooldown.
	bumped := func(t *testing.T) rig {
		t.Helper()

		fresh := releasedRig(t)
		fresh.write(strings.Replace(fresh.read(fresh.manifestPath()), `version = "1.0.0"`, `version = "1.2.0"`, 1))

		return fresh
	}

	// Nobody named that version to update, and accepting a signer is not
	// giving the cooldown up.
	rigged = bumped(t)

	young := rigged.hermetic(rigged.environ(), "update", "--accept-signer", "greet")
	if young.status != cli.ExitFailure || !strings.Contains(young.stderr, "inside the cooldown of 3 days") ||
		strings.Contains(young.stderr, "taken\n") {
		t.Errorf("update --accept-signer, of a version inside the cooldown: %+v; want exit %d", young, cli.ExitFailure)
	}

	if got := rigged.locked(); got != "1.0.0" {
		t.Errorf("an update that failed locked %s", got)
	}

	// Each way out of the cooldown is still one.
	for _, arguments := range [][]string{
		{"update", "--accept-signer", "--no-cooldown", "greet"},
		{"update", "--accept-signer", "greet@1.2.0"},
	} {
		rigged = bumped(t)

		if taken := rigged.hermetic(rigged.environ(), arguments...); taken.status != 0 {
			t.Errorf("%v: %+v", arguments, taken)
		}

		if got := rigged.locked(); got != "1.2.0" {
			t.Errorf("%v: locked %s", arguments, got)
		}
	}
}
