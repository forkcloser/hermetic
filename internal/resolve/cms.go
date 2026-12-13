package resolve

import (
	"context"
	"crypto/x509"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/forkcloser/hermetic/internal/cms"
	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/verify"
)

// cmsServed is where a CMS signature and the roots it is verified under are,
// for one file; a root is empty when the entry names none.
type cmsServed struct {
	signature, root, timestampRoot string
}

// cmsSigned verifies a detached CMS signature the publisher serves over the
// file: by a code-signing certificate that chains to the root the entry pins
// and whose subject is the organization and the name the entry writes. The
// root's authority vouches for every one of its customers, so the subject is
// the identity, and the chain only what makes it worth reading.
//
// The certificate is valid now; or, when the entry pins a timestamp authority,
// at the time that authority says the signature was made.
func (r Resolver) cmsSigned(
	ctx context.Context,
	signed manifest.CMS,
	served cmsServed,
	blob digest.Digest,
	exchange fetch.Level,
) error {
	signature, err := r.Fetch.Read(ctx, served.signature, exchange, maxEvidence)
	if err != nil {
		return err
	}

	roots, err := r.certificates(ctx, served.root, exchange)
	if err != nil {
		return err
	}

	content := func(into io.Writer) error { return r.Store.Digest(blob, into) }

	var verified cms.Verified

	if dated := signed.Timestamp; dated != nil {
		var authority []*x509.Certificate

		if authority, err = r.certificates(ctx, served.timestampRoot, exchange); err != nil {
			return err
		}

		verified, err = cms.VerifyDated(content, signature, roots, signed.Fingerprint,
			cms.Authority{Roots: authority, Fingerprint: dated.Fingerprint}, r.now())
	} else {
		verified, err = cms.Verify(content, signature, roots, signed.Fingerprint, r.now())
	}

	if err != nil {
		return fmt.Errorf("%w: %s: %w", verify.ErrEvidence, served.signature, err)
	}

	subject := verified.Signer.Subject
	if subject.CommonName != signed.CommonName || !slices.Equal(subject.Organization, []string{signed.Organization}) {
		return fmt.Errorf("%w: %s is signed by the certificate of %q (%q), not of %q (%q)",
			verify.ErrEvidence, served.signature,
			subject.CommonName, strings.Join(subject.Organization, ", "), signed.CommonName, signed.Organization)
	}

	return nil
}

// certificates fetches the certificates at an address, when there is one.
func (r Resolver) certificates(ctx context.Context, address string, exchange fetch.Level) ([]*x509.Certificate, error) {
	if address == "" {
		return nil, nil
	}

	served, err := r.Fetch.Read(ctx, address, exchange, maxEvidence)
	if err != nil {
		return nil, err
	}

	certificates, err := cms.ParseCertificates(served)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", verify.ErrEvidence, address, err)
	}

	return certificates, nil
}
