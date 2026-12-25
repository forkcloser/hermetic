package run_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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

// handedBy is the number of the process whose word this one takes: its own,
// which a command took the place of, and on Windows its parent's.
func handedBy() int {
	if runtime.GOOS == "windows" {
		return os.Getppid()
	}

	return os.Getpid()
}

// another is the number of a process that did not hand over to this one.
const another = 1

// word is what the process of a number says a name was handed over to.
func word(by int, taken bool, files ...string) string {
	written := make([][]byte, 0, len(files))
	for _, file := range files {
		written = append(written, []byte(file))
	}

	said := map[string]any{"by": by, "files": written}
	if taken {
		said["taken"] = true
	}

	value, _ := json.Marshal(said)

	return run.HandedVariable + "=" + string(value)
}

// told is an environment in which the process of a number says that a name
// was handed over to files, with a PATH.
func told(path string, by int, files ...string) []string {
	return []string{"KEPT=1", word(by, false, files...), "PATH=" + path}
}

// took is [told], said as a launcher that took it for its own word says it.
func took(path string, by int, files ...string) []string {
	return []string{"KEPT=1", word(by, true, files...), "PATH=" + path}
}

// marks is how many times an environment says what a name was handed over to.
func marks(environ []string) int {
	times := 0

	for _, entry := range environ {
		if strings.HasPrefix(entry, run.HandedVariable+"=") {
			times++
		}
	}

	return times
}

// relayed is an environment as the process it is written for reads it: what
// this process says in it is said by the one that hands over to the reader,
// which on Windows is the reader's parent and not this process.
func relayed(t *testing.T, environ []string) []string {
	t.Helper()

	var (
		said struct {
			By    int      `json:"by"`
			Files [][]byte `json:"files"`
		}
		files []string
		path  string
	)

	for _, entry := range environ {
		if value, found := strings.CutPrefix(entry, run.HandedVariable+"="); found {
			if err := json.Unmarshal([]byte(value), &said); err != nil || said.By != os.Getpid() {
				t.Fatalf("%s: %v; want it said by this process", entry, err)
			}
		}

		if value, found := strings.CutPrefix(entry, "PATH="); found {
			path = value
		}
	}

	for _, file := range said.Files {
		files = append(files, string(file))
	}

	return told(path, handedBy(), files...)
}

