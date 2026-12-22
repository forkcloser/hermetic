package index_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/forkcloser/hermetic/internal/index"
	"github.com/forkcloser/hermetic/internal/seal"
)

func TestAnEntryIsFreshWhileItsFilesLookAsTheyDid(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	tools := filepath.Join(dir, "tools")
	manifest, absent := filepath.Join(dir, "manifest"), filepath.Join(dir, "absent")

	if err := errors.Join(
		os.Mkdir(tools, 0o755),
		os.WriteFile(filepath.Join(tools, "fmt"), []byte("x"), 0o755),
		os.WriteFile(manifest, []byte("one"), 0o600),
	); err != nil {
		t.Fatal(err)
	}

	entry := index.Entry{
		Inputs: []index.Input{index.Look(manifest), index.Look(absent)},
		Rules:  seal.Rules{Tools: tools},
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

	if read.Fresh("other") {
		t.Error("an entry is fresh for a name its tools do not hold")
	}

	through := index.Entry{Inputs: read.Inputs, Through: true}
	if !through.Fresh("other") {
		t.Error("an entry that stands aside needs no tool")
	}

	// Same size, another time: the content may be another.
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(manifest, later, later); err != nil {
		t.Fatal(err)
	}

	if read.Fresh("fmt") {
		t.Error("an entry is fresh after a file it was computed from was written")
	}

	read.Inputs[0] = index.Look(manifest)

	if err := os.WriteFile(absent, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if read.Fresh("fmt") {
		t.Error("an entry is fresh after a file that was absent appeared")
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
