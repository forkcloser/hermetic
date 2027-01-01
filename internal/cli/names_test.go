package cli_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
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

	return left(t, command, tooltest.Run(command), &stdout, &stderr)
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
// looked for by, and a compiled program's is what its launcher started it as.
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

				return filepath.Base(as) == provided
			}

			hermetic := installed(t)
			links := filepath.Join(rigged.home, "bin")
			link := filepath.Join(links, provided+tooltest.Exe())

			// What every spelling means when hermetic stands aside.
			elsewhere := t.TempDir()

			for _, spelled := range []string{"greet", "Greet", "GREET"} {
				tooltest.Write(t, filepath.Join(elsewhere, spelled+tooltest.Exe()),
					tooltest.Program(t, "#!/bin/sh\necho elsewhere\n"))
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

	tooltest.Write(t, asCalled, tooltest.Program(t, "#!/bin/sh\necho as called\n"))

	asWritten := filepath.Join(elsewhere, "Greet"+tooltest.Exe())
	if _, err := os.Lstat(asWritten); err == nil {
		t.Skip("this volume holds one file for both spellings")
	}

	tooltest.Write(t, asWritten, tooltest.Program(t, "#!/bin/sh\necho as the project writes it\n"))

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

// A manifest whose names no command could run is refused by whatever reads it,
// lock first: locked, it would be a project that looks ready and runs nothing.
func TestNamesNoCommandCouldRunAreRefusedBeforeALock(t *testing.T) {
	t.Parallel()

	one := `provides = { greet = "greet-{os}-{arch}{exe}" }`
	shell, _, _ := strings.Cut(strings.TrimPrefix(hostShell(), "\n[system."+runtime.GOOS+"]\n"), " =")

	for title, test := range map[string]struct{ provides, more, said string }{
		"two names of a package but for case": {
			`provides = { greet = "greet-{os}-{arch}{exe}", GREET = "greet-{os}-{arch}{exe}" }`, "",
			"GREET and greet differ by case alone",
		},
		"two packages' names but for case": {
			one, "\n[tools.salute]\nsource = \"https://example.org/salute-{version}\"\nversion = \"v1.0.0\"\n" +
				"unpack = \"none\"\nprovides = { Greet = \"salute-{version}\" }\nopt-out.authenticity = \"a test's\"\n",
			"greet of greet and Greet of salute differ by case alone",
		},
		"a package's name and the host's but for case": {
			strings.Replace(one, "greet =", strings.ToUpper(shell)+" =", 1), "",
			"system." + runtime.GOOS + "." + shell + " differ by case alone",
		},
		"hermetic's own name": {
			strings.Replace(one, "greet =", "Hermetic =", 1), "", "the name is hermetic's own",
		},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			rigged := newRig(t)

			written := rigged.manifestText()
			if !strings.Contains(written, one) {
				t.Fatal("the manifest of the rig does not provide greet as this test expects")
			}

			rigged.write(strings.Replace(written, one, test.provides, 1) + test.more)

			for _, command := range [][]string{{"lock"}, {"exec", "--", "greet"}, {"list"}} {
				refused := rigged.hermetic(rigged.environ(), command...)
				if refused.status == 0 || !strings.Contains(refused.stderr, test.said) {
					t.Errorf("%v: %+v; want %q", command, refused, test.said)
				}
			}

			if _, err := os.Lstat(
				filepath.Join(rigged.project, manifest.Directory, "hermetic.lock"),
			); !errors.Is(
				err,
				fs.ErrNotExist,
			) {
				t.Errorf("a refused lock left a lock: %v", err)
			}
		})
	}
}

