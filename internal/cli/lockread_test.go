package cli_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/textfile"
)

// lock reads the lock the project has for what it still resolves. That lock is
// a file of the project, as its author left it: read only as a file of a
// lock's length. Anything else there stops the command, and is left as it is:
// taken for no lock, it would hold no file to the digest it had.
func TestLockReadsTheLockThereOnlyAsAFile(t *testing.T) {
	t.Parallel()

	for title, plant := range map[string]func(t *testing.T, path, honest string){
		// The device ends at once: one with no end would be read for ever.
		"a link to a device": func(t *testing.T, path, _ string) {
			t.Helper()

			if runtime.GOOS == "windows" {
				t.Skip("a link is not everyone's to make on Windows")
			}

			if err := os.Symlink(os.DevNull, path); err != nil {
				t.Fatal(err)
			}
		},
		// A lock in every way but its length, and the size it says its file
		// has: read, it would be the manifest's and be kept as it is.
		"a lock too long to be one": func(t *testing.T, path, honest string) {
			t.Helper()

			other := strings.Replace(honest, "size = ", "size = 1", 1)
			if other == honest {
				t.Fatalf("the lock says no size:\n%s", honest)
			}

			const line = "# no lock is this long\n"

			if err := os.WriteFile(path, []byte(other+strings.Repeat(line, textfile.Most/len(line))), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			rigged := newRig(t)
			path := filepath.Join(rigged.project, manifest.Directory, lockfile.File)

			rigged.must("lock")

			honest := rigged.read(path)

			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}

			plant(t, path, honest)

			planted, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}

			refused := rigged.hermetic(rigged.environ(), "lock")
			if refused.status != cli.ExitFailure || !strings.Contains(refused.stderr, "remove it") {
				t.Fatalf("lock: %+v; want exit %d, saying to remove what is there", refused, cli.ExitFailure)
			}

			if left, err := os.Lstat(path); err != nil || !os.SameFile(planted, left) || left.Size() != planted.Size() {
				t.Fatalf("what was there after it: %v, %v; want it left as it was", left, err)
			}

			// Removed, as the refusal says, the lock is written anew, a file.
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}

			rigged.must("lock")

			if written := rigged.read(path); written != honest {
				t.Errorf("the lock after it is not the one the manifest resolves to:\n%.2000s", written)
			}
		})
	}
}
