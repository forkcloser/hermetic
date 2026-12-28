package textfile_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/forkcloser/hermetic/internal/textfile"
)

// sized makes a file of a length, without writing it.
func sized(t *testing.T, path string, length int64) {
	t.Helper()

	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}

	if err := errors.Join(file.Truncate(length), file.Close()); err != nil {
		t.Fatal(err)
	}
}

func TestRead(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	written := filepath.Join(dir, "written")

	if err := os.WriteFile(written, []byte("content\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if content, err := textfile.Read(written); err != nil || string(content) != "content\n" {
		t.Errorf("a file: %q, %v", content, err)
	}

	if _, err := textfile.Read(filepath.Join(dir, "absent")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("no file: %v; want fs.ErrNotExist", err)
	}

	if _, err := textfile.Read(dir); !errors.Is(err, textfile.ErrNotFile) {
		t.Errorf("a directory: %v; want ErrNotFile", err)
	}

	longest := filepath.Join(dir, "longest")
	sized(t, longest, textfile.Most)

	if content, err := textfile.Read(longest); err != nil || len(content) != textfile.Most {
		t.Errorf("a file of the longest length: %d bytes, %v", len(content), err)
	}

	longer := filepath.Join(dir, "longer")
	sized(t, longer, textfile.Most+1)

	if _, err := textfile.Read(longer); !errors.Is(err, textfile.ErrTooLong) {
		t.Errorf("a file one byte longer: %v; want ErrTooLong", err)
	}
}

func TestReadFollowsALinkToAFileAndToNothingElse(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("a link is not everyone's to make on Windows")
	}

	dir := t.TempDir()

	if err := os.WriteFile(filepath.Join(dir, "written"), []byte("content\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// A device that ends at once: read as the file it is not, it would be an
	// empty file, where one with no end would be read for ever.
	for name, target := range map[string]string{"file": "written", "device": os.DevNull, "directory": dir} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}

	if content, err := textfile.Read(filepath.Join(dir, "file")); err != nil || string(content) != "content\n" {
		t.Errorf("a link to a file: %q, %v", content, err)
	}

	for _, name := range []string{"device", "directory"} {
		if _, err := textfile.Read(filepath.Join(dir, name)); !errors.Is(err, textfile.ErrNotFile) {
			t.Errorf("a link to a %s: %v; want ErrNotFile", name, err)
		}
	}
}
