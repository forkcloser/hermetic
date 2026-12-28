package cli_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/root"
	"github.com/forkcloser/hermetic/internal/store/storetest"
	"github.com/forkcloser/hermetic/internal/tooltest"
)

// globalFiles is where the global manifest of a rig's root and its lock are:
// the root is one directory, which holds them itself.
func globalFiles(rigged rig) (written, lock string) {
	return filepath.Join(rigged.home, manifest.File), filepath.Join(rigged.home, lockfile.File)
}

// noProject is a rig run from a directory that is in no project.
func noProject(t *testing.T, rigged rig) rig {
	t.Helper()

	rigged.project = outside(t)

	return rigged
}

// saluting makes the global manifest of a rig's root, with the rig's tool
// under a name of its own, salute, a variable it sets and the host's shell,
// and returns the manifest's text.
func saluting(t *testing.T, rigged rig) string {
	t.Helper()

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	written, _ := globalFiles(rigged)

	if said := rigged.must("init", "--global", "--platforms", host.String(), "--system", "none"); strings.TrimSpace(
		said,
	) != written {
		t.Fatalf("init --global said %q; want the manifest it wrote, %s", said, written)
	}

	started, err := os.ReadFile(written)
	if err != nil {
		t.Fatal(err)
	}

	content := string(started) + `cooldown = { default = "0" }
env = { MODE = "global" }

[tools.salute]
source = "` + rigged.publisher.URL + `/greet/{version}/greet-{os}-{arch}{exe}"
version = "v1.0.0"
unpack = "none"
provides = { salute = "greet-{os}-{arch}{exe}" }
opt-out.authenticity = "a test's tool, signed by nobody"
` + hostShell()

	if err = os.WriteFile(written, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	return content
}

// The global manifest is the root's own, in the root's own directory, and a
// command works on it when told to, whatever project it is run in: the
// project's files are not touched.
func TestACommandWorksOnTheGlobalManifestWhenTold(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	project := rigged.manifestText()
	written, lock := globalFiles(rigged)

	// Before there is one, a command says so, and how one is made.
	for _, command := range [][]string{{"lock", "--global"}, {"list", "--global"}, {"which", "--global", "salute"}} {
		none := rigged.hermetic(rigged.environ(), command...)
		if none.status != cli.ExitUnknown || !strings.Contains(none.stderr, "no global manifest") ||
			!strings.Contains(none.stderr, "hermetic init --global") {
			t.Errorf("%v with no global manifest: %+v", command, none)
		}
	}

	content := saluting(t, rigged)

	again := rigged.hermetic(rigged.environ(), "init", "--global", "--platforms", "linux/amd64")
	if again.status != cli.ExitFailure || !strings.Contains(again.stderr, written) {
		t.Errorf("init --global where there is a global manifest: %+v", again)
	}

	if now := rigged.read(written); now != content {
		t.Errorf("a refused init --global changed the manifest:\n%s", now)
	}

	rigged.must("lock", "--global")

	if _, err := os.Lstat(lock); err != nil {
		t.Errorf("lock --global wrote no lock in the root: %v", err)
	}

	if _, err := os.Lstat(
		filepath.Join(rigged.project, manifest.Directory, lockfile.File),
	); !errors.Is(
		err,
		fs.ErrNotExist,
	) {
		t.Errorf("lock --global wrote the lock of the project it was run in: %v", err)
	}

	if now := rigged.manifestText(); now != project {
		t.Errorf("commands on the global manifest changed the project's:\n%s", now)
	}

	if listed := rigged.must("list", "--global"); !strings.Contains(listed, "salute\t") ||
		strings.Contains(listed, "greet\t") {
		t.Errorf("list --global = %q; want salute, and not the project's greet", listed)
	}

	rigged.must("install", "--global")
	rigged.must("verify", "--global")

	// A command that works on no manifest takes no such word.
	for _, command := range [][]string{{"exec", "--global", "--", "salute"}, {"allow", "--global"}} {
		if refused := rigged.hermetic(rigged.environ(), command...); refused.status != cli.ExitUsage {
			t.Errorf("%v: %+v; want a usage error", command, refused)
		}
	}

	rigged.must("remove", "--global", "salute")

	if now := rigged.read(written); strings.Contains(now, "salute") {
		t.Errorf("remove --global left the tool in the manifest:\n%s", now)
	}
}

// A name is looked for as a typed name's is: among the project's, and where
// there is no project, among the global manifest's. Nothing of the global
// manifest is in a project's environment.
func TestWhichAnswersFromTheGlobalManifestOutsideAnyProject(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	outside := noProject(t, rigged)

	// With neither a project nor a global manifest, there is no project here.
	if none := outside.hermetic(outside.environ(), "which", "salute"); none.status != cli.ExitUnknown ||
		!strings.Contains(none.stderr, "no project here") {
		t.Errorf("which, with no project and no global manifest: %+v", none)
	}

	saluting(t, rigged)
	rigged.must("lock", "--global")
	rigged.must("lock")

	told := strings.TrimSpace(rigged.must("which", "--global", "salute"))
	if info, err := os.Stat(told); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("which --global salute = %q, which is no file: %v", told, err)
	}

	if found := strings.TrimSpace(outside.must("which", "salute")); found != told {
		t.Errorf("which salute, outside any project = %q; want the global manifest's, %q", found, told)
	}

	if unknown := outside.hermetic(outside.environ(), "which", "greet"); unknown.status != cli.ExitUnknown {
		t.Errorf("which greet, outside any project, a name of a project's alone: %+v", unknown)
	}

	// A process that names its project is answered by that project alone, as
	// the name it types is: a directory that is no project is none.
	naming := outside.environ("HERMETIC_PROJECT=" + filepath.Join(outside.project, "gone"))
	if named := outside.hermetic(naming, "which", "salute"); named.status != cli.ExitUnknown ||
		!strings.Contains(named.stderr, "no project here") {
		t.Errorf("which salute, by a process that names a project that is not there: %+v", named)
	}

	if told := outside.hermetic(naming, "which", "--global", "salute"); told.status != 0 {
		t.Errorf("which --global salute, by the same process: %+v", told)
	}

	// In a project, a name is the project's or nobody's.
	if theirs := rigged.hermetic(rigged.environ(), "which", "salute"); theirs.status != cli.ExitUnknown {
		t.Errorf("which salute, in a project that does not provide it: %+v", theirs)
	}

	if mine := rigged.hermetic(rigged.environ(), "which", "--global", "greet"); mine.status != cli.ExitUnknown {
		t.Errorf("which --global greet, a name of the project's alone: %+v", mine)
	}

	if ran := rigged.child(rigged.environ(), "exec", "--", "salute"); ran.status != cli.ExitNotFound {
		t.Errorf("exec of a name of the global manifest's, in a project: %+v; want it not found", ran)
	}
}

