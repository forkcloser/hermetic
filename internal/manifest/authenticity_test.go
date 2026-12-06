package manifest_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/manifest"
)

const signed = `
schema = 1
platforms = ["darwin/arm64", "linux/amd64"]

[tools.fmt]
source = "https://example.org/fmt/{version}/fmt_{os}_{arch}.tar.gz"
version = "v1.4.2"
unpack = "tar.gz"
provides = { fmt = "fmt" }

[tools.fmt.authenticity.attestation]
source = { repository = "acme/fmt", id = 81234567, owner-id = 9876543, ref = "refs/tags/{version}" }
signer = { workflow = "acme/lane/.github/workflows/release.yaml" }

[tools.fmt.authenticity.sigstore]
bundle = "{url}.sigstore.json"
checksums = "https://example.org/fmt/{version}/checksums.txt"
signer = { issuer = "https://accounts.example.org", subject = "release@example.org" }
`

func TestParseAuthenticity(t *testing.T) {
	t.Parallel()

	fmt := parse(t, signed).Tools["fmt"]

	if got := fmt.Evidence(); len(got) != 2 || got[0] != "attestation" || got[1] != "sigstore" {
		t.Errorf("evidence: %q", got)
	}

	attested := fmt.Authenticity.Attestation
	if attested.Source.RefFor(fmt.Version) != "refs/tags/v1.4.2" || attested.Signer.Runners != manifest.RunnersHosted ||
		attested.Source.ID != 81234567 || attested.Source.OwnerID != 9876543 {
		t.Errorf("attestation: %+v", attested)
	}

	bundle, checksums := fmt.Signed(platformNamed(t, "linux/amd64"))
	if bundle != "https://example.org/fmt/v1.4.2/fmt_linux_amd64.tar.gz.sigstore.json" ||
		checksums != "https://example.org/fmt/v1.4.2/checksums.txt" {
		t.Errorf("signed: %q, %q", bundle, checksums)
	}
}

func TestParseRefusesAuthenticity(t *testing.T) {
	t.Parallel()

	for title, change := range map[string][2]string{
		"no source":                     {`source = { repository = "acme/fmt", id = 81234567, owner-id = 9876543, ref = "refs/tags/{version}" }`, ``},
		"no repository id":              {`id = 81234567, `, ``},
		"no owner id":                   {`owner-id = 9876543, `, ``},
		"a repository's URL":            {`"acme/fmt"`, `"https://github.com/acme/fmt"`},
		"a ref that is a name":          {`"refs/tags/{version}"`, `"{version}"`},
		"a placeholder the ref has not": {`"refs/tags/{version}"`, `"refs/tags/{os}"`},
		"a workflow's file alone":       {`"acme/lane/.github/workflows/release.yaml"`, `"release.yaml"`},
		"a workflow outside workflows":  {`"acme/lane/.github/workflows/release.yaml"`, `"acme/lane/release.yaml"`},
		"unknown runners":               {`release.yaml" }`, `release.yaml", runners = "mine" }`},
		"an account for an attestation": {
			`signer = { workflow = "acme/lane/.github/workflows/release.yaml" }`,
			`signer = { issuer = "https://accounts.example.org", subject = "release@example.org" }`,
		},
		"an account and a workflow":    {`subject = "release@example.org"`, `subject = "release@example.org", workflow = "acme/lane/.github/workflows/release.yaml"`},
		"an account with no subject":   {`, subject = "release@example.org"`, ``},
		"an issuer that is not https":  {`"https://accounts.example.org"`, `"accounts.example.org"`},
		"no bundle":                    {`bundle = "{url}.sigstore.json"`, ``},
		"a bundle that is not a URL":   {`"{url}.sigstore.json"`, `"fmt.sigstore.json"`},
		"a bundle over http":           {`"{url}.sigstore.json"`, `"http://example.org/fmt.sigstore.json"`},
		"checksums with a placeholder": {`{version}/checksums.txt`, `{tag}/checksums.txt`},
		"an unknown kind of evidence":  {`[tools.fmt.authenticity.sigstore]`, `[tools.fmt.authenticity.notary]`},
		"evidence, and it given up":    {`provides = { fmt = "fmt" }`, "provides = { fmt = \"fmt\" }\nopt-out.authenticity = \"why\""},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			if !strings.Contains(signed, change[0]) {
				t.Fatalf("the manifest has no %q", change[0])
			}

			_, err := manifest.Parse([]byte(strings.Replace(signed, change[0], change[1], 1)))
			if !errors.Is(err, manifest.ErrInvalid) {
				t.Fatalf("got %v, want an invalid manifest", err)
			}
		})
	}
}

func TestDecisionCoversWhomTheProjectTrusts(t *testing.T) {
	t.Parallel()

	decided := parse(t, signed).Tools["fmt"].Decision()

	for title, change := range map[string][2]string{
		"another repository id": {`id = 81234567`, `id = 81234568`},
		"another owner id":      {`owner-id = 9876543`, `owner-id = 9876544`},
		"another ref":           {`refs/tags/{version}`, `refs/heads/main`},
		"another workflow":      {`acme/lane/`, `acme/other/`},
		"other runners":         {`release.yaml" }`, `release.yaml", runners = "any" }`},
		"another subject":       {`release@example.org`, `someone@example.org`},
		"another bundle":        {`{url}.sigstore.json`, `{url}.bundle`},
		"no checksums":          {`checksums = "https://example.org/fmt/{version}/checksums.txt"`, ``},
		"one kind fewer": {
			`[tools.fmt.authenticity.sigstore]
bundle = "{url}.sigstore.json"
checksums = "https://example.org/fmt/{version}/checksums.txt"
signer = { issuer = "https://accounts.example.org", subject = "release@example.org" }`, ``,
		},
	} {
		if !strings.Contains(signed, change[0]) {
			t.Fatalf("the manifest has no %q", change[0])
		}

		if parse(t, strings.Replace(signed, change[0], change[1], 1)).Tools["fmt"].Decision() == decided {
			t.Errorf("%s decides the same", title)
		}
	}
}
