package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.farcloser.world/trust/cms/cmstest"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/manifest"
)

func TestLockVerifiesACMSSignature(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	publisher, other := cmstest.New(t, "Greet Release", "Greet"), cmstest.New(t, "Greet Release", "Greet")
	base := rigged.publisher.URL + "/greet/{version}/"

	for path, content := range map[string][]byte{
		rigged.asset + ".sig":          publisher.Sign(greeting(t)),
		"/greet/v1.0.0/rootless.sig":   publisher.SignWithoutRoot(greeting(t)),
		"/greet/v1.0.0/other-file.sig": publisher.Sign([]byte("another file")),
		"/greet/v1.0.0/other.sig":      other.Sign(greeting(t)),
		"/greet/v1.0.0/root.cer":       publisher.Roots(),
		"/greet/v1.0.0/other.cer":      other.Roots(),
	} {
		rigged.publisher.Set(path, content)
	}

	entry := func(signature, organization, root string, pinned cmstest.Publisher) string {
		lines := "signature = \"" + signature + "\"\norganization = \"" + organization +
			"\"\ncommon-name = \"Greet Release\"\nfingerprint = \"" + pinned.Pin().Root + "\"\n"
		if root != "" {
			lines += "root = \"" + base + root + "\"\n"
		}

		return lines
	}

	for name, lines := range map[string]string{
		"a root the signature carries": entry("{url}.sig", "Greet", "", publisher),
		"a root served beside it":      entry(base+"rootless.sig", "Greet", "root.cer", publisher),
		"a fingerprint in capitals": strings.Replace(entry("{url}.sig", "Greet", "", publisher),
			publisher.Pin().Root, strings.ToUpper(publisher.Pin().Root), 1),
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

		want := "cms by the certificate of Greet Release (Greet), under the pinned certificate " + publisher.Pin().Root
		if shown := rigged.must("show", "greet"); !strings.Contains(shown, want) {
			t.Errorf("%s: show does not name the signer and the root:\n%s", name, shown)
		}
	}

	// An intermediate of the authority is a pin as its root is. The signature
	// carries it, so nothing is served, and nothing above it is asked for.
	rigged.authentic(manifest.EvidenceCMS, strings.Replace(
		entry(base+"rootless.sig", "Greet", "", publisher), publisher.Pin().Root, publisher.Issuer(), 1,
	))
	rigged.must("lock")

	under := "cms by the certificate of Greet Release (Greet), under the pinned certificate " + publisher.Issuer()
	if shown := rigged.must("show", "greet"); !strings.Contains(shown, under) {
		t.Errorf("an intermediate pinned: show does not name the signer and the certificate pinned:\n%s", shown)
	}

	for name, refused := range map[string]struct{ lines, says string }{
		"another organization": {entry("{url}.sig", "Greeter", "", publisher), `signed by the certificate of "CN=Greet Release,O=Greet", not of "Greet Release" ("Greeter")`},
		"a signature of another file": {
			entry(base+"other-file.sig", "Greet", "", publisher), "the signed message digest is not the content's",
		},
		"the same subject under another root": {
			entry(base+"other.sig", "Greet", "", publisher), "does not chain to the pinned certificate",
		},
		"no root carried, none served": {
			entry(base+"rootless.sig", "Greet", "", publisher), "does not chain to the pinned certificate",
		},
		"another root served": {
			entry(base+"rootless.sig", "Greet", "other.cer", publisher), "does not chain to the pinned certificate",
		},
		"the intermediate of another publisher": {
			strings.Replace(entry("{url}.sig", "Greet", "", publisher), publisher.Pin().Root, other.Issuer(), 1),
			"does not chain to the pinned certificate",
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
		!strings.Contains(late.stderr, "does not chain to the pinned certificate") {
		t.Errorf("a certificate that has expired: %+v", late)
	}

	rigged.now = nil

	for name, invalid := range map[string]struct{ lines, says string }{
		"no organization": {
			"signature = \"{url}.sig\"\ncommon-name = \"Greet Release\"\nfingerprint = \"" + publisher.Pin().Root + "\"\n",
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
	publisher := cmstest.New(t, "Greet Release", "Greet")

	authority := cmstest.NewAuthority(t)

	rigged.publisher.Set(rigged.asset+".sig",
		publisher.SignDated(greeting(t), authority, time.Now().Add(-time.Minute)))
	rigged.publisher.Set("/greet/v1.0.0/undated.sig", publisher.Sign(greeting(t)))
	rigged.publisher.Set("/greet/v1.0.0/authority.pem", authority.Roots())

	entry := func(signature, pinned string) string {
		return "signature = \"" + signature + "\"\norganization = \"Greet\"\ncommon-name = \"Greet Release\"\n" +
			"fingerprint = \"" + publisher.Pin().Root + "\"\n" +
			"timestamp = { fingerprint = \"" + pinned + "\", root = \"" +
			rigged.publisher.URL + "/greet/{version}/authority.pem\" }\n"
	}

	// Two years on, the publisher's certificate has expired: what it signed
	// while it was valid still locks.
	rigged.now = func() time.Time { return time.Now().AddDate(2, 0, 0) }

	rigged.authentic(manifest.EvidenceCMS, entry("{url}.sig", authority.Root()))
	rigged.must("lock")

	want := "cms by the certificate of Greet Release (Greet), under the pinned certificate " + publisher.Pin().Root +
		", dated by an authority under the pinned certificate " + authority.Root()
	if shown := rigged.must("show", "greet"); !strings.Contains(shown, want) {
		t.Errorf("show does not name the authority:\n%s", shown)
	}

	// The authority's intermediate is a pin as its root is, with nothing served:
	// the timestamp carries it.
	rigged.authentic(manifest.EvidenceCMS, "signature = \"{url}.sig\"\norganization = \"Greet\"\n"+
		"common-name = \"Greet Release\"\nfingerprint = \""+publisher.Pin().Root+"\"\n"+
		"timestamp = { fingerprint = \""+authority.Issuer()+"\" }\n")
	rigged.must("lock")

	if shown := rigged.must("show", "greet"); !strings.Contains(shown,
		", dated by an authority under the pinned certificate "+authority.Issuer()) {
		t.Errorf("an intermediate pinned: show does not name the authority's certificate:\n%s", shown)
	}

	for name, refused := range map[string]struct{ lines, says string }{
		"a signature nobody dated": {
			entry(rigged.publisher.URL+"/greet/{version}/undated.sig", authority.Root()), "the signature carries none",
		},
		"an authority that is not the one pinned": {
			entry("{url}.sig", publisher.Pin().Root), "no timestamp of the signature holds",
		},
	} {
		rigged.authentic(manifest.EvidenceCMS, refused.lines)

		locked := rigged.hermetic(rigged.environ(), "lock")
		if locked.status != cli.ExitUnverified || !strings.Contains(locked.stderr, refused.says) {
			t.Errorf("%s: %+v; want exit %d, saying %q", name, locked, cli.ExitUnverified, refused.says)
		}
	}

	rigged.authentic(manifest.EvidenceCMS, strings.Replace(
		entry("{url}.sig", authority.Root()), authority.Root(), "abcd", 1,
	))

	if invalid := rigged.hermetic(rigged.environ(), "lock"); invalid.status != cli.ExitFailure ||
		!strings.Contains(invalid.stderr, "timestamp.fingerprint") {
		t.Errorf("a fingerprint that is not a SHA-256: %+v", invalid)
	}
}
