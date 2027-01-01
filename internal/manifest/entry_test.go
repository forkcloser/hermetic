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

// Every kind of evidence, and every table an entry may have, as add writes them.
const everyKind = `schema = 1
platforms = ["darwin/arm64", "linux/amd64", "windows/amd64"]

[tools.pager]
source = "https://example.org/pager/{tag}/pager-{version}-{os}-{arch}.{ext}"
version = "3.1.0"
tag = "v{version}"
ext = { default = "tar.gz", windows = "zip" }
exclude = { "darwin/arm64" = "it has no build there" }
provides = { pager = "pager{exe}" }
names.os = { windows = "win" }
names.arch = { amd64 = "x86_64" }

[tools.pager.authenticity.minisign]
signature = "{url}.minisig"
key = "RWSGOq2NVecA2UPNdBUZykf1CCb147pkmdtYxgb3Ti+JO/wCYvhbAb/U"

[tools.pager.authenticity.openpgp]
signature = "{url}.asc"
key = "https://example.org/keys.asc"
fingerprint = "B8868C80BA62A1FFFAF5FDA9632D3A06589DA6B1"

[tools.pager.authenticity.cms]
signature = "{url}.p7s"
organization = "Acme, Inc."
common-name = "Acme Releases"
root = "https://example.org/root.pem"
fingerprint = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
timestamp = { fingerprint = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210" }

[tools.pager.platform."windows/amd64"]
unpack = "zip"
provides = { pager = "bin/pager.exe" }
opt-out.emulation = "its helper is a program of .NET"

[tools.tagged]
source = "https://github.com/acme/tagged/releases/download/{tag}/tagged_{os}_{arch}.tar.gz"
version = "2.0.0"
tag = "v{version}"
unpack = "tar.gz"
provides = { tagged = "tagged" }

[tools.tagged.authenticity.release]
repository = "acme/tagged"
id = 12
owner-id = 34

# The artifacts come after the tools, and stay there.
[artifacts.corpus]
source = "https://example.org/corpus/corpus-{version}.tar.gz"
version = "2026.10"
opt-out.authenticity = "not signed"
`

func TestAddWritesAnEntryAfterTheToolsAsItIsWritten(t *testing.T) {
	t.Parallel()

	before := parse(t, everyKind)

	// The last tool: taken out and written again, the manifest is what it was.
	without, err := manifest.Remove([]byte(everyKind), "tagged")
	if err != nil {
		t.Fatal(err)
	}

	again, err := manifest.Add(without, "tagged", before.Tools["tagged"])
	if err != nil {
		t.Fatal(err)
	}

	if string(again) != everyKind {
		t.Errorf("got:\n%s\nwant:\n%s", again, everyKind)
	}

	// Every table of an entry, in the words it was written in.
	without, err = manifest.Remove([]byte(everyKind), "pager")
	if err != nil {
		t.Fatal(err)
	}

	again, err = manifest.Add(without, "pager", before.Tools["pager"])
	if err != nil {
		t.Fatal(err)
	}

	entry, _, _ := strings.Cut(strings.SplitAfterN(everyKind, "\n\n", 2)[1], "[tools.tagged]")
	if !strings.Contains(string(again), "\n\n"+entry) {
		t.Errorf("got:\n%s\nwant, in it:\n%s", again, entry)
	}

	_, artifacts, _ := strings.Cut(everyKind, "# The artifacts")
	if !strings.HasSuffix(string(again), "# The artifacts"+artifacts) {
		t.Errorf("the artifacts are not last:\n%s", again)
	}
}

func TestAnEntryWrittenIsTheEntryRead(t *testing.T) {
	t.Parallel()

	for _, written := range []string{described, signedEntry, everyKind} {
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

			if !inserted(again, without) {
				t.Errorf("adding %s changed what the manifest held:\n%s", name, again)
			}
		}
	}
}

// inserted is whether a text is another with something written at one place of
// it, and nothing else changed.
func inserted(after, before []byte) bool {
	head := 0
	for head < len(before) && head < len(after) && before[head] == after[head] {
		head++
	}

	return bytes.HasSuffix(after[head:], before[head:])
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