// add --global describes a tool into the global manifest and locks it there.
func TestAddWritesTheGlobalManifestWhenTold(t *testing.T) {
	t.Parallel()

	rigged, project := unaddedRig(t)
	written, lock := globalFiles(rigged)

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	early := rigged.hermetic(
		rigged.environ(),
		"add",
		"--global",
		"--opt-out",
		"authenticity=a test's tool",
		greetRepository,
	)
	if early.status != cli.ExitUnknown || !strings.Contains(early.stderr, "hermetic init --global") {
		t.Errorf("add --global with no global manifest: %+v", early)
	}

	rigged.must("init", "--global", "--platforms", host.String(), "--system", "none")
	rigged.must("add", "--global", "--opt-out", "authenticity=a test's tool", greetRepository)

	if now := rigged.read(written); !strings.Contains(now, "[tools.greet]") {
		t.Errorf("add --global did not write the tool in the global manifest:\n%s", now)
	}

	if _, err = os.Lstat(lock); err != nil {
		t.Errorf("add --global wrote no lock in the root: %v", err)
	}

	if now := rigged.manifestText(); now != project {
		t.Errorf("add --global changed the manifest of the project it was run in:\n%s", now)
	}

	if ran := strings.TrimSpace(rigged.must("which", "--global", "greet")); !strings.HasPrefix(ran, rigged.home) {
		t.Errorf("which --global greet = %q; want a file of the root's store", ran)
	}
}

// The global manifest is held to the rule of any manifest's names: two of its
// packages that provide one name, but for its case, are refused before a lock
// is written for it.
func TestTheGlobalManifestIsRefusedWhenItsNamesClash(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	written, lock := globalFiles(rigged)

	clashing := saluting(t, rigged) + `
[tools.hail]
source = "` + rigged.publisher.URL + `/greet/{version}/greet-{os}-{arch}{exe}"
version = "v1.0.0"
unpack = "none"
provides = { Salute = "greet-{os}-{arch}{exe}" }
opt-out.authenticity = "a test's tool, signed by nobody"
`

	if err := os.WriteFile(written, []byte(clashing), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, command := range [][]string{{"lock", "--global"}, {"list", "--global"}, {"which", "--global", "salute"}} {
		refused := rigged.hermetic(rigged.environ(), command...)
		if refused.status == 0 || !strings.Contains(refused.stderr, "differ by case alone") {
			t.Errorf("%v: %+v; want the clash named", command, refused)
		}
	}

	if _, err := os.Lstat(lock); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused lock left a lock: %v", err)
	}
}