// The same for a program of the host that two files of a project name in two
// cases: no check of one file sees it.
func TestAHostProgramNamedInTwoCasesByTwoFilesIsRefusedBeforeALock(t *testing.T) {
	t.Parallel()

	named := hostShell()
	shell, _, _ := strings.Cut(strings.TrimPrefix(named, "\n[system."+runtime.GOOS+"]\n"), " =")
	cased := strings.Replace(named, "\n"+shell+" =", "\n"+strings.ToUpper(shell)+" =", 1)
	said := strings.ToUpper(shell) + " and " + shell + " differ by case alone"

	const more = "shared/more.toml"

	for title, write := range map[string]func(includingRig){
		"the project's and an include's": func(rigged includingRig) {
			rigged.file(baseline, rigged.header()+rigged.tool("greet", "v2.0.0")+cased)
			rigged.own("[[include]]\npath = \""+baseline+"\"\n", named)
		},
		"two includes'": func(rigged includingRig) {
			rigged.file(baseline, rigged.header()+rigged.tool("greet", "v2.0.0")+named)
			rigged.file(more, rigged.header()+cased)
			rigged.own("[[include]]\npath = \"" + baseline + "\"\n\n[[include]]\npath = \"" + more + "\"\n")
		},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			rigged := newIncludingRig(t)
			write(rigged)

			for _, command := range [][]string{{"lock"}, {"exec", "--", "greet"}, {"list"}} {
				refused := rigged.hermetic(rigged.environ(), command...)
				if refused.status == 0 || !strings.Contains(refused.stderr, said) {
					t.Errorf("%v: %+v; want %q", command, refused, said)
				}
			}

			if _, err := os.Lstat(
				filepath.Join(rigged.project, manifest.Directory, "hermetic.lock"),
			); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("a refused lock left a lock: %v", err)
			}
		})
	}
}

