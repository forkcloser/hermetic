package cli_test

import (
	"crypto/x509/pkix"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/cms"
	"github.com/forkcloser/hermetic/internal/cms/cmstest"
	"github.com/forkcloser/hermetic/internal/manifest"
)

func cmsChain(t *testing.T, organization string) *cmstest.Chain {
	t.Helper()

	made, err := cmstest.NewChain(cmstest.Options{
		Subject: pkix.Name{Organization: []string{organization}, CommonName: "Greet Release"},
	})
	if err != nil {
		t.Fatal(err)
	}

	return made
}

func cmsSign(t *testing.T, made *cmstest.Chain, content string, opts cmstest.SignOptions) []byte {
	t.Helper()

	signature, err := made.Sign([]byte(content), opts)
	if err != nil {
		t.Fatal(err)
	}

	return signature
}

func TestLockVerifiesACMSSignature(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	publisher, other := cmsChain(t, "Greet"), cmsChain(t, "Greet")
	base := rigged.publisher.URL + "/greet/{version}/"

	for path, content := range map[string][]byte{
		rigged.asset + ".sig":          cmsSign(t, publisher, greet, cmstest.SignOptions{}),
		"/greet/v1.0.0/alone.sig":      cmsSign(t, publisher, greet, cmstest.SignOptions{NoAttributes: true}),
		"/greet/v1.0.0/rootless.sig":   cmsSign(t, publisher, greet, cmstest.SignOptions{OmitRoot: true}),
		"/greet/v1.0.0/other-file.sig": cmsSign(t, publisher, "another file", cmstest.SignOptions{}),
		"/greet/v1.0.0/other.sig":      cmsSign(t, other, greet, cmstest.SignOptions{}),
		"/greet/v1.0.0/root.cer":       publisher.Root.Raw,
		"/greet/v1.0.0/other.cer":      other.Root.Raw,
	} {
		rigged.publisher.Set(path, content)
	}

	entry := func(signature, organization, root string, pinned *cmstest.Chain) string {
		lines := "signature = \"" + signature + "\"\norganization = \"" + organization +
			"\"\ncommon-name = \"Greet Release\"\nfingerprint = \"" + cms.Fingerprint(pinned.Root) + "\"\n"
		if root != "" {
			lines += "root = \"" + base + root + "\"\n"
		}

		return lines
	}

	for name, lines := range map[string]string{
		"a root the signature carries":   entry("{url}.sig", "Greet", "", publisher),
		"a signature of the file itself": entry(base+"alone.sig", "Greet", "", publisher),
		"a root served beside it":        entry(base+"rootless.sig", "Greet", "root.cer", publisher),
		"a fingerprint in capitals": strings.Replace(entry("{url}.sig", "Greet", "", publisher),
			cms.Fingerprint(publisher.Root), strings.ToUpper(cms.Fingerprint(publisher.Root)), 1),
	} {
		rigged.authentic(manifest.EvidenceCMS, lines)
		rigged.must("lock")

		lock, err := os.ReadFile(filepath.Join(rigged.project, manifest.Directory, "hermetic.lock"))
		if err != nil {
			t.Fatal(err)
		}

		if !strings.Contains(string(lock), "evidence = [\"cms\"]\n") ||
			strings.Contains(string(lock), "provenance = true") {
			t.Errorf("%s: the lock does not record cms, and no provenance:\n%s", name, lock)
		}

		want := "cms by the certificate of Greet Release (Greet), under the root " + cms.Fingerprint(publisher.Root)
		if shown := rigged.must("show", "greet"); !strings.Contains(shown, want) {
			t.Errorf("%s: show does not name the signer and the root:\n%s", name, shown)
		}
	}

	for name, refused := range map[string]struct{ lines, says string }{
		"another organization": {entry("{url}.sig", "Greeter", "", publisher), `is signed by the certificate of "Greet Release" ("Greet"), not of "Greet Release" ("Greeter")`},
		"a signature of another file": {
			entry(base+"other-file.sig", "Greet", "", publisher), "the signed message digest is not the content's",
		},
		"the same subject under another root": {
			entry(base+"other.sig", "Greet", "", publisher), "does not chain to the pinned root",
		},
		"no root carried, none served": {
			entry(base+"rootless.sig", "Greet", "", publisher), "does not chain to the pinned root",
		},
		"another root served": {
			entry(base+"rootless.sig", "Greet", "other.cer", publisher), "does not chain to the pinned root",
		},
	} {
		rigged.authentic(manifest.EvidenceCMS, refused.lines)

		locked := rigged.hermetic(rigged.environ(), "lock")
		if locked.status != cli.ExitUnverified || !strings.Contains(locked.stderr, refused.says) {
			t.Errorf("%s: %+v; want exit %d, saying %q", name, locked, cli.ExitUnverified, refused.says)
		}
	}

	// A certificate is held to the day the file is locked.
	rigged.authentic(manifest.EvidenceCMS, entry("{url}.sig", "Greet", "", publisher))
	rigged.now = func() time.Time { return time.Now().AddDate(2, 0, 0) }

	if err := os.Remove(filepath.Join(rigged.project, manifest.Directory, "hermetic.lock")); err != nil {
		t.Fatal(err)
	}

	if late := rigged.hermetic(rigged.environ(), "lock"); late.status != cli.ExitUnverified ||
		!strings.Contains(late.stderr, "does not chain to the pinned root") {
		t.Errorf("a certificate that has expired: %+v", late)
	}

	rigged.now = nil

	for name, invalid := range map[string]struct{ lines, says string }{
		"no organization": {
			"signature = \"{url}.sig\"\ncommon-name = \"Greet Release\"\nfingerprint = \"" + cms.Fingerprint(publisher.Root) + "\"\n",
			"organization and common-name",
		},
		"a fingerprint that is not a SHA-256": {
			"signature = \"{url}.sig\"\norganization = \"Greet\"\ncommon-name = \"Greet Release\"\nfingerprint = \"abcd\"\n",
			"authenticity.cms.fingerprint",
		},
	} {
		rigged.authentic(manifest.EvidenceCMS, invalid.lines)

		if locked := rigged.hermetic(rigged.environ(), "lock"); locked.status != cli.ExitFailure ||
			!strings.Contains(locked.stderr, invalid.says) {
			t.Errorf("%s: %+v; want exit %d, saying %q", name, locked, cli.ExitFailure, invalid.says)
		}
	}
}

