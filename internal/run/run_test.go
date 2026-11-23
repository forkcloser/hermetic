package run_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/forkcloser/hermetic/internal/run"
)

func TestLook(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("the fixtures are files with an executable bit")
	}

	first, second := t.TempDir(), t.TempDir()

	for file, mode := range map[string]os.FileMode{
		filepath.Join(first, "tool"):   0o755,
		filepath.Join(second, "tool"):  0o755,
		filepath.Join(second, "other"): 0o755,
		filepath.Join(first, "data"):   0o644,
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
		"tool":                        filepath.Join(first, "tool"),
		"other":                       filepath.Join(second, "other"),
		filepath.Join(second, "tool"): filepath.Join(second, "tool"),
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

	// The process's own PATH has a shell; the environment given has none.
	if found, err := run.Look("sh", []string{"HOME=/"}); !errors.Is(err, run.ErrNotFound) {
		t.Errorf("with no PATH in the environment: Look(sh) = %q, %v; want ErrNotFound", found, err)
	}
}
