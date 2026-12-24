package cli_test

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/tooltest"
)

// hostProgram is a program every host of these tests has, the command line
// that has it print one word, and a second program of the host, which a
// project that does not name it cannot run.
func hostProgram() (file string, prints []string, other string) {
	if runtime.GOOS == "windows" {
		system32 := os.Getenv("SystemRoot") + `\System32`

		return system32 + `\cmd.exe`, []string{"/c", "echo printed"}, "where"
	}

	return "/bin/sh", []string{"-c", "echo printed"}, "ls"
}

// system rewrites the project's manifest to name these programs of this host,
// and no other. One written as a table is written as it is.
func (r rig) system(programs map[string]string) {
	r.t.Helper()

	path := filepath.Join(r.project, manifest.Directory, manifest.File)

	content, err := os.ReadFile(path)
	if err != nil {
		r.t.Fatal(err)
	}

	kept, _, _ := strings.Cut(string(content), "\n[system.")

	var written strings.Builder

	written.WriteString(kept + "\n[system." + runtime.GOOS + "]\n")

	for _, name := range slices.Sorted(maps.Keys(programs)) {
		if strings.HasPrefix(programs[name], "{") {
			written.WriteString(name + " = " + programs[name] + "\n")

			continue
		}

		written.WriteString(name + " = '" + programs[name] + "'\n")
	}

	if err = os.WriteFile(path, []byte(written.String()), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func TestACommandRunsWhatTheProjectNamesOfTheHostAndNothingElse(t *testing.T) {
	t.Parallel()

	file, prints, other := hostProgram()

	rigged := newRig(t)
	rigged.system(map[string]string{"shell": file})
	rigged.must("lock")

	// The caller's PATH has the host's programs; the command's has none of them.
	environ := rigged.environ("PATH=" + os.Getenv("PATH"))

	// A program the project names runs, under the name it gives it.
	ran := rigged.child(environ, append([]string{"exec", "--", "shell"}, prints...)...)
	if ran.status != 0 || strings.TrimSpace(ran.stdout) != "printed" || ran.stderr != "" {
		t.Errorf("exec of a program of the host the project names: %+v", ran)
	}

	for _, name := range []string{"shell", "SHELL"} {
		if where := strings.TrimSpace(rigged.must("which", name)); where != file {
			t.Errorf("which %s = %q, want %q", name, where, file)
		}
	}

	// One it does not name is not there, by the name the host has it under or
	// any other.
	for _, name := range []string{other, filepath.Base(file)} {
		missing := rigged.child(environ, "exec", "--", name)
		if missing.status != cli.ExitNotFound || !strings.Contains(missing.stderr, "command not found") {
			t.Errorf("exec of %s, which the project does not name: %+v", name, missing)
		}
	}

	// The project's own tool is found as before.
	if greeted := rigged.child(environ, "exec", "--", "greet"); greeted.status != 0 {
		t.Errorf("exec of the project's tool: %+v", greeted)
	}

	// Allow shows what the name runs, and that nothing vouches for it.
	want := "on " + runtime.GOOS + ", shell runs the host's " + file + ", which nothing vouches for\n"
	if shown := rigged.hermetic(rigged.environ(), "allow"); !strings.Contains(shown.stdout, want) {
		t.Errorf("allow does not say %q:\n%s", want, shown.stdout)
	}
}

func TestAProgramTheHostLacksOrAToolProvidesIsRefused(t *testing.T) {
	t.Parallel()

	file, _, _ := hostProgram()
	gone := filepath.Join(filepath.Dir(file), "no-such-program-of-the-host")

	for title, test := range map[string]struct {
		programs map[string]string
		says     []string
	}{
		"a file the host lacks": {
			map[string]string{"gone": gone},
			[]string{"no such program on this host", "system." + runtime.GOOS + ".gone"},
		},
		"a directory": {
			map[string]string{"bin": filepath.Dir(file)},
			[]string{"no such program on this host", "is not a file"},
		},
	} {
		rigged := newRig(t)
		rigged.system(test.programs)
		rigged.must("lock")

		// The whole environment is refused, the project's own tool with it: a
		// script would find the program missing halfway.
		ran := rigged.child(rigged.environ(), "exec", "--", "greet")
		if ran.status != cli.ExitFailure || ran.stdout != "" {
			t.Errorf("%s: %+v, want a failure", title, ran)
		}

		for _, say := range test.says {
			if !strings.Contains(ran.stderr, say) {
				t.Errorf("%s: the error does not name %q: %s", title, say, ran.stderr)
			}
		}
	}

	// A name a tool provides is nobody's on any host: the manifest is refused
	// as it is read, and no lock is written for it.
	rigged := newRig(t)
	rigged.system(map[string]string{"greet": file})

	refused := rigged.hermetic(rigged.environ(), "lock")
	if refused.status == 0 || !strings.Contains(refused.stderr, "system."+runtime.GOOS+".greet") {
		t.Errorf("lock of a project whose tool provides a name of the host's: %+v", refused)
	}

	if _, err := os.Lstat(
		filepath.Join(rigged.project, manifest.Directory, "hermetic.lock"),
	); !errors.Is(
		err,
		fs.ErrNotExist,
	) {
		t.Errorf("a refused lock left a lock: %v", err)
	}
}

// elsewhereScript is the name of a file a test publishes for a platform that
// is not the host's.
const elsewhereScript = "greet-elsewhere"

// A name is a tool's or the host's platform by platform: a tool the manifest
// leaves out of a platform does not provide its name there, and the host's
// program has it. One name is then a tool's where the tool is published and
// the host's elsewhere, in one manifest.
func TestANameIsTheHostsWhereItsToolIsLeftOut(t *testing.T) {
	t.Parallel()

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	// Of another system: the host's programs are named by system, and a tool
	// for this system's other architecture would provide the name there.
	other := "linux/amd64"
	if host.OS() == "linux" {
		other = "darwin/arm64"
	}

	file, prints, _ := hostProgram()

	rigged := newRig(t)
	rigged.manifest(`version = "v1.0.0"` + "\n" + `exclude = { "` + host.String() + `" = "the host has its own" }`)

	// The other platform's file is a script: the host's program, where it is
	// one built for the host, is no program of another system.
	rigged.publisher.Set("/greet/v1.0.0/"+elsewhereScript, []byte("#!/bin/sh\necho elsewhere\n"))

	own := strings.ReplaceAll(rigged.manifestText(), "greet-{os}-{arch}{exe}", elsewhereScript)
	rigged.write(strings.Replace(own, `platforms = ["`, `platforms = ["`+other+`", "`, 1))
	rigged.system(map[string]string{"greet": file})
	rigged.must("lock")

	environ := rigged.environ("PATH=" + os.Getenv("PATH"))

	ran := rigged.child(environ, append([]string{"exec", "--", "greet"}, prints...)...)
	if ran.status != 0 || strings.TrimSpace(ran.stdout) != "printed" || ran.stderr != "" {
		t.Errorf("exec of a name the host has, and a tool provides on another platform alone: %+v", ran)
	}

	if where := strings.TrimSpace(rigged.must("which", "greet")); where != file {
		t.Errorf("which greet = %q, want the host's %q", where, file)
	}
}

// A program the manifest says a host may lack is a name where the host has
// it, and no name where it does not: the environment stands either way.
func TestAProgramAHostMayLackIsANameWhereItIsThere(t *testing.T) {
	t.Parallel()

	file, prints, _ := hostProgram()
	gone := filepath.Join(filepath.Dir(file), "no-such-program-of-the-host")
	optional := func(file string) string { return "{ file = '" + file + "', optional = true }" }

	rigged := newRig(t)
	rigged.system(map[string]string{"shell": optional(file), "gone": optional(gone)})
	rigged.must("lock")

	if greeted := rigged.child(rigged.environ(), "exec", "--", "greet"); greeted.status != 0 {
		t.Errorf("exec of the project's tool, on a host that lacks a program it may lack: %+v", greeted)
	}

	ran := rigged.child(rigged.environ(), append([]string{"exec", "--", "shell"}, prints...)...)
	if ran.status != 0 || strings.TrimSpace(ran.stdout) != "printed" {
		t.Errorf("exec of a program the host may lack, and has: %+v", ran)
	}

	missing := rigged.child(rigged.environ(), "exec", "--", "gone")
	if missing.status != cli.ExitNotFound || !strings.Contains(missing.stderr, "command not found") {
		t.Errorf("exec of a program the host may lack, and does: %+v", missing)
	}

	// The name is the project's, and the answer says so, with what is wrong: a
	// name the project does not know is another answer, and another status.
	for _, name := range []string{"gone", "GONE"} {
		found := rigged.hermetic(rigged.environ(), "which", name)
		if found.status != cli.ExitFailure || found.stdout != "" ||
			!strings.Contains(found.stderr, "system."+runtime.GOOS+".gone") || !strings.Contains(found.stderr, gone) ||
			strings.Contains(found.stderr, "no tool provides") {
			t.Errorf("which %s, a program the host may lack, and does: %+v", name, found)
		}
	}

	if unknown := rigged.hermetic(rigged.environ(), "which", "nobody"); unknown.status != cli.ExitUnknown {
		t.Errorf("which of a name the project does not know: %+v", unknown)
	}

	listed := rigged.must("list")
	for _, want := range []string{
		"gone\t" + gone + "\tnot on this host, which may lack it",
		"shell\t" + file + "\tthe host's, which may lack it",
	} {
		if !strings.Contains(listed, want) {
			t.Errorf("list does not say %q:\n%s", want, listed)
		}
	}

	want := "gone runs the host's " + gone + ", which nothing vouches for; on a host without it the name is not found\n"
	if shown := rigged.hermetic(rigged.environ(), "allow"); !strings.Contains(shown.stdout, want) {
		t.Errorf("allow does not say %q:\n%s", want, shown.stdout)
	}

	// Said to be one a host must have, the same file refuses the environment.
	rigged.system(map[string]string{"gone": gone})
	rigged.must("lock")

	if refused := rigged.child(rigged.environ(), "exec", "--", "greet"); refused.status != cli.ExitFailure {
		t.Errorf("exec with a program the host must have, and lacks: %+v", refused)
	}
}

// Typed in an allowed project, a program the host may lack is found from the
// call after its file appears, and no longer from the call after it is gone.
// Where the host lacks it the name is not found: it is the project's, and
// does not fall to what the caller's PATH has next under it.
func TestAProgramAHostMayLackIsFoundFromTheDayItIsThere(t *testing.T) {
	t.Parallel()

	file, prints, _ := hostProgram()
	maybe := filepath.Join(t.TempDir(), "maybe"+tooltest.Exe())

	rigged := newRig(t)
	rigged.system(map[string]string{"shell": file, "maybe": "{ file = '" + maybe + "', optional = true }"})
	rigged.must("lock")

	hermetic := installed(t)
	links := filepath.Join(rigged.home, "bin")

	elsewhere := t.TempDir()
	tooltest.Write(t, filepath.Join(elsewhere, "maybe"+tooltest.Exe()),
		tooltest.Program(t, "#!/bin/sh\necho elsewhere\n"))

	path := "PATH=" + links + string(os.PathListSeparator) + elsewhere + basePath()
	asked := append([]string{asHermetic + "=1"}, rigged.environ(path)...)

	if allowed := run(t, rigged.project, asked, hermetic, "allow"); allowed.status != 0 {
		t.Fatalf("allow: %+v", allowed)
	}

	// The shell is typed, and calls the program: nothing but what the shell's
	// entry was computed from tells its launcher that the host changed.
	shell := filepath.Join(links, "shell"+tooltest.Exe())
	typed := filepath.Join(links, "maybe"+tooltest.Exe())

	lacked := func(when string) {
		t.Helper()

		for range 2 {
			if called := run(t, rigged.project, asked, shell, prints[0], "maybe"); called.status == 0 ||
				called.stdout != "" {
				t.Errorf("%s, the shell calling the program: %+v, want no such command", when, called)
			}

			if called := run(t, rigged.project, asked, typed); called.status != cli.ExitNotFound ||
				called.stdout != "" || !strings.Contains(called.stderr, "command not found") {
				t.Errorf("%s, the program typed: %+v, want no such command", when, called)
			}
		}
	}

	lacked("on a host that lacks it")

	tooltest.Write(t, maybe, tooltest.Program(t, "#!/bin/sh\necho here\n"))

	for range 2 {
		for called, ran := range map[string]outcome{
			"the shell calling the program": run(t, rigged.project, asked, shell, prints[0], "maybe"),
			"the program typed":             run(t, rigged.project, asked, typed),
		} {
			if ran.status != 0 || strings.TrimSpace(ran.stdout) != "here" {
				t.Errorf("once the host has it, %s: %+v", called, ran)
			}
		}
	}

	if err := os.Remove(maybe); err != nil {
		t.Fatal(err)
	}

	lacked("once the host has it no longer")
}
