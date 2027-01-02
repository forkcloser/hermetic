package index_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/forkcloser/hermetic/internal/index"
	"github.com/forkcloser/hermetic/internal/seal"
)

func TestAnEntryIsFreshWhileItsFilesAreAsTheyWere(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	tools := filepath.Join(dir, "tools")
	manifest, absent := filepath.Join(dir, "manifest"), filepath.Join(dir, "absent")
	program, lacking := filepath.Join(dir, "program"), filepath.Join(dir, "lacking")

	if err := errors.Join(
		os.Mkdir(tools, 0o755),
		os.WriteFile(filepath.Join(tools, "fmt"), []byte("x"), 0o755),
		os.WriteFile(manifest, []byte("one"), 0o600),
		os.WriteFile(program, []byte("run"), 0o700),
	); err != nil {
		t.Fatal(err)
	}

	entry := index.Entry{
		Inputs: []index.Input{
			index.Content(manifest), index.Content(absent), index.Look(program), index.Look(lacking),
		},
		Rules: seal.Rules{Tools: tools},
		Name:  "fmt",
	}

	path, err := index.Path(dir, "/repository", "/checkout", "fmt")
	if err != nil {
		t.Fatal(err)
	}

	content, err := entry.Encode()
	if err != nil {
		t.Fatal(err)
	}

	if err = errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, content, 0o600)); err != nil {
		t.Fatal(err)
	}

	read, err := index.Read(path)
	if err != nil {
		t.Fatal(err)
	}

	if !read.Fresh("fmt") {
		t.Error("an entry whose files did not change is not fresh")
	}

	if !read.Fresh("FMT") {
		t.Error("an entry is not fresh for its name called in another case")
	}

	// What a volume hands back for a name may be the entry of another, which
	// the volume takes for the same by a rule of its own.
	for _, other := range []string{"other", "fm\u0131", ""} {
		if read.Fresh(other) {
			t.Errorf("an entry of fmt is fresh for %q", other)
		}
	}

	held := read
	held.Name = "other"

	if held.Fresh("other") {
		t.Error("an entry is fresh for a name its tools do not hold")
	}

	through := index.Entry{Inputs: read.Inputs, Through: true, Name: "other"}
	if !through.Fresh("other") {
		t.Error("an entry that stands aside needs no tool")
	}

	if through.Fresh("fmt") {
		t.Error("an entry that stands aside for a name is fresh for another")
	}

	written, err := os.Stat(manifest)
	if err != nil {
		t.Fatal(err)
	}

	// A file hermetic decides from, written again with what it held: another
	// time, and nothing else to decide.
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(manifest, later, later); err != nil {
		t.Fatal(err)
	}

	if !read.Fresh("fmt") {
		t.Error("an entry is not fresh after a file it was computed from was written with what it held")
	}

	// And with something else as long, by what gives it the time it had.
	if err := errors.Join(
		os.WriteFile(manifest, []byte("two"), 0o600),
		os.Chtimes(manifest, written.ModTime(), written.ModTime()),
	); err != nil {
		t.Fatal(err)
	}

	if now, err := os.Stat(manifest); err != nil || now.Size() != written.Size() ||
		!now.ModTime().Equal(written.ModTime()) || now.Mode() != written.Mode() {
		t.Fatalf("the file does not look as it did: %v, %v", now, err)
	}

	if read.Fresh("fmt") {
		t.Error(
			"an entry is fresh after a file it was computed from was given another content, as long, at the same time",
		)
	}

	// Each file of the entry, changed alone, ends it.
	for title, change := range map[string]func() error{
		"a file that was absent appeared":     func() error { return os.WriteFile(absent, nil, 0o600) },
		"a program of the host changed":       func() error { return os.Chtimes(program, later, later) },
		"a program the host lacked appeared":  func() error { return os.WriteFile(lacking, nil, 0o700) },
		"a file it was computed from is gone": func() error { return os.Remove(manifest) },
		"a file it was computed from is a directory": func() error {
			return errors.Join(os.Remove(manifest), os.Mkdir(manifest, 0o700))
		},
	} {
		if err := errors.Join(
			os.RemoveAll(manifest), os.RemoveAll(absent), os.RemoveAll(lacking), os.RemoveAll(program),
			os.WriteFile(manifest, []byte("one"), 0o600),
			os.WriteFile(program, []byte("run"), 0o700),
		); err != nil {
			t.Fatal(err)
		}

		fresh := read
		fresh.Inputs = []index.Input{
			index.Content(manifest), index.Content(absent), index.Look(program), index.Look(lacking),
		}

		if !fresh.Fresh("fmt") {
			t.Fatalf("%s: the entry is not fresh before it", title)
		}

		if err := change(); err != nil {
			t.Fatal(err)
		}

		if fresh.Fresh("fmt") {
			t.Errorf("an entry is fresh after %s", title)
		}
	}

	// A file that is there and cannot be read says nothing of what it holds:
	// an entry computed with one is never fresh, the file unchanged.
	if err := errors.Join(os.RemoveAll(manifest), os.Mkdir(manifest, 0o700)); err != nil {
		t.Fatal(err)
	}

	unread := read
	unread.Inputs = []index.Input{index.Content(manifest)}

	if unread.Fresh("fmt") {
		t.Error("an entry is fresh with a file that could not be read")
	}
}

func TestWhatIsNotAnEntryIsNotRead(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	for name, content := range map[string]string{
		"another version": `{"version": 2, "inputs": [], "rules": {}}`,
		"not an entry":    `tools`,
	} {
		path := filepath.Join(dir, "entry")

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		if _, err := index.Read(path); !errors.Is(err, index.ErrUnusable) {
			t.Errorf("%s: %v; want unusable", name, err)
		}
	}

	if _, err := index.Read(filepath.Join(dir, "missing")); !errors.Is(err, index.ErrUnusable) {
		t.Errorf("a missing entry: %v; want unusable", err)
	}

	for _, name := range []string{"", ".", "..", "a/b"} {
		if _, err := index.Path(dir, "/r", "/c", name); !errors.Is(err, index.ErrUnusable) {
			t.Errorf("the entry of %q: %v; want unusable", name, err)
		}
	}
}

func TestANameIsCalledInAnyCase(t *testing.T) {
	t.Parallel()

	names := []string{"Rscript", "awk", "python3.12"}

	for called, want := range map[string]struct {
		name  string
		known bool
	}{
		"awk":        {"awk", true},
		"Rscript":    {"Rscript", true},
		"rscript":    {"Rscript", true},
		"RSCRIPT":    {"Rscript", true},
		"AWK":        {"awk", true},
		"Python3.12": {"python3.12", true},
		"awk.exe":    {"", false},
		"sed":        {"", false},
		"":           {"", false},
	} {
		name, known := index.Called(slices.Values(names), called)
		if known != want.known || (known && name != want.name) {
			t.Errorf("Called(%q) = %q, %v; want %q, %v", called, name, known, want.name, want.known)
		}
	}
}
