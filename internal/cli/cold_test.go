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
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/releasetest"
	"github.com/forkcloser/hermetic/internal/root"
	"github.com/forkcloser/hermetic/internal/store/storetest"
	"github.com/forkcloser/hermetic/internal/tooltest"
)

// cold is a project of three tools, greet, hello and unused, locked, and
// another root, whose store holds nothing.
type cold struct {
	rig

	// elsewhere is the environment that names the empty root.
	elsewhere []string
	// file is where the publisher has a tool.
	file func(name string) string
}

// requests is how many times a tool was fetched: once for the lock, and once
// more when the empty root fetched it.
func (c cold) requests(name string) int {
	return c.publisher.Requests(c.file(name))
}

// fetched is the tools the empty root fetched.
func (c cold) fetched() string {
	counted := make([]string, 0, 3)

	for _, name := range []string{"greet", "hello", "unused"} {
		if c.requests(name) > 1 {
			counted = append(counted, name)
		}
	}

	return strings.Join(counted, " ")
}

func emptied(t *testing.T) cold {
	t.Helper()

	rigged := newRig(t)

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	file := func(name string) string {
		return "/" + name + "/v1.0.0/" + name + "-" + host.OS() + "-" + host.Arch() + tooltest.Exe()
	}

	for _, name := range []string{"hello", "unused"} {
		rigged.publisher.Set(file(name), tooltest.Program(t, "#!/bin/sh\necho "+name+"\n"))
	}

	var content strings.Builder

	content.WriteString(`schema = 1
cooldown = { default = "0" }
platforms = ["` + host.String() + `"]
pass-env = ["` + asHermetic + `", "` + trusting + `"]
`)

	for _, name := range []string{"greet", "hello", "unused"} {
		content.WriteString(`
[tools.` + name + `]
source = "` + rigged.publisher.URL + `/` + name + `/{version}/` + name + `-{os}-{arch}{exe}"
version = "v1.0.0"
unpack = "none"
provides = { ` + name + ` = "` + name + `-{os}-{arch}{exe}" }
opt-out.authenticity = "a test's tool, signed by nobody"
`)
	}

	content.WriteString(hostShell())

	if err := os.WriteFile(
		filepath.Join(rigged.project, manifest.Directory, manifest.File),
		[]byte(content.String()),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	rigged.must("lock")

	// Another root, whose store holds nothing: the lock is all it is given.
	empty := t.TempDir()
	storetest.Writable(t, empty)

	trusted := filepath.Join(t.TempDir(), "publisher.pem")
	if err := os.WriteFile(trusted, rigged.publisher.Certificate, 0o600); err != nil {
		t.Fatal(err)
	}

	return cold{
		rig:       rigged,
		elsewhere: []string{root.HomeVariable + "=" + empty, "HOME=" + empty, trusting + "=" + trusted},
		file:      file,
	}
}

// A command fetches the tools it calls, and no other: in a root whose store is
// empty, a name is fetched when it is first called, whoever calls it.
func TestACommandFetchesTheToolsItCallsAndNoOther(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("on Windows a command holds every tool before it runs")
	}

	rigged := emptied(t)
	environ, fetched, requests := rigged.elsewhere, rigged.fetched, rigged.requests

	// The command itself is a name of the project.
	first := rigged.child(environ, "exec", "--", "hello")
	if first.status != 0 || first.stdout != "hello\n" || !strings.Contains(first.stderr, "fetching hello") {
		t.Errorf("exec hello, with an empty store: %+v", first)
	}

	if got := fetched(); got != "hello" {
		t.Errorf("after hello ran, the root fetched %q; want hello alone", got)
	}

	// A name the command calls is found on its PATH, by whatever looks there.
	called := rigged.child(environ, append([]string{"exec", "--"}, inShell("greet", "greet")...)...)
	if called.status != 0 || !strings.HasPrefix(called.stdout, "MODE=") ||
		!strings.Contains(called.stderr, "fetching greet") {
		t.Errorf("exec of a shell that calls greet: %+v", called)
	}

	if got := fetched(); got != "greet hello" {
		t.Errorf("after greet was called, the root fetched %q; want greet and hello", got)
	}

	// What is held is fetched no more, and says nothing.
	again := rigged.child(environ, append([]string{"exec", "--"}, inShell("greet && hello", "greet && hello")...)...)
	if again.status != 0 || !strings.HasSuffix(again.stdout, "hello\n") || again.stderr != "" {
		t.Errorf("the two names, called again: %+v", again)
	}

	for _, name := range []string{"greet", "hello"} {
		if got := requests(name); got != 2 {
			t.Errorf("%s was fetched %d times; want once for the lock and once to run", name, got)
		}
	}

	// Offline, a name not held yet is refused, and not left to the system.
	refused := rigged.child(append(environ, "HERMETIC_OFFLINE=1"), "exec", "--", "unused")
	if refused.status != cli.ExitOffline || refused.stdout != "" {
		t.Errorf("exec unused, offline and not held: %+v", refused)
	}

	// install holds them all.
	if installed := rigged.child(environ, "install"); installed.status != 0 {
		t.Fatalf("install: %+v", installed)
	}

	if got := requests("unused"); got != 2 {
		t.Errorf("after install, unused was fetched %d times; want 2", got)
	}
}

