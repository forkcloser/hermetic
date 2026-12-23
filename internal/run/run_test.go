package run_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/run"
)

// asCommand, set in a child's environment, makes the test binary run its
// arguments as a command, as hermetic and its launcher do.
const asCommand = "TEST_AS_COMMAND"

func TestMain(m *testing.M) {
	if os.Getenv(asCommand) != "1" {
		m.Run()

		return
	}

	err := run.Command(os.Args[1:], os.Environ())
	if code, exited := run.Exited(err); exited {
		os.Exit(code)
	}

	if err != nil {
		os.Exit(125)
	}
}

// tool is the name of the file a command named tool is on this system.
func tool(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}

	return name
}

func TestLook(t *testing.T) {
	t.Parallel()

	first, second := t.TempDir(), t.TempDir()

	for file, mode := range map[string]os.FileMode{
		filepath.Join(first, tool("tool")):   0o755,
		filepath.Join(second, tool("tool")):  0o755,
		filepath.Join(second, tool("other")): 0o755,
		filepath.Join(first, "data"):         0o644,
	} {
		if err := os.WriteFile(file, nil, mode); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.Mkdir(filepath.Join(first, "directory"), 0o755); err != nil {
		t.Fatal(err)
	}

	environ := []string{"PATH=/nonexistent", "PATH=" + first + string(filepath.ListSeparator) + second}

	for name, want := range map[string]string{
		"tool":                              filepath.Join(first, tool("tool")),
		"other":                             filepath.Join(second, tool("other")),
		filepath.Join(second, tool("tool")): filepath.Join(second, tool("tool")),
	} {
		if found, err := run.Look(name, environ); found != want || err != nil {
			t.Errorf("Look(%q) = %q, %v; want %q", name, found, err, want)
		}
	}

	for _, name := range []string{"data", "directory", "missing", filepath.Join(first, "data"), filepath.Join(first, "missing")} {
		if found, err := run.Look(name, environ); !errors.Is(err, run.ErrNotFound) {
			t.Errorf("Look(%q) = %q, %v; want ErrNotFound", name, found, err)
		}
	}

	// What a name with no extension stands for is PATHEXT's to say, and the
	// environment's own.
	if runtime.GOOS == "windows" {
		wrapped := filepath.Join(second, "wrapped.cmd")
		if err := os.WriteFile(wrapped, nil, 0o755); err != nil {
			t.Fatal(err)
		}

		if found, err := run.Look("wrapped", environ); found != wrapped || err != nil {
			t.Errorf("Look(wrapped) = %q, %v; want %q", found, err, wrapped)
		}

		if found, err := run.Look("wrapped", append(environ, "PATHEXT=.exe")); !errors.Is(err, run.ErrNotFound) {
			t.Errorf("with a PATHEXT of .exe alone: Look(wrapped) = %q, %v; want ErrNotFound", found, err)
		}
	}

	// The process's own PATH has a shell; the environment given has none.
	if found, err := run.Look("sh", []string{"HOME=/"}); !errors.Is(err, run.ErrNotFound) {
		t.Errorf("with no PATH in the environment: Look(sh) = %q, %v; want ErrNotFound", found, err)
	}
}

func TestAfter(t *testing.T) {
	t.Parallel()

	before, links, after := t.TempDir(), t.TempDir(), t.TempDir()

	for _, dir := range []string{before, links, after} {
		if err := os.WriteFile(filepath.Join(dir, tool("tool")), nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// The same directory, by another name.
	linked := filepath.Join(t.TempDir(), "links")
	if err := os.Symlink(links, linked); err != nil {
		t.Fatal(err)
	}

	join := func(dirs ...string) []string {
		return []string{"PATH=" + strings.Join(dirs, string(filepath.ListSeparator))}
	}

	for name, each := range map[string]struct {
		environ []string
		want    string
	}{
		"what follows the directory":       {join(before, links, after), filepath.Join(after, tool("tool"))},
		"the directory by another name":    {join(before, linked, after), filepath.Join(after, tool("tool"))},
		"the directory twice":              {join(links, links, after), filepath.Join(after, tool("tool"))},
		"the directory not on PATH at all": {join(before, after), filepath.Join(before, tool("tool"))},
	} {
		if found, err := run.After("tool", links, each.environ); found != each.want || err != nil {
			t.Errorf("%s: After = %q, %v; want %q", name, found, err, each.want)
		}
	}

	if found, err := run.After("tool", links, join(before, links)); !errors.Is(err, run.ErrNotFound) {
		t.Errorf("nothing after the directory: After = %q, %v; want ErrNotFound", found, err)
	}
}

func TestUnder(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "opt", "bin")
	file := filepath.Join(dir, tool("gcc"))

	tests := map[string]struct {
		name string
		want string
	}{
		"the file's own name":              {"gcc", file},
		"a name the file also answers to":  {"cc", filepath.Join(dir, "cc")},
		"a name the file's only starts as": {"gc", filepath.Join(dir, "gc")},
	}

	if runtime.GOOS == "windows" {
		tests["the file's own name, with what it ends with"] = struct{ name, want string }{"gcc.exe", file}
		tests["the file's own name, in another case"] = struct{ name, want string }{"GCC", file}
	} else {
		tests["the file's own name, in another case"] = struct{ name, want string }{"GCC", filepath.Join(dir, "GCC")}
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := run.Under(file, test.name); got != test.want {
				t.Errorf("Under(%q, %q) = %q; want %q", file, test.name, got, test.want)
			}
		})
	}
}

// A name looked up in a directory is that directory's or nobody's: what the
// environment's PATH holds is not asked.
func TestInLooksInItsDirectoryAlone(t *testing.T) {
	t.Parallel()

	held, empty := t.TempDir(), t.TempDir()

	if err := os.WriteFile(filepath.Join(held, tool("tool")), nil, 0o755); err != nil {
		t.Fatal(err)
	}

	err := run.In(empty, []string{"tool"}, []string{"PATH=" + held})
	if !errors.Is(err, run.ErrNotFound) {
		t.Errorf("In a directory without the name = %v, want %v", err, run.ErrNotFound)
	}
}
