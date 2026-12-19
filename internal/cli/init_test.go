package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/manifest"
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

	if want := "schema = 1\nplatforms = [\"linux/amd64\", \"darwin/arm64\"]\n"; string(content) != want {
		t.Errorf("the manifest is %q, want %q", content, want)
	}

	// The project is one now, with no tool.
	if ran := made.run(made.dir, nil, "list"); ran != (outcome{0, "", ""}) {
		t.Errorf("list in the new project: %+v", ran)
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