// twoOnPath is two directories that each hold a command named tool, the files
// and the PATH that lists them in that order.
func twoOnPath(t *testing.T) (first, second, path string) {
	t.Helper()

	first, second = filepath.Join(t.TempDir(), tool("tool")), filepath.Join(t.TempDir(), tool("tool"))

	for _, file := range []string{first, second} {
		if err := os.WriteFile(file, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	return first, second, filepath.Dir(first) + string(os.PathListSeparator) + filepath.Dir(second)
}

func TestAfterPassesOverWhatTheNameWasHandedOverTo(t *testing.T) {
	t.Parallel()

	first, second, path := twoOnPath(t)
	none := filepath.Join(t.TempDir(), "links")
	environ := []string{"KEPT=1", "PATH=" + path}

	if file, err := run.After("tool", none, environ); err != nil || file != first {
		t.Fatalf("After, nothing handed over = %q, %v; want %q", file, err, first)
	}

	// What a launcher was told, and took, is not its next command; what it
	// hands the name over to in turn is said after it.
	environ = run.Started(first, told(path, handedBy(), first))
	if file, err := run.After("tool", none, environ); err != nil || file != second || marks(environ) != 1 {
		t.Errorf("After, the first handed over = %q, %v (%v); want %q", file, err, environ, second)
	}

	environ = run.Started(second, relayed(t, run.Passing(second, environ)))
	if file, err := run.After("tool", none, environ); !errors.Is(err, run.ErrNotFound) || marks(environ) != 1 {
		t.Errorf("After, both handed over = %q, %v (%v); want ErrNotFound", file, err, environ)
	}

	if !slices.Contains(environ, "KEPT=1") {
		t.Errorf("a variable is lost: %v", environ)
	}

	// What no launcher took is no word to this process: a file another
	// process handed over, and one this process says it hands over.
	for name, environ := range map[string][]string{
		"another process handed over": told(path, another, first, second),
		"this process hands over":     run.Passing(first, []string{"PATH=" + path}),
	} {
		if file, err := run.After("tool", none, environ); err != nil || file != first {
			t.Errorf("After, files %s = %q, %v; want %q", name, file, err, first)
		}
	}
}

func TestALauncherTakesTheWordWhenTheLastFileIsItsOwn(t *testing.T) {
	t.Parallel()

	first, second, path := twoOnPath(t)
	none := filepath.Join(t.TempDir(), "links")

	type shape struct {
		environ []string
		self    string
		// kept is whether the launcher takes what it was told, and next the
		// command it then finds.
		kept bool
		next string
	}

	shapes := map[string]shape{
		"whose file is the last handed over to": {told(path, handedBy(), first), first, true, second},
		// A command that is no launcher started this one in its own place,
		// under whatever argv[0]: it was the last file, and this is another.
		"whose file is not the last, which a program is": {told(path, handedBy(), first), second, false, first},
		"whose file is an earlier one":                   {told(path, handedBy(), first, second), first, false, first},
		"that cannot say its own file":                   {told(path, handedBy(), first), "", false, first},
		// No file has the empty name, and the directory a process is in is
		// not the file it runs: neither is what such a launcher is.
		"that cannot say its own file, told of no name":     {told(path, handedBy(), first, ""), "", false, first},
		"that cannot say its own file, told of where it is": {told(path, handedBy(), first, "."), "", false, first},
		"told by a process that did not hand over":          {told(path, another, first), first, false, first},
		"told by no process":                                {told(path, -1, first), first, false, first},
		"told nothing of a file":                            {told(path, handedBy()), first, false, first},
		"told in no form of hermetic's": {
			[]string{run.HandedVariable + "=" + first, "PATH=" + path}, first, false, first,
		},
		"told nothing": {[]string{"PATH=" + path}, first, false, first},
		"told twice": {
			append(told(path, handedBy(), first), told(path, handedBy(), first)...), first, false, first,
		},
		"told what a launcher took already": {took(path, handedBy(), first), first, false, first},
	}

	// By whatever link: Windows makes one for who has the privilege to.
	if link := filepath.Join(t.TempDir(), tool("tool")); os.Symlink(first, link) == nil {
		shapes["whose file the last is a link to"] = shape{told(path, handedBy(), second, link), first, true, first}
		shapes["whose file is a link to the last"] = shape{told(path, handedBy(), first), link, true, second}
	}

	for name, written := range shapes {
		started := run.Started(written.self, written.environ)

		times := 0
		if written.kept {
			times = 1
		}

		if file, err := run.After(
			"tool",
			none,
			started,
		); err != nil || file != written.next ||
			marks(started) != times {
			t.Errorf(
				"a launcher %s: the next command is %q, %v, and it says %d times what it was told (%v); want %q, %d",
				name,
				file,
				err,
				marks(started),
				started,
				written.next,
				times,
			)
		}
	}
}

// A path is bytes, and the word says them as they are: one that is no text is
// still the launcher's own file.
func TestTheWordHoldsAPathThatIsNoText(t *testing.T) {
	t.Parallel()

	file := filepath.Join(string(filepath.Separator)+"links\xff\xfe", tool("tool"))

	passed := relayed(t, run.Passing(file, []string{"PATH=" + filepath.Dir(file)}))
	if started := run.Started(file, passed); marks(started) != 1 {
		t.Errorf("a launcher whose file is %q, the last handed over to, dropped the word: %v", file, passed)
	}
}

func TestHermeticTakesTheWordOfTheLauncherThatAsked(t *testing.T) {
	t.Parallel()

	first, second, path := twoOnPath(t)
	none := filepath.Join(t.TempDir(), "links")

	// The launcher took what it was told, and asks: on Windows this process
	// is not its child, and its word is written as the parent's.
	taken := run.Started(first, told(path, handedBy(), first))
	if runtime.GOOS == "windows" {
		taken = took(path, handedBy(), first)
	}

	asked := run.Asked(taken)
	if file, err := run.After("tool", none, asked); err != nil || file != second || marks(asked) != 1 {
		t.Errorf("asked by a launcher told of the first file: the next command is %q, %v (%v); want %q",
			file, err, asked, second)
	}

	// A launcher that knows nothing of the word passes it on as it was
	// written, for the launcher and not for hermetic; and no launcher asked.
	for name, environ := range map[string][]string{
		"a launcher that took nothing": told(path, handedBy(), first),
		"no launcher":                  took(path, another, first),
		"no process":                   took(path, 0, first),
	} {
		asked = run.Asked(environ)
		if file, err := run.After("tool", none, asked); err != nil || file != first || marks(asked) != 0 {
			t.Errorf("asked by %s: the next command is %q, %v (%v); want %q", name, file, err, asked, first)
		}
	}
}
