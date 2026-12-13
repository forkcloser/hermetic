package cms_test

import (
	"crypto/x509"
	"errors"
	"testing"
	"time"

	"github.com/forkcloser/hermetic/internal/cms"
	"github.com/forkcloser/hermetic/internal/cms/cmstest"
)

// stamped is a signature by a certificate that has expired since, dated by an
// authority while the certificate was valid, unless the options say otherwise.
func stamped(
	t *testing.T,
	signer, authority *cmstest.Chain,
	opts cmstest.StampOptions,
) []byte {
	t.Helper()

	if opts.At.IsZero() {
		opts.At = time.Now().Add(-30 * time.Minute)
	}

	return sign(t, signer, cmstest.SignOptions{
		Stamp: func(signature []byte) ([]byte, error) { return authority.Stamp(signature, opts) },
	})
}

// expired is a signer whose certificate was valid from an hour ago to a minute
// ago.
func expired(t *testing.T) *cmstest.Chain {
	t.Helper()

	return chain(t, cmstest.Options{NotAfter: time.Now().Add(-time.Minute)})
}

func TestADatedSignatureOutlivesItsCertificate(t *testing.T) {
	t.Parallel()

	signer, authority := expired(t), chain(t, cmstest.Options{Timestamping: true})
	trusted := cms.Authority{Fingerprint: cms.Fingerprint(authority.Root)}

	for name, opts := range map[string]cmstest.StampOptions{
		"the certificate named by its SHA-256": {},
		"the certificate named by its SHA-1":   {SHA1: true},
	} {
		signature := stamped(t, signer, authority, opts)

		// Held to today, the certificate has expired.
		_, err := cms.Verify(cms.Bytes(content), signature, nil, cms.Fingerprint(signer.Root), time.Now())
		if !errors.Is(err, cms.ErrChain) {
			t.Errorf("%s, undated: got %v, want a chain refused", name, err)
		}

		verified, err := cms.VerifyDated(
			cms.Bytes(content), signature, nil, cms.Fingerprint(signer.Root), trusted, time.Now(),
		)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		if !verified.Signer.Equal(signer.Leaf) || time.Since(verified.Dated) < 29*time.Minute {
			t.Errorf("%s: signer %s, dated %s", name, verified.Signer.Subject, verified.Dated)
		}
	}

	// The authority's root may be given, when the timestamp does not carry it:
	// it is the pin that makes it trusted.
	signature := stamped(t, signer, authority, cmstest.StampOptions{})
	given := cms.Authority{Roots: []*x509.Certificate{authority.Root}, Fingerprint: cms.Fingerprint(authority.Root)}

	if _, err := cms.VerifyDated(
		cms.Bytes(content), signature, nil, cms.Fingerprint(signer.Root), given, time.Now(),
	); err != nil {
		t.Errorf("with the authority's root given: %v", err)
	}
}

func TestADatedSignatureIsRefused(t *testing.T) {
	t.Parallel()

	signer, authority := expired(t), chain(t, cmstest.Options{Timestamping: true})
	trusted := cms.Authority{Fingerprint: cms.Fingerprint(authority.Root)}

	for name, test := range map[string]struct {
		signature []byte
		trusted   cms.Authority
		want      error
	}{
		"no timestamp": {
			signature: sign(t, signer, cmstest.SignOptions{}), trusted: trusted, want: cms.ErrTimestamp,
		},
		"a timestamp of another signature": {
			signature: stamped(t, signer, authority, cmstest.StampOptions{OfAnother: true}),
			trusted:   trusted, want: cms.ErrSignature,
		},
		"a time before the certificate": {
			signature: stamped(t, signer, authority, cmstest.StampOptions{At: time.Now().Add(-2 * time.Hour)}),
			trusted:   trusted, want: cms.ErrChain,
		},
		"a time after the certificate": {
			signature: stamped(t, signer, authority, cmstest.StampOptions{At: time.Now().Add(-10 * time.Second)}),
			trusted:   trusted, want: cms.ErrChain,
		},
		"a time yet to come": {
			signature: stamped(t, signer, authority, cmstest.StampOptions{At: time.Now().Add(time.Hour)}),
			trusted:   trusted, want: cms.ErrSignature,
		},
		"an authority that is not the one pinned": {
			signature: stamped(t, signer, authority, cmstest.StampOptions{}),
			trusted:   cms.Authority{Fingerprint: cms.Fingerprint(signer.Root)}, want: cms.ErrChain,
		},
		"a timestamp by a certificate for code signing": {
			// The signer's own authority, pinned to date: its certificates
			// are not for that.
			signature: stamped(t, signer, chain(t, cmstest.Options{}), cmstest.StampOptions{}),
			trusted:   trusted, want: cms.ErrChain,
		},
		"a timestamp that names another certificate": {
			signature: stamped(t, signer, authority, cmstest.StampOptions{AnotherCertificate: true}),
			trusted:   trusted, want: cms.ErrSignature,
		},
		"a timestamp that names no certificate": {
			signature: stamped(t, signer, authority, cmstest.StampOptions{NoCertificate: true}),
			trusted:   trusted, want: cms.ErrShape,
		},
		"a fingerprint that is none": {
			signature: stamped(t, signer, authority, cmstest.StampOptions{}),
			trusted:   cms.Authority{Fingerprint: "sectigo"}, want: cms.ErrFingerprint,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := cms.VerifyDated(
				cms.Bytes(content), test.signature, nil, cms.Fingerprint(signer.Root), test.trusted, time.Now(),
			)
			if !errors.Is(err, test.want) {
				t.Fatalf("got %v, want %v", err, test.want)
			}
		})
	}
}