// A project nobody allowed decides nothing, whatever its manifest holds: one
// that cannot be read is no reason for its names to stop running, in a tree
// anybody may have written. Once allowed, its names are the project's, and a
// manifest that cannot be read is what is wrong with them.
func TestANameOfAProjectNeverAllowedRunsWhateverItsManifestHolds(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	hermetic := installed(t)
	links := filepath.Join(rigged.home, "bin")
	link := filepath.Join(links, "greet"+tooltest.Exe())

	elsewhere := t.TempDir()
	tooltest.Write(
		t,
		filepath.Join(elsewhere, "greet"+tooltest.Exe()),
		tooltest.Program(t, "#!/bin/sh\necho next on PATH\n"),
	)

	// Every call here is one hermetic decides: nothing it could replay is kept
	// for a manifest it cannot read.
	asked := append([]string{asHermetic + "=1"},
		rigged.environ("PATH="+links+string(os.PathListSeparator)+elsewhere+basePath())...)

	written := filepath.Join(rigged.project, manifest.Directory, manifest.File)

	sound, err := os.ReadFile(written)
	if err != nil {
		t.Fatal(err)
	}

	// Allowed, for its link to be there and for what follows to differ.
	if done := run(t, rigged.project, asked, hermetic, "allow"); done.status != 0 {
		t.Fatalf("allow: %+v", done)
	}

	if err = os.WriteFile(written, []byte("schema = 1\nno manifest goes on like this\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	stopped := run(t, rigged.project, asked, link)
	if stopped.status == 0 || stopped.stdout != "" || !strings.Contains(stopped.stderr, "invalid manifest") {
		t.Errorf("allowed, its manifest unreadable: %+v; want the refusal, and nothing run", stopped)
	}

	// No longer allowed: disallow reads the manifest it has, which is sound.
	if err = os.WriteFile(written, sound, 0o644); err != nil {
		t.Fatal(err)
	}

	if done := run(t, rigged.project, asked, hermetic, "disallow"); done.status != 0 {
		t.Fatalf("disallow: %+v", done)
	}

	if err = os.WriteFile(written, []byte("schema = 1\nno manifest goes on like this\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for range 2 {
		through := run(t, rigged.project, asked, link)
		if through.status != 0 || through.stdout != "next on PATH\n" ||
			!strings.Contains(through.stderr, "nobody allowed it yet") ||
			!strings.Contains(through.stderr, "invalid manifest") {
			t.Errorf("never allowed, its manifest unreadable: %+v; want what comes next, and the reason said", through)
		}
	}
}

// What a tree holds beside a manifest that is not TOML stops no linked name
// either, while nobody allowed it: an include that is not there, a pointer to
// a repository that is not there. What is not the tree's word is kept: an
// approval that cannot be read may be one, and a project the caller names
// where there is none is the caller's mistake.
func TestOnlyATreeNobodyAllowedStandsAsideWhenItCannotBeRead(t *testing.T) {
	t.Parallel()

	const (
		notTOML = "schema = 1\nno manifest goes on like this\n"
		line    = "nobody allowed it yet"
		unbound = "its repository cannot be read"
	)

	for name, test := range map[string]struct {
		// allowed leaves the approval there, and what it holds when not empty.
		allowed  bool
		approval string
		breaks   func(t *testing.T, rigged rig, written string, sound []byte)
		// named is HERMETIC_PROJECT, as a path under the project.
		named  string
		status int
		ran    string
		says   []string
	}{
		"an include that is not there": {
			breaks: func(t *testing.T, _ rig, written string, sound []byte) {
				t.Helper()
				write(t, written, string(sound)+"\n[[include]]\npath = \"shared/none.toml\"\n")
			},
			ran:  "next on PATH\n",
			says: []string{line, "shared/none.toml"},
		},
		"a pointer to a repository that is not there": {
			breaks: func(t *testing.T, rigged rig, _ string, _ []byte) {
				t.Helper()
				write(t, filepath.Join(rigged.project, ".git"), "gitdir: "+filepath.Join(rigged.project, "nowhere")+"\n")
			},
			ran:  "next on PATH\n",
			says: []string{unbound, "nowhere"},
		},
		// No approval can be looked for: what was allowed of the tree while its
		// repository could be read is not found, and is there when it can again.
		"a pointer to a repository that is not there, in a project that was allowed": {
			allowed: true,
			breaks: func(t *testing.T, rigged rig, _ string, _ []byte) {
				t.Helper()
				write(t, filepath.Join(rigged.project, ".git"), "gitdir: "+filepath.Join(rigged.project, "nowhere")+"\n")
			},
			ran:  "next on PATH\n",
			says: []string{unbound, "nowhere"},
		},
		"an approval that cannot be read": {
			allowed:  true,
			approval: "no approval goes on like this",
			breaks: func(t *testing.T, _ rig, written string, _ []byte) {
				t.Helper()
				write(t, written, notTOML)
			},
			status: cli.ExitFailure,
			says:   []string{"invalid manifest"},
		},
		"no project where the caller names one": {
			breaks: func(*testing.T, rig, string, []byte) {},
			named:  "docs",
			status: cli.ExitUnknown,
			says:   []string{"no project here"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rigged := newRig(t)
			rigged.must("lock")

			hermetic := installed(t)
			links := filepath.Join(rigged.home, "bin")
			link := filepath.Join(links, "greet"+tooltest.Exe())

			elsewhere := t.TempDir()
			tooltest.Write(t, filepath.Join(elsewhere, "greet"+tooltest.Exe()),
				tooltest.Program(t, "#!/bin/sh\necho next on PATH\n"))

			asked := append([]string{asHermetic + "=1"},
				rigged.environ("PATH="+links+string(os.PathListSeparator)+elsewhere+basePath())...)

			written := filepath.Join(rigged.project, manifest.Directory, manifest.File)

			sound, err := os.ReadFile(written)
			if err != nil {
				t.Fatal(err)
			}

			// Allowed, for its link to be there.
			if done := run(t, rigged.project, asked, hermetic, "allow"); done.status != 0 {
				t.Fatalf("allow: %+v", done)
			}

			switch {
			case test.approval != "":
				kept, failed := filepath.Glob(filepath.Join(rigged.home, "projects", "*", "approvals", "*.json"))
				if failed != nil || len(kept) != 1 {
					t.Fatalf("the approvals of the root: %v, %v", kept, failed)
				}

				write(t, kept[0], test.approval)
			case !test.allowed:
				if done := run(t, rigged.project, asked, hermetic, "disallow"); done.status != 0 {
					t.Fatalf("disallow: %+v", done)
				}
			}

			test.breaks(t, rigged, written, sound)

			if test.named != "" {
				named := filepath.Join(rigged.project, test.named)
				if err = os.Mkdir(named, 0o755); err != nil {
					t.Fatal(err)
				}

				asked = append(asked, "HERMETIC_PROJECT="+named)
			}

			for range 2 {
				through := run(t, rigged.project, asked, link)
				if through.status != test.status || through.stdout != test.ran {
					t.Errorf("the name, typed: %+v; want status %d and %q run", through, test.status, test.ran)
				}

				for _, said := range test.says {
					if !strings.Contains(through.stderr, said) {
						t.Errorf("the name, typed, says %q; want %q in it", through.stderr, said)
					}
				}

				if strings.Contains(through.stderr, line) && (test.status != 0 || slices.Contains(test.says, unbound)) {
					t.Errorf(
						"%q said of a project that is refused, or of a tree no approval can be looked for",
						through.stderr,
					)
				}
			}
		})
	}
}

// write puts content in a file of a test's.
func write(t *testing.T, file, content string) {
	t.Helper()

	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
