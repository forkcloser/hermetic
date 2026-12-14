package cli_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forkcloser/go-integrity/minisign/minisigntest"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
)

// minisigned writes the manifest of the rig's tool with a minisign signature
// named: lines is the body of its authenticity.minisign table.
func (r rig) minisigned(lines string) {
	r.t.Helper()
	r.authentic(manifest.EvidenceMinisign, lines)
}

// authentic writes the manifest of the rig's tool with one kind of evidence
// named: lines is the body of its authenticity table of that kind.
func (r rig) authentic(kind, lines string) {
	r.t.Helper()

	host, err := platform.Host()
	if err != nil {
		r.t.Fatal(err)
	}

	content := `schema = 1
cooldown = { default = "0" }
platforms = ["` + host.String() + `"]

[tools.greet]
source = "` + r.publisher.URL + `/greet/{version}/greet-{os}-{arch}{exe}"
version = "v1.0.0"
unpack = "none"
provides = { greet = "greet-{os}-{arch}{exe}" }

[tools.greet.authenticity.` + kind + `]
` + lines

	if err := errors.Join(
		os.MkdirAll(filepath.Join(r.project, manifest.Directory), 0o755),
		os.WriteFile(filepath.Join(r.project, manifest.Directory, manifest.File), []byte(content), 0o644),
	); err != nil {
		r.t.Fatal(err)
	}
}

func TestLockVerifiesAMinisignSignature(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	publisher, other := minisigntest.New(t), minisigntest.New(t)

	file := filepath.Base(rigged.asset)
	checksums := []byte(digest.Of(greeting(t)).Hex() + "  " + file + "\n")

	rigged.publisher.Set(rigged.asset+".minisig", publisher.Sign(greeting(t)))
	rigged.publisher.Set("/greet/v1.0.0/checksums.txt", checksums)
	rigged.publisher.Set("/greet/v1.0.0/checksums.txt.minisig", publisher.Sign(checksums))
	rigged.publisher.Set("/greet/v1.0.0/wrong.txt", []byte(strings.Repeat("0", 64)+"  "+file+"\n"))
	rigged.publisher.Set(
		"/greet/v1.0.0/wrong.txt.minisig",
		publisher.Sign([]byte(strings.Repeat("0", 64)+"  "+file+"\n")),
	)

	overChecksums := `signature = "` + rigged.publisher.URL + `/greet/{version}/checksums.txt.minisig"
checksums = "` + rigged.publisher.URL + `/greet/{version}/checksums.txt"
`

	for name, lines := range map[string]string{
		"over the file":            "signature = \"{url}.minisig\"\nkey = \"" + publisher.Key() + "\"\n",
		"over a file of checksums": overChecksums + "key = \"" + publisher.Key() + "\"\n",
	} {
		rigged.minisigned(lines)
		rigged.must("lock")

		lock, err := os.ReadFile(filepath.Join(rigged.project, manifest.Directory, "hermetic.lock"))
		if err != nil {
			t.Fatal(err)
		}

		if !strings.Contains(string(lock), "evidence = [\"minisign\"]\n") ||
			strings.Contains(string(lock), "provenance = true") {
			t.Errorf("%s: the lock does not record minisign, and no provenance:\n%s", name, lock)
		}

		want := "greet\tv1.0.0\tgives up nothing\tvouched for by minisign\n"
		if listed := rigged.must("list"); listed != want {
			t.Errorf("%s: list = %q; want %q", name, listed, want)
		}

		if shown := rigged.must("show", "greet"); !strings.Contains(shown, "minisign by the key "+publisher.Key()) {
			t.Errorf("%s: show does not name the key:\n%s", name, shown)
		}
	}

	wrong := strings.ReplaceAll(overChecksums, "checksums.txt", "wrong.txt")

	for name, refused := range map[string]struct{ lines, says string }{
		"another key": {
			"signature = \"{url}.minisig\"\nkey = \"" + other.Key() + "\"\n",
			"not the key's signature of this file",
		},
		"a signature of another file": {
			"signature = \"" + rigged.publisher.URL + "/greet/{version}/checksums.txt.minisig\"\nkey = \"" + publisher.Key() + "\"\n",
			"not the key's signature of this file",
		},
		"checksums that list another digest": {wrong + "key = \"" + publisher.Key() + "\"\n", "and the file is"},
	} {
		rigged.minisigned(refused.lines)

		locked := rigged.hermetic(rigged.environ(), "lock")
		if locked.status != cli.ExitUnverified || !strings.Contains(locked.stderr, refused.says) {
			t.Errorf("%s: %+v; want exit %d, saying %q", name, locked, cli.ExitUnverified, refused.says)
		}
	}

	rigged.minisigned("signature = \"{url}.minisig\"\nkey = \"not a key\"\n")

	if invalid := rigged.hermetic(rigged.environ(), "lock"); invalid.status != cli.ExitFailure ||
		!strings.Contains(invalid.stderr, "authenticity.minisign.key") {
		t.Errorf("a key that is not one: %+v", invalid)
	}
}
