package cli_test

import (
	"crypto"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/openpgp/openpgptest"
)

// pgpSigner is a key, and what it publishes of it and signs with it.
type pgpSigner struct {
	*openpgptest.Signer

	t *testing.T
}

func newPGPSigner(t *testing.T) pgpSigner {
	t.Helper()

	signer, err := openpgptest.NewEd25519()
	if err != nil {
		t.Fatal(err)
	}

	return pgpSigner{t: t, Signer: signer}
}

func (s pgpSigner) detached(content []byte) []byte {
	s.t.Helper()

	signature, err := s.SignDetached(content, crypto.SHA512, openpgptest.Detached{Armored: true})
	if err != nil {
		s.t.Fatal(err)
	}

	return signature
}

func (s pgpSigner) clearsigned(text string) []byte {
	s.t.Helper()

	signed, err := s.Clearsign(text, crypto.SHA256)
	if err != nil {
		s.t.Fatal(err)
	}

	return signed
}

func TestLockVerifiesAnOpenPGPSignature(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	publisher, other := newPGPSigner(t), newPGPSigner(t)

	file := filepath.Base(rigged.asset)
	base := rigged.publisher.URL + "/greet/{version}/"
	checksums := "0000  another-file\n" + digest.Of([]byte(greet)).Hex() + "  " + file + "\n"
	wrong := strings.Repeat("0", 64) + "  " + file + "\n"

	for path, content := range map[string][]byte{
		rigged.asset + ".asc":                 publisher.detached([]byte(greet)),
		"/greet/v1.0.0/checksums.txt":         []byte(checksums),
		"/greet/v1.0.0/checksums.txt.asc":     publisher.detached([]byte(checksums)),
		"/greet/v1.0.0/checksums.asc":         publisher.clearsigned(checksums),
		"/greet/v1.0.0/wrong.asc":             publisher.clearsigned(wrong),
		"/greet/v1.0.0/unsigned.asc":          []byte(checksums),
		"/greet/v1.0.0/appended.asc":          append(publisher.clearsigned(wrong), []byte(checksums)...),
		"/greet/v1.0.0/publisher.asc":         publisher.PublicKeyBlock(),
		"/greet/v1.0.0/other.asc":             other.PublicKeyBlock(),
		"/greet/v1.0.0/both.asc":              openpgptest.KeyBlock(other.Signer, publisher.Signer),
		"/greet/v1.0.0/checksums-by-both.asc": clearsignedBy(t, checksums, other, publisher),
	} {
		rigged.publisher.Set(path, content)
	}

	pinned := func(block string, who pgpSigner) string {
		return "key = \"" + base + block + "\"\nfingerprint = \"" + who.Fingerprint() + "\"\n"
	}

	overChecksums := "signature = \"" + base + "checksums.txt.asc\"\nchecksums = \"" + base + "checksums.txt\"\n"
	clearsigned := "checksums = \"" + base + "checksums.asc\"\n"

	for name, lines := range map[string]string{
		"over the file":                  "signature = \"{url}.asc\"\n" + pinned("publisher.asc", publisher),
		"over a file of checksums":       overChecksums + pinned("publisher.asc", publisher),
		"clearsigned checksums":          clearsigned + pinned("publisher.asc", publisher),
		"a block of several keys":        clearsigned + pinned("both.asc", publisher),
		"a fingerprint in small letters": clearsigned + strings.ToLower(pinned("publisher.asc", publisher)),
		"checksums two keys signed":      "checksums = \"" + base + "checksums-by-both.asc\"\n" + pinned("both.asc", publisher),
	} {
		rigged.authentic(manifest.EvidenceOpenPGP, lines)
		rigged.must("lock")

		lock, err := os.ReadFile(filepath.Join(rigged.project, manifest.Directory, "hermetic.lock"))
		if err != nil {
			t.Fatal(err)
		}

		if !strings.Contains(string(lock), "evidence = [\"openpgp\"]\n") ||
			strings.Contains(string(lock), "provenance = true") {
			t.Errorf("%s: the lock does not record openpgp, and no provenance:\n%s", name, lock)
		}

		want := "greet\tv1.0.0\tgives up nothing\tvouched for by openpgp\n"
		if listed := rigged.must("list"); listed != want {
			t.Errorf("%s: list = %q; want %q", name, listed, want)
		}

		if shown := rigged.must(
			"show",
			"greet",
		); !strings.Contains(
			shown,
			"openpgp by the key "+publisher.Fingerprint(),
		) {
			t.Errorf("%s: show does not name the key:\n%s", name, shown)
		}
	}

	for name, refused := range map[string]struct{ lines, says string }{
		"another key pinned, and served": {
			"signature = \"{url}.asc\"\n" + pinned("both.asc", other),
			"is signed by " + publisher.Fingerprint() + ", not by the key pinned, " + other.Fingerprint(),
		},
		"a block without the key pinned": {
			"signature = \"{url}.asc\"\n" + pinned("other.asc", publisher),
			"holds no key with the fingerprint pinned, " + publisher.Fingerprint(),
		},
		"a signature of another file": {
			"signature = \"" + base + "checksums.txt.asc\"\n" + pinned("publisher.asc", publisher),
			"signature does not verify",
		},
		"clearsigned checksums that list another digest": {
			"checksums = \"" + base + "wrong.asc\"\n" + pinned("publisher.asc", publisher),
			"and the file is",
		},
		"checksums that are not signed": {
			"checksums = \"" + base + "unsigned.asc\"\n" + pinned("publisher.asc", publisher),
			"openpgp",
		},
		// Only the text the signature covers is read.
		"the right line after the signature": {
			"checksums = \"" + base + "appended.asc\"\n" + pinned("publisher.asc", publisher),
			"and the file is",
		},
	} {
		rigged.authentic(manifest.EvidenceOpenPGP, refused.lines)

		locked := rigged.hermetic(rigged.environ(), "lock")
		if locked.status != cli.ExitUnverified || !strings.Contains(locked.stderr, refused.says) {
			t.Errorf("%s: %+v; want exit %d, saying %q", name, locked, cli.ExitUnverified, refused.says)
		}
	}

	for name, invalid := range map[string]struct{ lines, says string }{
		"a key ID for a fingerprint": {
			"signature = \"{url}.asc\"\nkey = \"" + base + "publisher.asc\"\nfingerprint = \"632D3A06589DA6B1\"\n",
			"authenticity.openpgp.fingerprint",
		},
		"neither a signature nor checksums": {pinned("publisher.asc", publisher), "neither a signature nor checksums"},
		"no key":                            {"signature = \"{url}.asc\"\nfingerprint = \"" + publisher.Fingerprint() + "\"\n", "authenticity.openpgp.key"},
	} {
		rigged.authentic(manifest.EvidenceOpenPGP, invalid.lines)

		if locked := rigged.hermetic(rigged.environ(), "lock"); locked.status != cli.ExitFailure ||
			!strings.Contains(locked.stderr, invalid.says) {
			t.Errorf("%s: %+v; want exit %d, saying %q", name, locked, cli.ExitFailure, invalid.says)
		}
	}
}

func clearsignedBy(t *testing.T, text string, signers ...pgpSigner) []byte {
	t.Helper()

	keys := make([]*openpgptest.Signer, 0, len(signers))
	for _, signer := range signers {
		keys = append(keys, signer.Signer)
	}

	signed, err := openpgptest.ClearsignBy(text, crypto.SHA256, keys...)
	if err != nil {
		t.Fatal(err)
	}

	return signed
}
