//go:build unix

package textfile_test

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/forkcloser/hermetic/internal/textfile"
)

// A pipe is opened only once somebody writes to it: a Read that opened what it
// was given before it looked at it would wait there, for as long as the author
// of the tree likes.
func TestReadOpensNoPipe(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	pipe, link := filepath.Join(dir, "pipe"), filepath.Join(dir, "link")

	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(pipe, link); err != nil {
		t.Fatal(err)
	}

	for _, planted := range []struct{ title, path string }{{"a pipe", pipe}, {"a link to a pipe", link}} {
		answered := make(chan error, 1)

		go func() {
			_, err := textfile.Read(planted.path)
			answered <- err
		}()

		select {
		case err := <-answered:
			if !errors.Is(err, textfile.ErrNotFile) {
				t.Errorf("%s: %v; want ErrNotFile", planted.title, err)
			}
		case <-time.After(10 * time.Second):
			// A writer lets the open that waits go, and so the test end.
			if writer, err := os.OpenFile(pipe, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
				_ = writer.Close()
			}

			t.Fatalf("%s: Read waits for somebody to write to it", planted.title)
		}
	}
}