// On Windows a command holds every tool of the project before it runs: a
// program of the MSYS runtime that called a name not held yet would reach the
// launcher, with its arguments rewritten.
func TestOnWindowsACommandHoldsEveryToolBeforeItRuns(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "windows" {
		t.Skip("elsewhere a tool is fetched when its name is first called")
	}

	rigged := emptied(t)
	environ, fetched, requests := rigged.elsewhere, rigged.fetched, rigged.requests

	first := rigged.child(environ, "exec", "--", "hello")
	if first.status != 0 || first.stdout != "hello\n" {
		t.Errorf("exec hello, with an empty store: %+v", first)
	}

	if got := fetched(); got != "greet hello unused" {
		t.Errorf("after hello ran, the root fetched %q; want the three", got)
	}

	// A name the command did not call is there with no network.
	held := rigged.child(append(environ, "HERMETIC_OFFLINE=1"), "exec", "--", "unused")
	if held.status != 0 || held.stdout != "unused\n" {
		t.Errorf("exec unused, offline: %+v", held)
	}

	for _, name := range []string{"greet", "hello", "unused"} {
		if got := requests(name); got != 2 {
			t.Errorf("%s was fetched %d times; want once for the lock and once to run", name, got)
		}
	}
}

// On Windows a name whose tool a prune took is the launcher still, and a
// program that outlived the prune calls it with no command to prepare the
// directory first: the launcher has hermetic fetch the tool, which leaves the
// directory as the store then is.
func TestOnWindowsANameCalledAfterAPruneIsFetchedAgain(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "windows" {
		t.Skip("elsewhere a name held is a link to its tool, which a prune leaves until a command prepares again")
	}

	rigged := emptied(t)
	environ := rigged.elsewhere

	if first := rigged.child(environ, "exec", "--", "hello"); first.status != 0 || first.stdout != "hello\n" {
		t.Fatalf("exec hello, with an empty store: %+v", first)
	}

	// The launcher hello of the tools directory, env/<its record's digest>/bin:
	// the root's own links directory has one of the name too.
	launcher := ""

	if err := filepath.WalkDir(
		strings.TrimPrefix(environ[0], root.HomeVariable+"="),
		func(path string, _ fs.DirEntry, err error) error {
			if err == nil && filepath.Base(path) == "hello.exe" &&
				filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path)))) == "env" {
				launcher = path
			}

			return err
		},
	); err != nil || launcher == "" {
		t.Fatalf("find hello in the tools directory: %q, %v", launcher, err)
	}

	tools := filepath.Dir(launcher)

	for _, name := range []string{"hello", "unused"} {
		if _, err := os.Lstat(filepath.Join(tools, name)); err != nil {
			t.Fatalf("before the prune, the link beside %s: %v", name, err)
		}
	}

	if pruned := rigged.child(environ, "store", "prune", "--unused-for", "0"); pruned.status != 0 {
		t.Fatalf("store prune: %+v", pruned)
	}

	called := run(t, rigged.project, append([]string{asHermetic + "=1"}, environ...), launcher)
	if called.status != 0 || called.stdout != "hello\n" || !strings.Contains(called.stderr, "fetching hello") {
		t.Errorf("hello, called by its launcher after the prune: %+v", called)
	}

	if got := rigged.requests("hello"); got != 3 {
		t.Errorf("hello was fetched %d times; want once for the lock, once to run and once after the prune", got)
	}

	if got := rigged.requests("unused"); got != 2 {
		t.Errorf("unused was fetched %d times; want it left where the prune left it", got)
	}

	// The link of the MSYS runtime follows the tool: back beside hello, and
	// gone from beside unused, where it would lead nowhere.
	if _, err := os.Lstat(filepath.Join(tools, "hello")); err != nil {
		t.Errorf("after the call, the link beside hello: %v", err)
	}

	if _, err := os.Lstat(filepath.Join(tools, "unused")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("after the call, the link beside unused, whose tool is gone: %v; want none", err)
	}
}

// A tool whose archive holds links the entry accepts as they are is fetched at
// its first use as it was when it was locked: with those links accepted.
func TestAToolWithLinksAcceptedIsFetchedAtItsFirstUse(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	rigged.publisher.Set("/linked/v1.0.0/linked.tar.gz", releasetest.TarGz(t,
		releasetest.File{
			Name:       "linked" + tooltest.Exe(),
			Body:       string(tooltest.Program(t, "#!/bin/sh\necho linked\n")),
			Executable: true,
		},
		releasetest.File{Name: "dev/fd", Link: "/proc/self/fd"},
	))

	if err := os.WriteFile(
		filepath.Join(rigged.project, manifest.Directory, manifest.File),
		[]byte(`schema = 1
cooldown = { default = "0" }
platforms = ["`+host.String()+`"]
pass-env = ["`+asHermetic+`", "`+trusting+`"]

[tools.linked]
source = "`+rigged.publisher.URL+`/linked/{version}/linked.tar.gz"
version = "v1.0.0"
unpack = "tar.gz"
provides = { linked = "linked{exe}" }
outside-links = ["dev/fd"]
opt-out.authenticity = "a test's tool, signed by nobody"
`+hostShell()),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	rigged.must("lock")

	// Another root, whose store holds nothing: the lock is all it is given.
	empty := t.TempDir()
	storetest.Writable(t, empty)

	trusted := filepath.Join(t.TempDir(), "publisher.pem")
	if err := os.WriteFile(trusted, rigged.publisher.Certificate, 0o600); err != nil {
		t.Fatal(err)
	}

	environ := []string{root.HomeVariable + "=" + empty, "HOME=" + empty, trusting + "=" + trusted}

	// Called by a shell, the name is fetched by what its link runs, from what
	// the tools directory records of it.
	called := rigged.child(environ, append([]string{"exec", "--"}, inShell("linked", "linked")...)...)
	if called.status != 0 || called.stdout != "linked\n" || !strings.Contains(called.stderr, "fetching linked") {
		t.Errorf("exec of a shell that calls linked, with an empty store: %+v", called)
	}
}
