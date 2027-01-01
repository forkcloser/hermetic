package cli_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/releasetest"
	"github.com/forkcloser/hermetic/internal/root"
	"github.com/forkcloser/hermetic/internal/store/storetest"
	"github.com/forkcloser/hermetic/internal/tooltest"
	"github.com/forkcloser/hermetic/internal/verify/verifytest"
)

// asHermetic, set in a child's environment, makes the test binary be hermetic.
const asHermetic = "TEST_AS_HERMETIC"

// trusting, set in such a child's environment, names a file of certificates it
// trusts as authorities: a child that fetches from a test's publisher has no
// other way to know it.
const trusting = "TEST_TRUSTING"

func TestMain(m *testing.M) {
	if os.Getenv(asHermetic) == "1" {
		os.Exit(asChild())
	}

	// The launcher ships beside hermetic, and hermetic here is this binary.
	launcher := filepath.Join(filepath.Dir(os.Args[0]), "hermetic-launch"+tooltest.Exe())

	build := exec.CommandContext(
		context.Background(),
		"go",
		"build",
		"-o",
		launcher,
		"github.com/forkcloser/hermetic/cmd/hermetic-launch",
	)
	if output, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build the launcher: %v\n%s", err, output)
		os.Exit(1)
	}

	m.Run()
}

// asChild is the command line of this process, as hermetic's own main runs it,
// trusting what the test that started it says to.
func asChild() int {
	named := os.Getenv(trusting)
	if named == "" {
		return cli.Main()
	}

	dir, err := os.Getwd()
	if err != nil {
		return cli.ExitFailure
	}

	self, err := os.Executable()
	if err != nil {
		return cli.ExitFailure
	}

	certificates, err := os.ReadFile(named)
	if err != nil {
		return cli.ExitFailure
	}

	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(certificates)

	return cli.App{
		Args: os.Args[1:], Environ: os.Environ(), Platform: root.Platform, Dir: dir, Executable: self,
		Stdout: os.Stdout, Stderr: os.Stderr, Roots: roots,
	}.Run(context.Background())
}

// greet prints what it sees of the environment, and exits as STATUS says.
const greet = `#!/bin/sh
echo "MODE=$MODE WHERE=$WHERE GOFLAGS=${GOFLAGS:-unset} TOKEN=${TOKEN:-unset} SECRET=${SECRET:-unset}"
exit "${STATUS:-0}"
`

// greeting is the file of the tool the rig publishes: greet, as this system
// runs it.
func greeting(t *testing.T) []byte {
	t.Helper()

	return tooltest.Program(t, greet)
}

// inShell is the command line of the system's shell running one line: sh's on
// Unix, cmd's on Windows.
func inShell(unix, windows string) []string {
	if runtime.GOOS == "windows" {
		return []string{"cmd", "/c", windows}
	}

	return []string{"sh", "-c", unix}
}

// said is what a child wrote to its standard error, less what Go's coverage
// says when a binary built for it exits: where a process cannot be replaced,
// the hermetic of these tests, which is the test binary, exits after its tool.
func said(stderr string) string {
	return strings.ReplaceAll(stderr, "warning: GOCOVERDIR not set, no coverage data emitted\n", "")
}

// rig is a project, a publisher of its one tool for this host, and a root.
type rig struct {
	t         *testing.T
	publisher *releasetest.Server
	project   string
	home      string
	asset     string
	// now is the time the command line counts a release's age to; the clock's
	// when nil.
	now func() time.Time
}

func newRig(t *testing.T) rig {
	t.Helper()

	return newRigOffering(t)
}

// newRigOffering is [newRig] with a publisher that agrees on a key over one of
// exchanges alone.
func newRigOffering(t *testing.T, exchanges ...tls.CurveID) rig {
	t.Helper()

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	asset := "/greet/v1.0.0/greet-" + host.OS() + "-" + host.Arch() + tooltest.Exe()
	publisher := releasetest.ServeOffering(t, map[string][]byte{asset: greeting(t)}, exchanges...)

	projectDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	home := t.TempDir()
	storetest.Writable(t, home)

	rigged := rig{t: t, publisher: publisher, project: projectDir, home: home, asset: asset}
	rigged.manifest(`version = "v1.0.0"`)

	return rigged
}