// A name of the global manifest's tools is run where no project runs it:
// outside any project, and in a project that does not provide it. It runs
// sealed as the global manifest says, and nobody allows it. A program of the
// host the manifest names is not typed, and a process that names its project
// sees nothing of the global manifest.
func TestANameOfTheGlobalManifestIsRunWhereNoProjectRunsIt(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	outside := noProject(t, rigged)

	links := filepath.Join(rigged.home, "bin")
	salute := filepath.Join(links, "salute"+tooltest.Exe())
	greet := filepath.Join(links, "greet"+tooltest.Exe())

	// What the names mean when hermetic stands aside.
	elsewhere := t.TempDir()
	for _, name := range []string{"salute", "greet"} {
		tooltest.Write(
			t,
			filepath.Join(elsewhere, name+tooltest.Exe()),
			tooltest.Program(t, "#!/bin/sh\necho elsewhere\n"),
		)
	}

	path := "PATH=" + links + string(os.PathListSeparator) + elsewhere + basePath()
	caller := rigged.environ("TOKEN=secret", "GOFLAGS=-mod=mod", path)
	asked := append([]string{asHermetic + "=1"}, caller...)
	stood := outcome{0, "elsewhere\n", ""}

	// On another system the tool has the name the host's shell has on this one.
	other, shell := "windows/amd64", "sh"
	if runtime.GOOS == "windows" {
		other, shell = "linux/amd64", "cmd"
	}

	written, _ := globalFiles(rigged)
	content := saluting(t, rigged) + "\n[tools.salute.platform.\"" + other + "\"]\nprovides = { salute = " +
		"\"greet-{os}-{arch}{exe}\", " + shell + " = \"greet-{os}-{arch}{exe}\" }\n"

	if err := os.WriteFile(written, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	rigged.must("lock", "--global")

	if _, err := os.Lstat(salute); err != nil {
		t.Fatalf("lock --global did not link the name of its tool: %v", err)
	}

	for _, host := range []string{"sh", "cmd" + tooltest.Exe()} {
		if _, err := os.Lstat(filepath.Join(links, host)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("lock --global linked %s, a program of the host: %v", host, err)
		}
	}

	// The project's names are linked too: greet, which the global manifest
	// does not provide.
	rigged.must("lock")

	sealed := outcome{0, "MODE=global WHERE= GOFLAGS=unset TOKEN=unset SECRET=unset\n", ""}

	// The first call has nothing to replay, and asks hermetic.
	if first := run(t, outside.project, asked, salute); first != sealed {
		t.Errorf("the name, typed outside any project: %+v; want %+v", first, sealed)
	}

	// The next has: with nothing to make this binary be hermetic, a call that
	// reached it would run the tests instead.
	if next := run(t, outside.project, caller, salute); next != sealed {
		t.Errorf("the name, typed again: %+v; want %+v", next, sealed)
	}

	// In a project that does not provide it, allowed or not.
	if first := run(t, rigged.project, asked, salute); first != sealed {
		t.Errorf("the name, typed in a project that does not provide it: %+v; want %+v", first, sealed)
	}

	if next := run(t, rigged.project, caller, salute); next != sealed {
		t.Errorf("the name, typed there again: %+v; want %+v", next, sealed)
	}

	// A name of a project's alone is nobody's outside it.
	if first := run(t, outside.project, asked, greet); first != stood {
		t.Errorf("a name of a project's alone, typed outside it: %+v; want %+v", first, stood)
	}

	if next := run(t, outside.project, caller, greet); next != stood {
		t.Errorf("a name of a project's alone, typed outside it again: %+v; want %+v", next, stood)
	}

	// A process that names its project resolves by that project alone.
	naming := append([]string{"HERMETIC_PROJECT=" + rigged.project}, asked...)
	if named := run(t, outside.project, naming, salute); named != stood {
		t.Errorf("the name, typed by a process that names a project: %+v; want %+v", named, stood)
	}

	// Once the global manifest provides it no more, the name stands aside.
	rigged.must("remove", "--global", "salute")

	if gone := run(t, outside.project, asked, salute); gone != stood {
		t.Errorf("the name, once removed from the global manifest: %+v; want %+v", gone, stood)
	}
}

// A tool of the global manifest that leaves this host out may give a name the
// host's program has here. It is the host's program on this host, and not a
// typed name: typed outside a project it would run that program sealed as the
// global manifest says, where it is the caller's own.
func TestAHostProgramsNameIsNotTypedThoughAToolThatLeavesTheHostOutHasIt(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	other, file, shell := "windows/amd64", "greet-windows-amd64.exe", "sh"
	if runtime.GOOS == "windows" {
		other, file, shell = "linux/amd64", "greet-linux-amd64", "cmd"
	}

	rigged.publisher.Set("/greet/v1.0.0/"+file, []byte("the tool, for another system"))

	written, _ := globalFiles(rigged)
	content := strings.Replace(saluting(t, rigged), `"`+host.String()+`"]`, `"`+host.String()+`", "`+other+`"]`, 1)

	if !strings.Contains(content, other) {
		t.Fatalf("the global manifest lists no second platform:\n%s", content)
	}

	content += `
[tools.shell]
source = "` + rigged.publisher.URL + `/greet/{version}/greet-{os}-{arch}{exe}"
version = "v1.0.0"
unpack = "none"
provides = { ` + shell + ` = "greet-{os}-{arch}{exe}" }
exclude = { "` + host.String() + `" = "the host has its own" }
opt-out.authenticity = "a test's tool, signed by nobody"
`

	if err = os.WriteFile(written, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	rigged.must("lock", "--global")

	links := filepath.Join(rigged.home, "bin")

	if _, err = os.Lstat(filepath.Join(links, "salute"+tooltest.Exe())); err != nil {
		t.Fatalf("lock --global did not link the name of its tool: %v", err)
	}

	if _, err = os.Lstat(filepath.Join(links, shell+tooltest.Exe())); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("lock --global linked %s, a program of the host: %v", shell, err)
	}
}

// A name typed through the links of one root by a caller that names another
// root is answered by that other root, and where it runs nothing of that name,
// by the next command after the link that was typed: not by that link again,
// which the other root's own links directory, absent from PATH, does not lead
// past.
func TestANameTypedThroughAnotherRootsLinkStandsAside(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	outside := noProject(t, rigged)

	links := filepath.Join(rigged.home, "bin")
	salute := filepath.Join(links, "salute"+tooltest.Exe())

	elsewhere := t.TempDir()
	tooltest.Write(
		t,
		filepath.Join(elsewhere, "salute"+tooltest.Exe()),
		tooltest.Program(t, "#!/bin/sh\necho elsewhere\n"),
	)

	saluting(t, rigged)
	rigged.must("lock", "--global")

	// Another root, which runs nothing.
	other := t.TempDir()
	storetest.Writable(t, other)

	path := "PATH=" + links + string(os.PathListSeparator) + elsewhere + basePath()
	// The links directory is one directory however PATH writes it, and however
	// many times: the next command is past all of it.
	written := map[string][]string{
		"once":                    {links},
		"twice":                   {links, links},
		"twice, in two spellings": {links, filepath.Join(links, ".") + string(filepath.Separator)},
	}

	// Windows makes a symbolic link for who has the privilege to.
	if linked := filepath.Join(t.TempDir(), "links"); os.Symlink(links, linked) == nil {
		written["twice, once through a link to it"] = []string{links, linked}
		written["through a link to it alone"] = []string{linked}
	}

	for how, entries := range written {
		listed := strings.Join(append(entries, elsewhere), string(os.PathListSeparator)) + basePath()
		naming := []string{asHermetic + "=1", root.HomeVariable + "=" + other, "HOME=" + other, "PATH=" + listed}

		if stood := run(t, outside.project, naming, salute); stood != (outcome{0, "elsewhere\n", ""}) {
			t.Errorf("the name, typed through the link of a root the caller does not name, its directory on PATH %s: "+
				"%+v; want the next command", how, stood)
		}
	}

	// Its own root still runs it.
	owning := append([]string{asHermetic + "=1"}, rigged.environ(path)...)
	if ran := run(
		t,
		outside.project,
		owning,
		salute,
	); ran.status != 0 ||
		!strings.HasPrefix(ran.stdout, "MODE=global") {
		t.Errorf("the name, typed by a caller that names the link's root: %+v", ran)
	}
}
