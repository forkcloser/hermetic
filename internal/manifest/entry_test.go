package manifest_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/manifest"
)

const signedEntry = `
schema = 1
platforms = ["darwin/arm64", "linux/amd64"]

# Kept: it is not the tool's.
[tools.just]
source = "https://example.org/just-{version}-{arch}-{os}.tar.gz"
version = "1.59.0"
unpack = "tar.gz"
provides = { just = "just", "just.alias" = "just" }
names.os = { darwin = "apple-darwin" }
names.arch = { arm64 = "aarch64" }
opt-out.authenticity = "it says \"unsigned\", and why: C:\\none"
opt-out.tls-classical = "the host refuses it"

# Signed.
[tools.curl]
source = "https://github.com/acme/curl/releases/download/{tag}/curl_{version}_{os}_{arch}.tar.gz"
version = "8.23.0.5"
tag = "v{version}"
unpack = "tar.gz"
provides = { curl = "curl_{version}_{os}_{arch}/curl{exe}" }

# Whom from.
[tools.curl.authenticity.attestation]
source = { repository = "acme/curl", id = 12, owner-id = 34, ref = "refs/tags/{tag}" }
signer = { workflow = "acme/release/.github/workflows/release.yaml", runners = "any" }

[tools.curl.authenticity.sigstore]
bundle = "{url}.sigstore.json"
signer = { issuer = "https://accounts.example.org", subject = "release@example.org" }
`

func TestAnEntryWrittenIsTheEntryRead(t *testing.T) {
	t.Parallel()

	for _, written := range []string{described, signedEntry} {
		before := parse(t, written)

		for name, entry := range before.Tools {
			without, err := manifest.Remove([]byte(written), name)
			if err != nil {
				t.Fatal(err)
			}

			if _, still := parse(t, string(without)).Tools[name]; still {
				t.Fatalf("%s is still in the manifest:\n%s", name, without)
			}

			again, err := manifest.Add(without, name, entry)
			if err != nil {
				t.Fatalf("add %s: %v", name, err)
			}

			if got := parse(t, string(again)).Tools[name]; got.Decision() != entry.Decision() {
				t.Errorf("%s written and read again decides something else:\n%s", name, again)
			}

			if !bytes.HasPrefix(again, without) {
				t.Errorf("adding %s changed what the manifest held:\n%s", name, again)
			}
		}
	}
}

func TestRemoveTakesTheEntryAndNothingElse(t *testing.T) {
	t.Parallel()

	without, err := manifest.Remove([]byte(signedEntry), "curl")
	if err != nil {
		t.Fatal(err)
	}

	kept, _, _ := strings.Cut(signedEntry, "# Signed.")

	if strings.TrimRight(string(without), "\n") != strings.TrimRight(kept, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", without, kept)
	}

	if _, err := manifest.Remove([]byte(signedEntry), "query"); err == nil {
		t.Error("a tool the manifest does not have: no error")
	}
}

func TestAddRefuses(t *testing.T) {
	t.Parallel()

	entry := parse(t, signedEntry).Tools["just"]

	if _, err := manifest.Add([]byte(signedEntry), "just", entry); !errors.Is(err, manifest.ErrInvalid) {
		t.Errorf("a name the manifest has: %v", err)
	}

	if _, err := manifest.Add([]byte(signedEntry), "Not A Name", entry); !errors.Is(err, manifest.ErrInvalid) {
		t.Errorf("a name that is none: %v", err)
	}

	entry.Provides = nil

	if _, err := manifest.Add([]byte(signedEntry), "other", entry); !errors.Is(err, manifest.ErrInvalid) {
		t.Errorf("an entry that provides nothing: %v", err)
	}
}