// manifest writes the project's manifest, with a line for the tool's version.
func (r rig) manifest(version string) {
	r.t.Helper()

	host, err := platform.Host()
	if err != nil {
		r.t.Fatal(err)
	}

	content := `schema = 1
cooldown = { default = "0" }
platforms = ["` + host.String() + `"]
path = ["{project}/scripts"]
env = { MODE = "plain", WHERE = "{project}" }
pass-env = ["TOKEN", "STATUS", "` + asHermetic + `"]

[tools.greet]
source = "` + r.publisher.URL + `/greet/{version}/greet-{os}-{arch}{exe}"
` + version + `
unpack = "none"
provides = { greet = "greet-{os}-{arch}{exe}" }
opt-out.authenticity = "a test's tool, signed by nobody"
` + hostShell()

	if err := errors.Join(
		os.MkdirAll(filepath.Join(r.project, manifest.Directory), 0o755),
		os.WriteFile(filepath.Join(r.project, manifest.Directory, manifest.File), []byte(content), 0o644),
	); err != nil {
		r.t.Fatal(err)
	}
}

// hostShell is the manifest's table that names the host's shell, the one
// [inShell] runs: a test that runs a line of shell names what runs it, as a
// project does.
func hostShell() string {
	if runtime.GOOS == "windows" {
		return "\n[system.windows]\ncmd = '" + os.Getenv("SystemRoot") + `\System32\cmd.exe` + "'\n"
	}

	return "\n[system." + runtime.GOOS + "]\nsh = \"/bin/sh\"\n"
}

// hostShellListed is the line of list for what [hostShell] names.
func hostShellListed() string {
	if runtime.GOOS == "windows" {
		return "cmd\t" + os.Getenv("SystemRoot") + `\System32\cmd.exe` + "\tthe host's\tvouched for by nothing\n"
	}

	return "sh\t/bin/sh\tthe host's\tvouched for by nothing\n"
}

func (r rig) environ(extra ...string) []string {
	return append([]string{root.HomeVariable + "=" + r.home, "HOME=" + r.home}, extra...)
}

// outcome is what a run of the command line left: its exit status and what it
// wrote.
type outcome struct {
	status         int
	stdout, stderr string
}

// hermetic runs the command line in this process.
func (r rig) hermetic(environ []string, args ...string) outcome {
	r.t.Helper()

	var stdout, stderr bytes.Buffer

	status := here(r.t.Context(), cli.App{
		Args: args, Environ: environ, Dir: r.project, Executable: os.Args[0],
		Stdout: &stdout, Stderr: &stderr, Roots: r.publisher.Roots,
		GitHub: r.publisher.URL, GitHubWeb: r.publisher.URL, Now: r.now,
		TrustRoot:       verifytest.Read(r.t, verifytest.TrustRoot),
		GitHubTrustRoot: verifytest.Read(r.t, verifytest.GitHubTrustRoot),
	})

	return outcome{status, stdout.String(), stderr.String()}
}

// must runs the command line and fails the test unless it succeeds.
func (r rig) must(args ...string) string {
	r.t.Helper()

	// An exec that succeeds replaces this process, the test's own, which then
	// exits as the command did: every test unfinished, and none failed.
	if len(args) > 0 && args[0] == "exec" && !slices.Contains(args, "--explain") {
		r.t.Fatal("an exec that succeeds replaces the process it runs in: run it with child")
	}

	ran := r.hermetic(r.environ(), args...)
	if ran.status != 0 {
		r.t.Fatalf("hermetic %v exited %d:\n%s", args, ran.status, ran.stderr)
	}

	return ran.stdout
}

// child runs the command line as its own process, as a user's shell does.
func (r rig) child(environ []string, args ...string) outcome {
	r.t.Helper()

	var stdout, stderr bytes.Buffer

	command := exec.CommandContext(r.t.Context(), os.Args[0], args...)
	command.Dir = r.project
	command.Env = slices.Concat(environ, []string{asHermetic + "=1"})
	command.Stdout, command.Stderr = &stdout, &stderr

	return left(r.t, command, tooltest.Run(command), &stdout, &stderr)
}

