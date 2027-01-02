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

// A snapshot gives for a path what its first read of it gave, content or
// failure, whatever the file has become; with no snapshot a file is read each
// time.
func TestASnapshotReadsEachFileOnce(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	written, absent := filepath.Join(dir, "written"), filepath.Join(dir, "absent")

	write := func(path, content string) {
		t.Helper()

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write(written, "first\n")

	var (
		once textfile.Snapshot
		none *textfile.Snapshot
	)

	first, err := once.Read(written)
	if err != nil || string(first) != "first\n" {
		t.Fatalf("the first read: %q, %v", first, err)
	}

	if _, err := once.Read(absent); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a file that is not there: %v", err)
	}

	// The content is the caller's: what it writes there is not read again.
	first[0] = 'F'

	write(written, "second\n")
	write(absent, "there now\n")

	if again, err := once.Read(written); err != nil || string(again) != "first\n" {
		t.Errorf("the file, rewritten: %q, %v; want what the first read gave", again, err)
	}

	if again, err := once.Read(absent); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the file that was not there, written since: %q, %v; want it absent still", again, err)
	}

	for path, want := range map[string]string{written: "second\n", absent: "there now\n"} {
		if now, err := none.Read(path); err != nil || string(now) != want {
			t.Errorf("with no snapshot, %s: %q, %v; want %q", filepath.Base(path), now, err, want)
		}
	}
}
