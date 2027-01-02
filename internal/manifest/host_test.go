package manifest_test

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/manifest"
)

// hosted names a host at each place a manifest writes one, each its own.
const hosted = `
schema = 1
platforms = ["darwin/arm64", "linux/amd64"]

[tools.fmt]
source = "https://tool.example/fmt/{version}/fmt_{os}_{arch}.tar.gz"
version = "v1.4.2"
unpack = "tar.gz"
provides = { fmt = "fmt" }

[tools.fmt.platform."darwin/arm64"]
source = "https://platform.example/fmt/{version}/fmt_macOS.tar.gz"

[tools.fmt.authenticity.sigstore]
bundle = "{url}.sigstore.json"
checksums = "https://evidence.example/fmt/{version}/checksums.txt"
signer = { issuer = "https://accounts.example.org", subject = "release@example.org" }

[artifacts.corpus]
source = "https://artifact.example/corpus-{version}.tar.zst"
version = "2026.10"
opt-out.authenticity = "not signed"

[opt-out.tls-classical]
"settled.example" = "it offers no hybrid key exchange"
`

// The one who approves a manifest knows a publisher by its host, as it is
// drawn. A host is held to the one form a URL carries: a name in another
// script's letters, which can draw as a known one does, is written in its xn--
// form, and nothing is written before a host, where it would draw as the host.
func TestAHostIsWrittenAsAURLCarriesIt(t *testing.T) {
	t.Parallel()

	parse(t, hosted)

	for place, where := range map[string]string{
		"tool.example":     "tools.fmt.source",
		"platform.example": "tools.fmt.platform.darwin/arm64.source",
		"evidence.example": "tools.fmt.authenticity.sigstore.checksums",
		"artifact.example": "artifacts.corpus.source",
		"settled.example":  "opt-out.tls-classical",
	} {
		for title, host := range map[string]string{
			"in its xn-- form": "xn--exmple-4nf.example",
			"with its port":    place + ":8443",
			"a literal":        "[2001:db8::1]:8443",
		} {
			if _, err := manifest.Parse([]byte(strings.Replace(hosted, place, host, 1))); err != nil {
				t.Errorf("%s, %s: Parse = %v", where, title, err)
			}
		}

		for title, host := range map[string]string{
			"in other letters": strings.Replace(place, "a", "\u0430", 1),
			"in capitals":      strings.ToUpper(place[:1]) + place[1:],
			"after a user":     "known.example@" + place,
			"after a password": "known.example:443@" + place,
			"none":             "",
			"a port alone":     ":443",
			"with a port none": place + ":",
			"every host":       "*",
			"every host under": "*." + place,
			"on an interface":  "[fe80::1%25en0]",
		} {
			_, err := manifest.Parse([]byte(strings.Replace(hosted, place, host, 1)))
			if !errors.Is(err, manifest.ErrInvalid) {
				t.Errorf("%s, %s: Parse = %v; want ErrInvalid", where, title, err)

				continue
			}

			// The refusal draws the letter as what it is, not as it looks.
			said := err.Error()
			if !strings.Contains(said, where) || !strings.Contains(said, "xn--") ||
				strings.ContainsRune(said, '\u0430') ||
				(title == "in other letters" && !strings.Contains(said, `\u0430`)) {
				t.Errorf("%s, %s: said %q", where, title, said)
			}
		}
	}
}

// A placeholder stands for no part of a host: the host approved is the one
// written.
func TestAHostHoldsNoPlaceholder(t *testing.T) {
	t.Parallel()

	for _, host := range []string{"{os}.tool.example", "tool-{version}.example", "{tag}"} {
		_, err := manifest.Parse([]byte(strings.Replace(hosted, "tool.example", host, 1)))
		if !errors.Is(err, manifest.ErrInvalid) || !strings.Contains(err.Error(), "tools.fmt.source") {
			t.Errorf("%s: Parse = %v; want ErrInvalid for tools.fmt.source", host, err)
		}
	}
}

// A file of evidence written from the tool's own address ({url}.sig) is at the
// tool's host: the one who approves the manifest reads no other. So the tool's
// address has a path, where its host ends: with none, what is written after
// {url} would be read as more of the host, or as the host itself.
func TestEvidenceMadeOfTheToolsAddressIsAtItsHost(t *testing.T) {
	t.Parallel()

	const (
		pathed = "https://tool.example/fmt/{version}/fmt_{os}_{arch}.tar.gz"
		made   = `checksums = "https://evidence.example/fmt/{version}/checksums.txt"`
	)

	for _, after := range []string{
		"@known.example/sums", ":pass@known.example/sums", ".known.example/sums", "-known.example/sums",
		":8443/sums", "known.example/sums", "%2F@known.example/sums", "\\\\@known.example/sums",
		".sig", "/../sums", "?at=known.example/sums", "#known.example/sums",
	} {
		evidence := strings.Replace(hosted, made, `checksums = "{url}`+after+`"`, 1)

		for _, bare := range []string{"https://tool.example", "https://tool.example:8443"} {
			_, err := manifest.Parse([]byte(strings.Replace(evidence, pathed, bare, 1)))
			if !errors.Is(err, manifest.ErrInvalid) || !strings.Contains(err.Error(), "tools.fmt.source") {
				t.Errorf("%s, {url}%s: Parse = %v; want ErrInvalid for tools.fmt.source", bare, after, err)
			}
		}

		// A path of one slash is enough to end the host.
		for _, source := range []string{pathed, "https://tool.example/"} {
			tool := parse(t, strings.Replace(evidence, pathed, source, 1)).Tools["fmt"]

			_, checksums := tool.Signed(platformNamed(t, "linux/amd64"))
			if at, err := url.Parse(checksums); err != nil || at.Host != "tool.example" || at.User != nil {
				t.Errorf(
					"%s, {url}%s: the checksums are at %q (%v); want them at tool.example",
					source,
					after,
					checksums,
					err,
				)
			}
		}
	}

	// Written whole, an address of evidence names a file too.
	for _, bare := range []string{"https://evidence.example", "https://evidence.example?sums"} {
		_, err := manifest.Parse(
			[]byte(strings.Replace(hosted, "https://evidence.example/fmt/{version}/checksums.txt", bare, 1)),
		)
		if !errors.Is(err, manifest.ErrInvalid) ||
			!strings.Contains(err.Error(), "tools.fmt.authenticity.sigstore.checksums") {
			t.Errorf("%s: Parse = %v; want ErrInvalid for the checksums", bare, err)
		}
	}
}
