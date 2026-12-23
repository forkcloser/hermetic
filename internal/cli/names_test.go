package cli_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/root"
	"github.com/forkcloser/hermetic/internal/store/storetest"
	"github.com/forkcloser/hermetic/internal/tooltest"
)

// called runs a file as a caller that wrote its name another way: the file is
// the one the directory holds, and the name is what the program is told it
// was called by, as a shell does on a volume that ignores case.
func called(t *testing.T, dir string, environ []string, file, name string) outcome {
	t.Helper()

	var stdout, stderr bytes.Buffer

	command := exec.CommandContext(t.Context(), file)
	command.Args = []string{name}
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

// providing makes the project of a rig provide its tool under another name.
func providing(t *testing.T, rigged rig, name string) {
	t.Helper()

	written := filepath.Join(rigged.project, manifest.Directory, manifest.File)

	content, err := os.ReadFile(written)
	if err != nil {
		t.Fatal(err)
	}

	renamed := strings.Replace(string(content), "provides = { greet =", "provides = { "+name+" =", 1)
	if renamed == string(content) {
		t.Fatal("the manifest of the rig does not provide greet as this test expects")
	}

	if err = os.WriteFile(written, []byte(renamed), 0o644); err != nil {
		t.Fatal(err)
	}
}

// startedAs is a tool that says how it was started, after what it sees of the
// environment: a script's $0 is the file the system found for the name it was
// looked for by. A compiled program has none.
const startedAs = `#!/bin/sh
echo "MODE=$MODE AS=$0"
`

// A name of the project is the project's in any case, on every system: one
// that passed for a name the project does not provide would run what comes
// next on PATH, with no word, and leave that for the name as written too. Its
// tool is started under the name as the project writes it.
func TestANameIsTheProjectsInAnyCase(t *testing.T) {
	t.Parallel()

	for provided, spellings := range map[string][]string{
		"greet": {"GREET", "Greet", "greet"},
		"Greet": {"greet", "GREET", "Greet"},
	} {
		t.Run(provided, func(t *testing.T) {
			t.Parallel()

			rigged := newRig(t)
			rigged.publisher.Set(rigged.asset, tooltest.Program(t, startedAs))

			if provided != "greet" {
				providing(t, rigged, provided)
			}

			rigged.must("lock")

			// The project's tool, sealed, started under the project's name.
			sealed := func(ran outcome) bool {
				said, as, told := strings.Cut(strings.TrimSpace(ran.stdout), " AS=")
				if ran.status != 0 || ran.stderr != "" || !told || said != "MODE=plain" {
					return false
				}

				return runtime.GOOS == "windows" || filepath.Base(as) == provided
			}

			hermetic := installed(t)
			links := filepath.Join(rigged.home, "bin")
			link := filepath.Join(links, provided+tooltest.Exe())

			// What every spelling means when hermetic stands aside.
			elsewhere := t.TempDir()

			for _, spelled := range []string{"greet", "Greet", "GREET"} {
				if err := os.WriteFile(
					filepath.Join(elsewhere, spelled+tooltest.Exe()),
					tooltest.Program(t, "#!/bin/sh\necho elsewhere\n"),
					0o755,
				); err != nil {
					t.Fatal(err)
				}
			}

			path := "PATH=" + links + string(os.PathListSeparator) + elsewhere + basePath()
			caller := rigged.environ("TOKEN=secret", path)
			asked := append([]string{asHermetic + "=1"}, caller...)

			if allowed := run(t, rigged.project, asked, hermetic, "allow"); allowed.status != 0 {
				t.Fatalf("allow: %+v", allowed)
			}

			// The first spelling is called before the name was ever called as
			// written: nothing is there to replay, and hermetic decides.
			for _, spelled := range spellings {
				ran := called(t, rigged.project, asked, link, spelled)
				if !sealed(ran) {
					t.Errorf("called as %s: %+v; want the project's tool, sealed, as %s", spelled, ran, provided)
				}

				// Where the volume ignores case, the file a shell finds.
				typed := filepath.Join(links, spelled+tooltest.Exe())
				if _, err := os.Lstat(typed); err != nil {
					continue
				}

				if ran = run(t, rigged.project, asked, typed); !sealed(ran) {
					t.Errorf("typed as %s: %+v; want the project's tool, sealed, as %s", spelled, ran, provided)
				}
			}

			// The name as written is the launcher's own to answer by now: with
			// nothing to make this binary be hermetic, a call that reached it
			// would run the tests instead.
			if ran := run(t, rigged.project, caller, link); !sealed(ran) {
				t.Errorf("called as written, after every other spelling: %+v; want the project's tool, sealed", ran)
			}
		})
	}
}

// The project's spelling is for the project's tool. Where the project is not
// allowed, what comes next on PATH is looked for as it was called, by hermetic
// at the first call as by the launcher at the next.
func TestANameOfAProjectNotAllowedIsLookedForAsItWasCalled(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	providing(t, rigged, "Greet")
	rigged.must("lock")

	hermetic := installed(t)
	links := filepath.Join(rigged.home, "bin")
	link := filepath.Join(links, "Greet"+tooltest.Exe())

	elsewhere := t.TempDir()
	asCalled := filepath.Join(elsewhere, "greet"+tooltest.Exe())

	if err := os.WriteFile(asCalled, tooltest.Program(t, "#!/bin/sh\necho as called\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	asWritten := filepath.Join(elsewhere, "Greet"+tooltest.Exe())
	if _, err := os.Lstat(asWritten); err == nil {
		t.Skip("this volume holds one file for both spellings")
	}

	if err := os.WriteFile(
		asWritten,
		tooltest.Program(t, "#!/bin/sh\necho as the project writes it\n"),
		0o755,
	); err != nil {
		t.Fatal(err)
	}

	path := "PATH=" + links + string(os.PathListSeparator) + elsewhere + basePath()
	caller := rigged.environ(path)
	asked := append([]string{asHermetic + "=1"}, caller...)

	// Allowed once, for its link to be there.
	for _, verb := range []string{"allow", "disallow"} {
		if done := run(t, rigged.project, asked, hermetic, verb); done.status != 0 {
			t.Fatalf("%s: %+v", verb, done)
		}
	}

	first := called(t, rigged.project, asked, link, "greet")
	if first.status != 0 || first.stdout != "as called\n" || !strings.Contains(first.stderr, "nobody allowed it yet") {
		t.Errorf("the first call: %+v; want what comes next under the name called, and the reason said", first)
	}

	if next := called(t, rigged.project, caller, link, "greet"); next != first {
		t.Errorf("the next call: %+v; want the same as the first: %+v", next, first)
	}
}

// Inside a tools directory a name is the directory's to say, and the launcher
// that stands for a tool the store does not hold answers to it in any case: it
// asks for the tool as the directory's record names it.
func TestANameNotHeldIsFetchedWhateverTheCaseItIsCalledIn(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	// Another root, whose store holds nothing: the lock is all it is given.
	empty := t.TempDir()
	storetest.Writable(t, empty)

	trusted := filepath.Join(t.TempDir(), "publisher.pem")
	if err := os.WriteFile(trusted, rigged.publisher.Certificate, 0o600); err != nil {
		t.Fatal(err)
	}

	environ := []string{root.HomeVariable + "=" + empty, "HOME=" + empty, trusting + "=" + trusted}

	// A command prepares the directory. It calls no tool, but on Windows a
	// command holds every tool before it runs: a prune leaves the name with no
	// tool behind it, there as where the command fetched none.
	if ran := rigged.child(
		environ,
		append([]string{"exec", "--"}, inShell("exit 0", "exit 0")...)...,
	); ran.status != 0 {
		t.Fatalf("exec of a shell that calls nothing: %+v", ran)
	}

	if pruned := rigged.child(environ, "store", "prune", "--unused-for", "0"); pruned.status != 0 {
		t.Fatalf("store prune: %+v", pruned)
	}

	before := rigged.publisher.Requests(rigged.asset)

	launcher := ""

	if err := filepath.WalkDir(empty, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Name() == "greet"+tooltest.Exe() &&
			filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path)))) == "env" {
			launcher = path
		}

		return err
	}); err != nil || launcher == "" {
		t.Fatalf("no name greet in a tools directory of %s (%v)", empty, err)
	}

	// With nothing to make this binary be hermetic, the launcher's call would
	// run the tests instead.
	ran := called(t, rigged.project, append([]string{asHermetic + "=1"}, environ...), launcher, "GREET")
	if ran.status != 0 || !strings.HasPrefix(ran.stdout, "MODE=") || !strings.Contains(ran.stderr, "fetching greet") {
		t.Errorf("the name, called as GREET with its tool not held: %+v; want it fetched and run", ran)
	}

	if got := rigged.publisher.Requests(rigged.asset); got != before+1 {
		t.Errorf("greet was fetched %d times, and %d before the call; want once more, to run", got, before)
	}
}