// left is what a child that was run left. One a signal ended has no status,
// and no test expects one: the test fails, and says which signal it was, of
// which process, and what the system accounted to it. A child ended before it
// ran has used next to nothing, and one ended at work has.
func left(t *testing.T, command *exec.Cmd, err error, stdout, stderr *bytes.Buffer) outcome {
	t.Helper()

	exit, exited := errors.AsType[*exec.ExitError](err)

	switch {
	case exited && !exit.Exited():
		t.Fatalf(
			"%q (process %d) did not exit: %s, after %s of its own time and %s of the system's, %+v\nstdout: %s\nstderr: %s",
			command.Args,
			exit.Pid(),
			exit,
			exit.UserTime(),
			exit.SystemTime(),
			exit.SysUsage(),
			stdout,
			stderr,
		)
	case exited:
		return outcome{exit.ExitCode(), stdout.String(), said(stderr.String())}
	case err != nil:
		t.Fatal(err)
	}

	return outcome{0, stdout.String(), said(stderr.String())}
}

func TestLockThenInstall(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	lockPath := filepath.Join(rigged.project, manifest.Directory, lockfile.File)

	early := rigged.hermetic(rigged.environ(), "install")
	if early.status != cli.ExitStale || !strings.Contains(early.stderr, "hermetic lock") {
		t.Errorf("install before lock: %+v; want a failure that names hermetic lock", early)
	}

	rigged.must("lock")

	written, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}

	lock, err := lockfile.Parse(written)
	if err != nil || lock.Tools["greet"].Version != "v1.0.0" {
		t.Fatalf("the lock written holds %+v, %v", lock, err)
	}

	rigged.must("install")
	rigged.must("lock")

	again, err := os.ReadFile(lockPath)
	if err != nil || !bytes.Equal(again, written) {
		t.Errorf("locking again rewrote the lock differently: %v\n%s", err, again)
	}

	if got := rigged.publisher.Requests(rigged.asset); got != 1 {
		t.Errorf("the tool was fetched %d times over lock, install and lock; want once", got)
	}
}

func TestAStaleProjectIsRefused(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")
	rigged.manifest(`version = "v1.0.1"`)

	for _, args := range [][]string{{"install"}, {"exec", "--", "greet"}, {"exec", "--explain"}} {
		ran := rigged.hermetic(rigged.environ(), args...)
		if ran.status != cli.ExitStale || ran.stdout != "" ||
			!strings.Contains(
				ran.stderr,
				"greet changed in the manifest",
			) || !strings.Contains(ran.stderr, "hermetic lock") {
			t.Errorf("hermetic %v on a stale project: %+v; want a failure naming greet and hermetic lock", args, ran)
		}
	}
}

func TestExplain(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	explained := rigged.hermetic(
		rigged.environ("TOKEN=secret", "SECRET=not asked for", "GOFLAGS=-mod=mod", "PATH=/opt/elsewhere/bin"),
		"exec", "--explain",
	)
	if explained.status != 0 {
		t.Fatalf("exec --explain: %+v", explained)
	}

	wants := []string{
		"MODE=plain\tproject (env)\n",
		"WHERE=" + rigged.project + "\tproject (env)\n",
		"TOKEN (value not shown)\tproject (pass-env)\n",
		"HERMETIC_HOME=" + rigged.home + "\thermetic\n",
		"HERMETIC_PROJECT=" + rigged.project + "\thermetic\n",
		"PATH=" + rigged.home + string(filepath.Separator),
	}

	// What the system itself gives a command is the system's: these are Unix's.
	if runtime.GOOS != "windows" {
		wants = append(wants,
			"HOME (value not shown)\tos\n",
			"/bin:"+filepath.Join(rigged.project, "scripts")+"\thermetic\n",
		)
	}

	for _, want := range wants {
		if !strings.Contains(explained.stdout, want) {
			t.Errorf("exec --explain does not say %q:\n%s", want, explained.stdout)
		}
	}

	for _, absent := range []string{"SECRET", "secret", "GOFLAGS", "/opt/elsewhere"} {
		if strings.Contains(explained.stdout, absent) {
			t.Errorf("exec --explain lets %s through:\n%s", absent, explained.stdout)
		}
	}
}

