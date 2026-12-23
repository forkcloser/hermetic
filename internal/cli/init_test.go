package cli_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/root"
	"github.com/forkcloser/hermetic/internal/store/storetest"
)

// fresh is a directory that is no project, and a root for the command line run
// in it.
type fresh struct {
	t         *testing.T
	dir, home string
}

func newFresh(t *testing.T) fresh {
	t.Helper()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	home := t.TempDir()
	storetest.Writable(t, home)

	return fresh{t: t, dir: dir, home: home}
}

// run runs the command line in a directory, with more environment.
func (f fresh) run(dir string, extra []string, args ...string) outcome {
	f.t.Helper()

	var stdout, stderr bytes.Buffer

	status := cli.App{
		Args: args, Environ: append([]string{root.HomeVariable + "=" + f.home, "HOME=" + f.home}, extra...),
		Dir: dir, Stdout: &stdout, Stderr: &stderr,
	}.Run(f.t.Context())

	return outcome{status, stdout.String(), stderr.String()}
}

func manifestOf(dir string) string {
	return filepath.Join(dir, manifest.Directory, manifest.File)
}

func TestInitMakesADirectoryAProject(t *testing.T) {
	t.Parallel()

	made := newFresh(t)

	// Before it, every command that works on a project refuses, and says how
	// one is made.
	for _, command := range [][]string{
		{"add", "acme/greet"},
		{"remove", "greet"},
		{"lock"},
		{"update"},
		{"outdated"},
		{"verify"},
		{"install"},
		{"exec", "--", "greet"},
		{"allow"},
		{"list"},
		{"show", "greet"},
		{"which", "greet"},
		{"path", "greet"},
	} {
		ran := made.run(made.dir, nil, command...)
		if ran.status != cli.ExitUnknown || !strings.Contains(ran.stderr, "no project here") ||
			!strings.Contains(ran.stderr, "hermetic init --platforms") || ran.stdout != "" {
			t.Errorf("%v with no project: %+v", command, ran)
		}
	}

	if _, err := os.Lstat(filepath.Join(made.dir, manifest.Directory)); err == nil {
		t.Error("a command that refused left a directory behind")
	}

	written := manifestOf(made.dir)

	if ran := made.run(made.dir, nil, "init", "--platforms", "linux/amd64, darwin/arm64"); ran !=
		(outcome{0, written + "\n", ""}) {
		t.Fatalf("init: %+v", ran)
	}

	content, err := os.ReadFile(written)
	if err != nil {
		t.Fatal(err)
	}

	// The platforms as listed, GitHub's hosts with no hybrid key exchange, each
	// held to the most it has, then a shell, the text tools, git and what signs
	// on macOS, for each operating system that has them.
	want := `schema = 1
platforms = ["linux/amd64", "darwin/arm64"]

[opt-out.tls-classical]
"tmaproduction.blob.core.windows.net" = "it has no hybrid key exchange"

[opt-out.tls-legacy]
"api.github.com" = "it has neither a hybrid key exchange nor a long curve"
"github.com" = "it has neither a hybrid key exchange nor a long curve"

[system.darwin]
awk = "/usr/bin/awk"
bash = "/bin/bash"
cmp = "/usr/bin/cmp"
codesign = "/usr/bin/codesign"
diff = "/usr/bin/diff"
ditto = "/usr/bin/ditto"
git = "/usr/bin/git"
grep = "/usr/bin/grep"
security = "/usr/bin/security"
sed = "/usr/bin/sed"
sh = "/bin/sh"
xcode-select = "/usr/bin/xcode-select"
xcrun = "/usr/bin/xcrun"

[system.linux]
awk = "/usr/bin/awk"
bash = "/bin/bash"
cmp = "/usr/bin/cmp"
diff = "/usr/bin/diff"
git = "/usr/bin/git"
grep = "/usr/bin/grep"
sed = "/usr/bin/sed"
sh = "/bin/sh"
`
	if string(content) != want {
		t.Errorf("the manifest is %q, want %q", content, want)
	}

	// The project is one now, with no tool, and what it names of this host.
	listed := ""
	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		listed = "git\t/usr/bin/git\tthe host's\tvouched for by nothing\n"
	}

	hosts := "api.github.com\ta host\tgives up tls-legacy\ngithub.com\ta host\tgives up tls-legacy\n" +
		"tmaproduction.blob.core.windows.net\ta host\tgives up tls-classical\n"

	if ran := made.run(made.dir, nil, "list"); ran.status != 0 || ran.stderr != "" ||
		!strings.Contains(ran.stdout, listed) || !strings.HasSuffix(ran.stdout, hosts) ||
		(listed == "") != (ran.stdout == hosts) {
		t.Errorf("list in the new project: %+v", ran)
	}
}

// githubHosts is the table init writes for GitHub's hosts.
const githubHosts = `
[opt-out.tls-classical]
"tmaproduction.blob.core.windows.net" = "it has no hybrid key exchange"

[opt-out.tls-legacy]
"api.github.com" = "it has neither a hybrid key exchange nor a long curve"
"github.com" = "it has neither a hybrid key exchange nor a long curve"
`

