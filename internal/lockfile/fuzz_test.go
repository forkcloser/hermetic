package lockfile_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/drawn"
	"github.com/forkcloser/hermetic/internal/lockfile"
)

// locks are locks Parse reads, of every shape a lock takes: a tool and an
// artifact whole, a lock of nothing, and the lists a lock may hold empty or in
// an order Render does not keep.
func locks() [][]byte {
	one, other := digest.Of([]byte("one")).String(), digest.Of([]byte("other")).String()

	whole := []byte(`schema = 1

[tools.fmt]
version = "v1.4.2"
decision = "` + one + `"
evidence = ["attestation"]
provenance = true

[tools.fmt.platforms."linux/amd64"]
url = "https://example.org/fmt/v1.4.2/fmt_linux_amd64.tar.gz"
digest = "` + one + `"
size = 5361664
unpack = "tar.gz"
provides = { fmt = "fmt_linux_amd64/bin/fmt", "q.exe" = "bin/q" }
outside-links = ["etc/mtab"]

[artifacts.corpus]
version = "2026.10"
decision = "` + other + `"
url = "https://example.org/corpus-2026.10.tar.zst"
digest = "` + one + `"
size = 73400320
unpack = "tar.zst"
`)

	// written is a lock with a line more in its tool, in the tool's platform and
	// in its artifact.
	written := func(tool, asset, artifact string) []byte {
		return []byte(`schema = 1

[tools.fmt]
version = "v1.4.2"
decision = "` + one + `"
` + tool + `
[tools.fmt.platforms."linux/amd64"]
url = "https://example.org/fmt_linux_amd64.tar.gz"
digest = "` + one + `"
size = 5361664
unpack = "tar.gz"
provides = { fmt = "bin/fmt" }
` + asset + `
[artifacts.corpus]
version = "2026.10"
decision = "` + other + `"
` + artifact + `url = "https://example.org/corpus.tar.zst"
digest = "` + one + `"
size = 73400320
unpack = "tar.zst"
`)
	}

	return [][]byte{
		whole,
		[]byte("schema = 1\n"),
		written("evidence = []\n", "", ""),
		written("", "", "evidence = []\n"),
		written("", "outside-links = []\n", ""),
		written("", `outside-links = ["etc/mtab", "a/b"]`+"\n", ""),
	}
}

// A seed that is refused tells the fuzzer nothing of a lock: each is one.
func TestEverySeedOfALockIsALock(t *testing.T) {
	t.Parallel()

	for at, seed := range locks() {
		if _, err := lockfile.Parse(seed); err != nil {
			t.Errorf("seed %d: %v\n%s", at, err, seed)
		}
	}
}

// A lock is a file of the project, written by whoever wrote the manifest.
// Whatever it holds, Parse answers; a refusal is an invalid lock, said in a
// line a terminal draws; and what is accepted is a lock Render writes one way:
// Parse reads what it wrote, and Render writes that as the same bytes.
//
// The two locks are compared as written, never as held: Parse keeps a list
// that is empty as one, and links in the order they were written, where Render
// writes no line for a list that holds nothing and sorts the links.
func FuzzParseReadsBackWhatRenderWrites(f *testing.F) {
	for _, seed := range locks() {
		f.Add(seed)
	}

	f.Add([]byte("schema = 2\n"))
	f.Add([]byte(""))

	f.Fuzz(func(t *testing.T, content []byte) {
		lock, err := lockfile.Parse(content)
		if err != nil {
			if !errors.Is(err, lockfile.ErrInvalid) {
				t.Fatalf("a lock is refused, and not as an invalid lock: %v", err)
			}

			if said := drawn.Error(err).Error(); strings.ContainsFunc(said, func(char rune) bool {
				return char != '\n' && !drawn.Is(char)
			}) {
				t.Fatalf("a refusal holds a character that is not drawn: %q", said)
			}

			return
		}

		rendered := lock.Render()

		read, err := lockfile.Parse(rendered)
		if err != nil {
			t.Fatalf("a lock that was read is written as one that is refused: %v\n%s", err, rendered)
		}

		if again := read.Render(); !bytes.Equal(again, rendered) {
			t.Fatalf("one lock is written two ways:\n%s\nand\n%s", again, rendered)
		}

		for _, tool := range lock.Tools {
			for _, asset := range tool.Assets {
				if _, err := lockfile.FileName(asset.URL); err != nil {
					t.Fatalf("a lock that was read names a file by %q: %v", asset.URL, err)
				}
			}
		}
	})
}