func TestLockHoldsACMSSignatureToTheTimeAnAuthorityDatedIt(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	publisher := cmsChain(t, "Greet")

	authority, err := cmstest.NewChain(cmstest.Options{Timestamping: true})
	if err != nil {
		t.Fatal(err)
	}

	dated := func(signature []byte) ([]byte, error) {
		return authority.Stamp(signature, cmstest.StampOptions{At: time.Now().Add(-time.Minute)})
	}

	rigged.publisher.Set(rigged.asset+".sig", cmsSign(t, publisher, greet, cmstest.SignOptions{Stamp: dated}))
	rigged.publisher.Set("/greet/v1.0.0/undated.sig", cmsSign(t, publisher, greet, cmstest.SignOptions{}))

	entry := func(signature string, pinned *cmstest.Chain) string {
		return "signature = \"" + signature + "\"\norganization = \"Greet\"\ncommon-name = \"Greet Release\"\n" +
			"fingerprint = \"" + cms.Fingerprint(publisher.Root) + "\"\n" +
			"timestamp = { fingerprint = \"" + cms.Fingerprint(pinned.Root) + "\" }\n"
	}

	// Two years on, the publisher's certificate has expired: what it signed
	// while it was valid still locks.
	rigged.now = func() time.Time { return time.Now().AddDate(2, 0, 0) }

	rigged.authentic(manifest.EvidenceCMS, entry("{url}.sig", authority))
	rigged.must("lock")

	want := "cms by the certificate of Greet Release (Greet), under the root " + cms.Fingerprint(publisher.Root) +
		", dated by an authority under the root " + cms.Fingerprint(authority.Root)
	if shown := rigged.must("show", "greet"); !strings.Contains(shown, want) {
		t.Errorf("show does not name the authority:\n%s", shown)
	}

	for name, refused := range map[string]struct{ lines, says string }{
		"a signature nobody dated": {
			entry(rigged.publisher.URL+"/greet/{version}/undated.sig", authority), "the signature carries none",
		},
		"an authority that is not the one pinned": {
			entry("{url}.sig", publisher), "no timestamp of the signature holds",
		},
	} {
		rigged.authentic(manifest.EvidenceCMS, refused.lines)

		locked := rigged.hermetic(rigged.environ(), "lock")
		if locked.status != cli.ExitUnverified || !strings.Contains(locked.stderr, refused.says) {
			t.Errorf("%s: %+v; want exit %d, saying %q", name, locked, cli.ExitUnverified, refused.says)
		}
	}

	rigged.authentic(manifest.EvidenceCMS, strings.Replace(
		entry("{url}.sig", authority), cms.Fingerprint(authority.Root), "abcd", 1,
	))

	if invalid := rigged.hermetic(rigged.environ(), "lock"); invalid.status != cli.ExitFailure ||
		!strings.Contains(invalid.stderr, "timestamp.fingerprint") {
		t.Errorf("a fingerprint that is not a SHA-256: %+v", invalid)
	}
}