// Told none, init names no program of the host and settles for less with no
// host.
func TestInitNamesNoProgramOfTheHostWhenToldNone(t *testing.T) {
	t.Parallel()

	for title, test := range map[string]struct {
		args []string
		want string
	}{
		"none": {
			[]string{"init", "--platforms", "linux/amd64,darwin/arm64", "--system", "none"},
			"schema = 1\nplatforms = [\"linux/amd64\", \"darwin/arm64\"]\n",
		},
		// Windows has no program a project takes from it by default.
		"Windows alone": {
			[]string{"init", "--platforms", "windows/amd64,windows/arm64"},
			"schema = 1\nplatforms = [\"windows/amd64\", \"windows/arm64\"]\n" + githubHosts,
		},
	} {
		made := newFresh(t)

		if ran := made.run(made.dir, nil, test.args...); ran.status != 0 {
			t.Fatalf("%s: init: %+v", title, ran)
		}

		content, err := os.ReadFile(manifestOf(made.dir))
		if err != nil {
			t.Fatal(err)
		}

		if string(content) != test.want {
			t.Errorf("%s: the manifest is %q, want %q", title, content, test.want)
		}
	}
}

func TestWhatInitNamesOfTheHostIsThere(t *testing.T) {
	t.Parallel()

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	if host.OS() == "windows" {
		t.Skip("init names no program of a Windows host")
	}

	made := newFresh(t)

	for _, command := range [][]string{{"init", "--platforms", host.String()}, {"lock"}} {
		if ran := made.run(made.dir, nil, command...); ran.status != 0 {
			t.Fatalf("%v: %+v", command, ran)
		}
	}

	// Every program init names is checked before a command runs: one this host
	// lacked would refuse this.
	var stdout, stderr bytes.Buffer

	command := exec.CommandContext(
		t.Context(),
		os.Args[0],
		"exec",
		"--",
		"sh",
		"-c",
		"echo sealed | sed s/sealed/named/",
	)
	command.Dir = made.dir
	command.Env = []string{root.HomeVariable + "=" + made.home, "HOME=" + made.home, asHermetic + "=1"}
	command.Stdout, command.Stderr = &stdout, &stderr

	if err = command.Run(); err != nil || stdout.String() != "named\n" {
		t.Errorf(
			"a command in a project init made: %v, stdout %q, stderr %q",
			err,
			stdout.String(),
			said(stderr.String()),
		)
	}
}

func TestInitRefusesWhereThereIsAProject(t *testing.T) {
	t.Parallel()

	made := newFresh(t)
	below := filepath.Join(made.dir, "below")

	if err := os.Mkdir(below, 0o755); err != nil {
		t.Fatal(err)
	}

	if ran := made.run(made.dir, nil, "init", "--platforms", "linux/amd64"); ran.status != 0 {
		t.Fatalf("init: %+v", ran)
	}

	before, err := os.ReadFile(manifestOf(made.dir))
	if err != nil {
		t.Fatal(err)
	}

	// In the project's directory and under it, the manifest that makes it one
	// is named, and nothing is written.
	for _, dir := range []string{made.dir, below} {
		ran := made.run(dir, nil, "init", "--platforms", "darwin/arm64")
		if ran.status != cli.ExitFailure || !strings.Contains(ran.stderr, "there is a project here already") ||
			!strings.Contains(ran.stderr, manifestOf(made.dir)) || ran.stdout != "" {
			t.Errorf("init in %s: %+v", dir, ran)
		}
	}

	after, err := os.ReadFile(manifestOf(made.dir))
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(before, after) {
		t.Errorf("a refused init changed the manifest: %q", after)
	}

	if _, err = os.Lstat(filepath.Join(below, manifest.Directory)); err == nil {
		t.Error("a refused init left a directory behind")
	}

	// A directory named outright is a project of its own, whatever is above it,
	// and is refused the same once it is one.
	named := []string{root.ProjectVariable + "=" + below}

	if ran := made.run(made.dir, named, "init", "--platforms", "darwin/arm64"); ran !=
		(outcome{0, manifestOf(below) + "\n", ""}) {
		t.Errorf("init of a directory named: %+v", ran)
	}

	if ran := made.run(made.dir, named, "init", "--platforms", "darwin/arm64"); ran.status != cli.ExitFailure ||
		!strings.Contains(ran.stderr, manifestOf(below)) {
		t.Errorf("init of a directory named, again: %+v", ran)
	}
}

func TestInitRefusesPlatformsItCannotWrite(t *testing.T) {
	t.Parallel()

	made := newFresh(t)

	for title, test := range map[string]struct {
		args []string
		says string
	}{
		"none":            {[]string{"init"}, "init takes --platforms"},
		"an unknown one":  {[]string{"init", "--platforms", "plan9/amd64"}, "plan9/amd64"},
		"one twice":       {[]string{"init", "--platforms", "linux/amd64,linux/amd64"}, "twice"},
		"an empty one":    {[]string{"init", "--platforms", "linux/amd64,"}, "known:"},
		"an argument":     {[]string{"init", "--platforms", "linux/amd64", "here"}, "usage:"},
		"an unknown flag": {[]string{"init", "--force"}, "usage:"},
		"an unknown set":  {[]string{"init", "--platforms", "linux/amd64", "--system", "all"}, "default or none"},
	} {
		ran := made.run(made.dir, nil, test.args...)
		if ran.status != cli.ExitUsage || !strings.Contains(ran.stderr, test.says) || ran.stdout != "" {
			t.Errorf("%s: %+v, want a usage error naming %q", title, ran, test.says)
		}
	}

	if _, err := os.Lstat(filepath.Join(made.dir, manifest.Directory)); err == nil {
		t.Error("a refused init left a directory behind")
	}
}
