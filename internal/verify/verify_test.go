package verify_test

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/verify"
	"github.com/forkcloser/hermetic/internal/verify/verifytest"
)

const (
	sbom        = verifytest.File
	attestation = verifytest.Attestation
	checksums   = verifytest.Checksums
	signature   = verifytest.Signature
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()

	return verifytest.Read(t, name)
}

func verifier(t *testing.T) *verify.Verifier {
	t.Helper()

	return &verify.Verifier{Trust: verify.Trust{Root: fixture(t, verifytest.TrustRoot)}}
}

// curl is the identity the fixtures were signed by.
func curl() verify.Identity {
	return verify.Identity{
		Source: verify.Source{
			Repository: verifytest.Repository, ID: verifytest.RepositoryID, OwnerID: verifytest.OwnerID,
			Ref: verifytest.Tag,
		},
		Workflow: verifytest.Workflow,
	}
}

func TestBundleHoldsForTheIdentityNamed(t *testing.T) {
	t.Parallel()

	statement, err := verifier(t).Bundle(t.Context(), fixture(t, attestation), digest.Of(fixture(t, sbom)), curl())
	if err != nil {
		t.Fatal(err)
	}

	if !statement.Provenance() {
		t.Errorf("predicate %q: an attestation of how the file was built was expected", statement.Predicate)
	}

	statement, err = verifier(t).Bundle(t.Context(), fixture(t, signature), digest.Of(fixture(t, checksums)), curl())
	if err != nil {
		t.Fatal(err)
	}

	if statement.Provenance() || statement.Predicate != "" {
		t.Errorf("predicate %q: a signature of the file itself states nothing", statement.Predicate)
	}
}

func TestBundleRefusesAnotherIdentity(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]func(*verify.Identity){
		"another repository of the same owner":  func(who *verify.Identity) { who.Source.Repository = "packcloser/wget" },
		"the name, under another repository id": func(who *verify.Identity) { who.Source.ID++ },
		"the name, under another owner id":      func(who *verify.Identity) { who.Source.OwnerID++ },
		"another tag":                           func(who *verify.Identity) { who.Source.Ref = "refs/tags/v8.23.0.4" },
		"a branch":                              func(who *verify.Identity) { who.Source.Ref = "refs/heads/*" },
		"the ref's start alone":                 func(who *verify.Identity) { who.Source.Ref = "refs/tags/v8.23" },
		"another workflow of the lane's repository": func(who *verify.Identity) {
			who.Workflow = "farcloser/limen/.github/workflows/release.yaml"
		},
		"the source's own workflow": func(who *verify.Identity) {
			who.Workflow = "packcloser/curl/.github/workflows/release.yaml"
		},
		"an account": func(who *verify.Identity) {
			who.Issuer, who.Subject = "https://accounts.example.org", "release@example.org"
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			who := curl()
			change(&who)

			_, err := verifier(t).Bundle(t.Context(), fixture(t, attestation), digest.Of(fixture(t, sbom)), who)
			if !errors.Is(err, verify.ErrIdentity) {
				t.Fatalf("got %v, want an identity refused", err)
			}
		})
	}
}

func TestBundleAllowsARefPattern(t *testing.T) {
	t.Parallel()

	who := curl()
	who.Source.Ref = "refs/tags/v*"

	if _, err := verifier(
		t,
	).Bundle(t.Context(), fixture(t, attestation), digest.Of(fixture(t, sbom)), who); err != nil {
		t.Fatal(err)
	}
}

func TestBundleRefusesWhatItDoesNotCover(t *testing.T) {
	t.Parallel()

	other := digest.Of([]byte("another file"))

	for name, bundle := range map[string]string{"an attestation": attestation, "a signature": signature} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := verifier(t).Bundle(t.Context(), fixture(t, bundle), other, curl())
			if !errors.Is(err, verify.ErrEvidence) {
				t.Fatalf("got %v, want evidence refused", err)
			}
		})
	}
}

func TestBundleRefusesAnAlteredBundle(t *testing.T) {
	t.Parallel()

	whole := fixture(t, attestation)

	// The statement signed is the envelope's payload, in base64: one character
	// of it, changed for another of the alphabet.
	marker := []byte(`"payload":"`)
	at := bytes.Index(whole, marker) + len(marker) + 40

	altered := bytes.Clone(whole)
	if altered[at] == 'A' {
		altered[at] = 'B'
	} else {
		altered[at] = 'A'
	}

	_, err := verifier(t).Bundle(t.Context(), altered, digest.Of(fixture(t, sbom)), curl())
	if !errors.Is(err, verify.ErrEvidence) {
		t.Fatalf("got %v, want evidence refused", err)
	}

	if _, err := verifier(t).Bundle(t.Context(), []byte("{}"), digest.Of(fixture(t, sbom)), curl()); !errors.Is(
		err, verify.ErrEvidence,
	) {
		t.Fatalf("got %v, want evidence refused", err)
	}
}