func TestWithNoRootNamedTheRootIsWhereThePlatformSays(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	places := root.Locations{
		Config: filepath.Join(rigged.home, "config"),
		Data:   filepath.Join(rigged.home, "data"),
		State:  filepath.Join(rigged.home, "state"),
		Cache:  filepath.Join(rigged.home, "cache"),
	}

	run := func(args ...string) outcome {
		var stdout, stderr bytes.Buffer

		status := here(t.Context(), cli.App{
			Args: args, Environ: []string{"HOME=" + rigged.home, "XDG_DATA_HOME=/somewhere"}, Dir: rigged.project,
			Executable: os.Args[0],
			Platform:   func() (root.Locations, error) { return places, nil },
			Stdout:     &stdout, Stderr: &stderr, Roots: rigged.publisher.Roots,
		})

		return outcome{status, stdout.String(), stderr.String()}
	}

	if locked := run("lock"); locked.status != 0 {
		t.Fatalf("lock: %+v", locked)
	}

	explained := run("exec", "--explain")
	if explained.status != 0 {
		t.Fatalf("exec --explain: %+v", explained)
	}

	// The command finds the root as its caller did: no one directory to hand it,
	// the platform's own variable instead.
	// The variable is Unix's: Windows names its directories with others.
	carried := runtime.GOOS == "windows" ||
		strings.Contains(explained.stdout, "XDG_DATA_HOME (value not shown)\tos\n")

	if strings.Contains(explained.stdout, root.HomeVariable+"=") || !carried ||
		!strings.Contains(explained.stdout, "PATH="+places.State+string(filepath.Separator)) {
		t.Errorf("exec --explain:\n%s", explained.stdout)
	}

	for _, dir := range []string{
		filepath.Join(places.Data, "store", "trees"), filepath.Join(places.Cache, "downloads", "blobs"),
	} {
		if _, err := os.Stat(dir); err != nil {
			t.Errorf("nothing at %s: %v", dir, err)
		}
	}

	if _, err := os.Stat(places.Config); err == nil {
		t.Errorf("%s was made, and nothing is kept there yet", places.Config)
	}
}

func TestExec(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	environ := rigged.environ("TOKEN=secret", "SECRET=not asked for", "GOFLAGS=-mod=mod", "PATH=/opt/elsewhere/bin")

	// Locking stored the tool: nothing is fetched, so nothing is said.
	want := outcome{0, "MODE=plain WHERE=" + rigged.project + " GOFLAGS=unset TOKEN=secret SECRET=unset\n", ""}
	if greeted := rigged.child(environ, "exec", "--", "greet"); greeted != want {
		t.Errorf("exec -- greet: %+v; want %+v", greeted, want)
	}

	failed := rigged.child(slices.Concat(environ, []string{"STATUS=7"}), "exec", "--", "greet")
	if failed.status != 7 || failed.stderr != "" {
		t.Errorf("exec of a command that exits 7: %+v; want 7 and nothing said", failed)
	}

	// The host has a shell in the base directories, and the sealed environment
	// keeps them: what it does not have is the caller's PATH.
	shell := rigged.child(environ, slices.Concat([]string{"exec", "--"}, inShell("echo $PATH", "echo %PATH%"))...)
	if shell.status != 0 || strings.Contains(shell.stdout, "/opt/elsewhere") {
		t.Errorf("exec -- sh: %+v", shell)
	}

	missing := rigged.child(environ, "exec", "--", "not-provided")
	if missing.status != cli.ExitNotFound || !strings.Contains(missing.stderr, "command not found: not-provided") {
		t.Errorf("exec of a command nobody provides: %+v", missing)
	}
}

// outside is a directory that is in no project, whatever is above it: a
// repository of its own with no manifest, where the search for a project stops.
// The temporary directory tests are given may itself be inside a project.
func outside(t *testing.T) string {
	t.Helper()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	if err = os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	return dir
}

