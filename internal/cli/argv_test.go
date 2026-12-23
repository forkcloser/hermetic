package cli_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/root"
	"github.com/forkcloser/hermetic/internal/store/storetest"
	"github.com/forkcloser/hermetic/internal/tooltest"
)

// showsItsName is a program that says what it was started as, its argv[0].
const showsItsName = "#!/bin/sh\necho \"$0\"\n"

// A program that looks for itself from a bare argv[0] searches PATH for the
// name, where the name is a launcher: whatever a launcher starts, it starts
// by a path, the file's own when the name is the file's.
func TestAProgramALauncherStartsIsStartedByItsPath(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	host := t.TempDir()
	program := filepath.Join(host, "show"+tooltest.Exe())

	tooltest.Write(t, program, tooltest.Compiled(t, showsItsName))

	shell, _, _ := hostProgram()
	rigged.system(map[string]string{inShell("", "")[0]: shell, "show": program, "tell": program})
	rigged.must("lock")

	hermetic := installed(t)
	links := filepath.Join(rigged.home, "bin")
	typed := filepath.Join(links, "show"+tooltest.Exe())
	caller := rigged.environ("PATH=" + links + string(os.PathListSeparator) + host + basePath())
	asked := append([]string{asHermetic + "=1"}, caller...)

	if allowed := run(t, rigged.project, asked, hermetic, "allow"); allowed.status != 0 {
		t.Fatalf("allow: %+v", allowed)
	}

	own := outcome{0, program + "\n", ""}

	// Outside any project the launcher stands aside by itself, for the file
	// that comes next on PATH.
	if outside := run(t, host, caller, typed); outside != own {
		t.Errorf("the name, typed outside the project: %+v; want %+v", outside, own)
	}

	// Where a launcher is the name in the environment too, it starts the
	// program the project names; elsewhere the name is a link to the program,
	// and is started as its caller wrote it.
	if runtime.GOOS == "windows" {
		if called := rigged.child(rigged.environ(), "exec", "--", "cmd", "/c", "show"); called != own {
			t.Errorf("show, called by a program of the environment: %+v; want %+v", called, own)
		}

		other := outcome{0, filepath.Join(host, "tell") + "\n", ""}
		if called := rigged.child(rigged.environ(), "exec", "--", "cmd", "/c", "tell"); called != other {
			t.Errorf("tell, another name of the program: %+v; want %+v", called, other)
		}
	}

	if taken := run(t, rigged.project, asked, hermetic, "disallow"); taken.status != 0 {
		t.Fatalf("disallow: %+v", taken)
	}

	// In a project nobody allowed, hermetic stands aside for the launcher.
	refused := run(t, rigged.project, asked, typed)
	if refused.status != 0 || refused.stdout != own.stdout {
		t.Errorf("the name, typed in a project nobody allowed: %+v; want %q", refused, own.stdout)
	}
}

// A tool fetched at its first call is started by hermetic, for the launcher
// that asked: by a path as well, the name it was called by in the directory
// of its file, which is named otherwise.
func TestAToolFetchedAtItsFirstCallIsStartedByAPath(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	rigged.publisher.Set(
		"/show/v1.0.0/show-"+host.OS()+"-"+host.Arch()+tooltest.Exe(),
		tooltest.Compiled(t, showsItsName),
	)

	content := `schema = 1
cooldown = { default = "0" }
platforms = ["` + host.String() + `"]
pass-env = ["` + asHermetic + `", "` + trusting + `"]

[tools.show]
source = "` + rigged.publisher.URL + `/show/{version}/show-{os}-{arch}{exe}"
version = "v1.0.0"
unpack = "none"
provides = { show = "show-{os}-{arch}{exe}" }
opt-out.authenticity = "a test's tool, signed by nobody"
`

	if err = os.WriteFile(
		filepath.Join(rigged.project, manifest.Directory, manifest.File),
		[]byte(content),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	rigged.must("lock")

	// Another root, whose store holds nothing: the lock is all it is given.
	empty := t.TempDir()
	storetest.Writable(t, empty)

	trusted := filepath.Join(t.TempDir(), "publisher.pem")
	if err = os.WriteFile(trusted, rigged.publisher.Certificate, 0o600); err != nil {
		t.Fatal(err)
	}

	environ := []string{root.HomeVariable + "=" + empty, "HOME=" + empty, trusting + "=" + trusted}

	first := rigged.child(environ, "exec", "--", "show")

	started := strings.TrimSuffix(first.stdout, "\n")
	if first.status != 0 || filepath.Base(started) != "show" || !filepath.IsAbs(started) {
		t.Fatalf("exec show, with an empty store: %+v; want the name show, in a directory", first)
	}

	file := filepath.Join(filepath.Dir(started), "show-"+host.OS()+"-"+host.Arch()+tooltest.Exe())
	if _, err = os.Stat(file); err != nil {
		t.Errorf("show was started as %s, which is not where its file is: %v", started, err)
	}
}