func TestBundleNeedsATrustRootThatKnowsTheAuthority(t *testing.T) {
	t.Parallel()

	// A trust root with no certificate authority vouches for nobody.
	emptied := strings.Replace(
		string(fixture(t, verifytest.TrustRoot)), `"certificateAuthorities"`, `"formerCertificateAuthorities"`, 1,
	)
	unknowing := &verify.Verifier{Trust: verify.Trust{Root: []byte(emptied)}}

	_, err := unknowing.Bundle(t.Context(), fixture(t, attestation), digest.Of(fixture(t, sbom)), curl())
	if err == nil {
		t.Fatal("a bundle held under a trust root without its authority")
	}

	_, err = (&verify.Verifier{Trust: verify.Trust{Root: []byte("not json")}}).Bundle(
		t.Context(), fixture(t, attestation), digest.Of(fixture(t, sbom)), curl(),
	)
	if !errors.Is(err, verify.ErrTrust) {
		t.Fatalf("got %v, want no trust root", err)
	}
}

// Offline with no trust root kept, nothing was asked and nothing is known of
// the root: the refusal is the one of any request made offline, and no verdict.
func TestOfflineWithNoTrustRootKeptIsARequestNotMade(t *testing.T) {
	t.Parallel()

	offline := &verify.Verifier{Trust: verify.Trust{Dir: t.TempDir()}}

	_, err := offline.Bundle(t.Context(), fixture(t, attestation), digest.Of(fixture(t, sbom)), curl())
	if !errors.Is(err, fetch.ErrOffline) || errors.Is(err, verify.ErrTrust) {
		t.Fatalf("got %v, want a request not made offline, and no verdict on the trust root", err)
	}

	if !strings.Contains(err.Error(), "sigstore's trust root") {
		t.Errorf("%q does not say whose trust root was needed", err)
	}
}

func TestSignedSaysWhoAndARepositoryAccountsForThem(t *testing.T) {
	t.Parallel()

	source := curl().Source

	for name, bundle := range map[string][]byte{
		"the attestation": fixture(t, attestation), "the signature": fixture(t, signature),
	} {
		signedFile := digest.Of(fixture(t, sbom))
		if name == "the signature" {
			signedFile = digest.Of(fixture(t, checksums))
		}

		holder, err := verifier(t).Signed(t.Context(), bundle, signedFile)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		if holder.Workflow != verifytest.Workflow || holder.Repository != verifytest.Repository ||
			holder.Ref != verifytest.Tag {
			t.Errorf("%s: signed by %+v", name, holder)
		}

		// The workflow is another repository's: nobody named it.
		if err := holder.Accounts(source, ""); !errors.Is(err, verify.ErrOutsider) ||
			!strings.Contains(fmt.Sprint(err), verifytest.Workflow) {
			t.Errorf("%s, no workflow trusted: %v, want ErrOutsider naming it", name, err)
		}

		if err := holder.Accounts(source, verifytest.Workflow); err != nil {
			t.Errorf("%s, its workflow trusted: %v", name, err)
		}

		// Renamed since it signed, the repository is the one its numbers say,
		// under the name it signed with; another repository's numbers make it
		// no such thing.
		renamed := source
		renamed.Repository = "packcloser/renamed"

		if named := holder.Named(renamed); named != source {
			t.Errorf("%s, for the repository renamed: named %+v, want %+v", name, named, source)
		}

		elsewhere := renamed
		elsewhere.ID++

		if named := holder.Named(elsewhere); named != elsewhere {
			t.Errorf("%s, for another repository: named %+v, want it unchanged", name, named)
		}

		for what, change := range map[string]func(*verify.Source){
			"another repository":      func(from *verify.Source) { from.Repository = "packcloser/wget" },
			"the name, re-registered": func(from *verify.Source) { from.ID++ },
			"a new owner of the name": func(from *verify.Source) { from.OwnerID++ },
			"another release":         func(from *verify.Source) { from.Ref = "refs/tags/v9.9.9" },
		} {
			other := source
			change(&other)

			if err := holder.Accounts(other, verifytest.Workflow); !errors.Is(err, verify.ErrIdentity) {
				t.Errorf("%s, for %s: %v, want ErrIdentity", name, what, err)
			}
		}
	}

	// What does not hold is signed by nobody.
	if _, err := verifier(
		t,
	).Signed(t.Context(), fixture(t, attestation), digest.Of([]byte("another file"))); !errors.Is(
		err,
		verify.ErrEvidence,
	) {
		t.Errorf("an attestation of another file: %v, want ErrEvidence", err)
	}
}