func TestRefusals(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	elsewhere := outside(t)

	for title, test := range map[string]struct {
		environ []string
		dir     string
		args    []string
		status  int
		says    string
	}{
		"nothing typed":         {rigged.environ(), rigged.project, nil, cli.ExitUsage, "usage:"},
		"an unknown command":    {rigged.environ(), rigged.project, []string{"frobnicate"}, cli.ExitUsage, "usage:"},
		"an unknown flag":       {rigged.environ(), rigged.project, []string{"install", "--force"}, cli.ExitUsage, "usage:"},
		"an argument too many":  {rigged.environ(), rigged.project, []string{"lock", "greet"}, cli.ExitUsage, "usage:"},
		"exec with no command":  {rigged.environ(), rigged.project, []string{"exec", "--"}, cli.ExitUsage, "usage:"},
		"no root":               {[]string{"HOME=" + rigged.home}, rigged.project, []string{"install"}, cli.ExitFailure, root.HomeVariable},
		"the old root variable": {rigged.environ("HERMETIC_ROOT_DIR=/elsewhere"), rigged.project, []string{"install"}, cli.ExitFailure, "HERMETIC_ROOT_DIR"},
		"no project":            {rigged.environ(), elsewhere, []string{"install"}, cli.ExitUnknown, "no project here"},
		"offline, not fetched":  {rigged.environ(root.OfflineVariable + "=1"), rigged.project, []string{"lock"}, cli.ExitOffline, "offline"},
	} {
		var stdout, stderr bytes.Buffer

		status := here(t.Context(), cli.App{
			Args: test.args, Environ: test.environ, Dir: test.dir,
			Stdout: &stdout, Stderr: &stderr, Roots: rigged.publisher.Roots,
		})

		if status != test.status || !strings.Contains(stderr.String(), test.says) || stdout.Len() != 0 {
			t.Errorf("%s: exit %d, stderr %q, stdout %q; want exit %d naming %q",
				title, status, stderr.String(), stdout.String(), test.status, test.says)
		}
	}
}

func TestVersion(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	if version := rigged.must("version"); strings.TrimSpace(version) == "" {
		t.Error("version printed nothing")
	}
}

func TestAManifestThatRequiresALaterHermeticIsRefused(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	path := filepath.Join(rigged.project, manifest.Directory, manifest.File)

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	required := strings.Replace(
		string(content),
		"schema = 1\n",
		"schema = 1\nrequires = { hermetic = \">= 2.0.0\" }\n",
		1,
	)
	if err := os.WriteFile(path, []byte(required), 0o644); err != nil {
		t.Fatal(err)
	}

	run := func(version string, args ...string) outcome {
		var stdout, stderr bytes.Buffer

		status := here(t.Context(), cli.App{
			Args: args, Environ: rigged.environ(), Dir: rigged.project, Version: version,
			Stdout: &stdout, Stderr: &stderr, Roots: rigged.publisher.Roots,
		})

		return outcome{status, stdout.String(), stderr.String()}
	}

	for _, args := range [][]string{{"lock"}, {"install"}, {"list"}, {"exec", "--explain"}} {
		if ran := run("v1.9.0", args...); ran.status != cli.ExitFailure || ran.stdout != "" ||
			!strings.Contains(ran.stderr, "2.0.0") || !strings.Contains(ran.stderr, "v1.9.0") {
			t.Errorf("hermetic %v, by a hermetic older than required: %+v", args, ran)
		}
	}

	if ran := run("v2.0.0", "lock"); ran.status != 0 {
		t.Errorf("lock, by the hermetic required: %+v", ran)
	}

	// The commands that touch no project still work.
	if ran := run("v1.9.0", "root"); ran.status != 0 {
		t.Errorf("root, by a hermetic older than a project requires: %+v", ran)
	}
}

func TestLockingAtOnceResolvesOnce(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	var locking sync.WaitGroup

	for range 4 {
		locking.Go(func() {
			if ran := rigged.hermetic(rigged.environ(), "lock"); ran.status != 0 {
				t.Errorf("lock, with others at once: %+v", ran)
			}
		})
	}

	locking.Wait()

	// The second writer waits for the first, and finds its lock current.
	if got := rigged.publisher.Requests(rigged.asset); got != 1 {
		t.Errorf("the tool was fetched %d times by four lock commands at once; want once", got)
	}

	rigged.must("install")
}

func TestTheHostConfigurationPassesVariablesToEveryProject(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	configuration := filepath.Join(rigged.home, "config.toml")
	if err := os.WriteFile(configuration, []byte("schema = 1\npass-env = [\"SECRET\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	explained := rigged.hermetic(rigged.environ("SECRET=hunter2", "GOFLAGS=-mod=mod"), "exec", "--explain")
	if explained.status != 0 || !strings.Contains(explained.stdout, "SECRET (value not shown)\thost (pass-env)\n") ||
		strings.Contains(explained.stdout, "hunter2") || strings.Contains(explained.stdout, "GOFLAGS") {
		t.Errorf("exec --explain: %+v", explained)
	}

	// A configuration that cannot be read as written stops the command: what
	// it says is not guessed.
	if err := os.WriteFile(configuration, []byte("schema = 1\npass = [\"SECRET\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if ran := rigged.hermetic(rigged.environ(), "exec", "--explain"); ran.status != cli.ExitFailure ||
		!strings.Contains(ran.stderr, "config.toml") {
		t.Errorf("with a host configuration that is not one: %+v", ran)
	}
}

func TestAJobOfGitHubActionsIsDetected(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	explained := rigged.hermetic(
		rigged.environ("GITHUB_ACTIONS=true", "GITHUB_SHA=0123abcd", "ACTIONS_RUNTIME_TOKEN=secret"),
		"exec", "--explain",
	)
	if explained.status != 0 ||
		!strings.Contains(explained.stdout, "GITHUB_SHA (value not shown)\tprofile (GitHub Actions)\n") ||
		strings.Contains(explained.stdout, "ACTIONS_RUNTIME_TOKEN") {
		t.Errorf("exec --explain: %+v", explained)
	}
}

// A tool that excludes a platform is locked for the others, and is not there
// on that one: nothing is fetched for them, and nothing answers to its names.
func TestAToolIsNotThereOnAPlatformItExcludes(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	elsewhere := other(t, host)
	file := "/absent/v1.0.0/absent-" + elsewhere.OS() + "-" + elsewhere.Arch()
	// What elsewhere runs: this host's own program is refused there.
	rigged.publisher.Set(file, []byte(program(t, elsewhere, greet)))

	path := filepath.Join(rigged.project, manifest.Directory, manifest.File)

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	written := strings.Replace(string(content), `["`+host.String()+`"]`,
		`["`+host.String()+`", "`+elsewhere.String()+`"]`, 1)
	written = strings.Replace(written, `unpack = "none"`,
		`unpack = "none"`+"\n"+`exclude = { "`+elsewhere.String()+`" = "a test's tool, for this host" }`, 1)
	written += `
[tools.absent]
source = "` + rigged.publisher.URL + `/absent/{version}/absent-{os}-{arch}"
version = "v1.0.0"
unpack = "none"
exclude = { "` + host.String() + `" = "a test's tool, for another" }
provides = { absent = "absent-{os}-{arch}" }
opt-out.authenticity = "a test's tool, signed by nobody"
`

	if err = os.WriteFile(path, []byte(written), 0o644); err != nil {
		t.Fatal(err)
	}

	rigged.must("lock")

	lock, err := os.ReadFile(filepath.Join(rigged.project, manifest.Directory, "hermetic.lock"))
	if err != nil {
		t.Fatal(err)
	}

	if got := strings.Count(string(lock), "url = "); got != 2 {
		t.Errorf("the lock holds %d files; want one for each tool:\n%s", got, lock)
	}

	if ran := rigged.child(rigged.environ(), "exec", "--", "greet"); ran.status != 0 {
		t.Errorf("exec greet: %+v", ran)
	}

	if ran := rigged.child(rigged.environ(), "exec", "--", "absent"); ran.status != cli.ExitNotFound {
		t.Errorf("exec of a tool that is for another platform: %+v", ran)
	}

	if which := rigged.hermetic(rigged.environ(), "which", "absent"); which.status != cli.ExitUnknown {
		t.Errorf("which of a tool that is for another platform: %+v", which)
	}

	if where := rigged.hermetic(rigged.environ(), "path", "absent"); where.status != cli.ExitUnknown ||
		!strings.Contains(where.stderr, "absent is not published for "+host.String()) {
		t.Errorf("path of a tool that is for another platform: %+v", where)
	}
}
