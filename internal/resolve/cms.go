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

// cmsSigned verifies a detached CMS signature the publisher serves over the
// file: by a code-signing certificate, valid now, that chains to the root the
// entry pins and whose subject is the organization and the name the entry
// writes. The root's authority vouches for every one of its customers, so the
// subject is the identity, and the chain only what makes it worth reading.
func (r Resolver) cmsSigned(
	ctx context.Context,
	signed manifest.CMS,
	signatureAddress, rootAddress string,
	blob digest.Digest,
	exchange fetch.KeyExchange,
) error {
	signature, err := r.Fetch.Read(ctx, signatureAddress, exchange, maxEvidence)
	if err != nil {
		return err
	}

	var roots []*x509.Certificate

	if rootAddress != "" {
		served, readErr := r.Fetch.Read(ctx, rootAddress, exchange, maxEvidence)
		if readErr != nil {
			return readErr
		}

		if roots, err = cms.ParseCertificates(served); err != nil {
			return fmt.Errorf("%w: %s: %w", verify.ErrEvidence, rootAddress, err)
		}
	}

	content := func(into io.Writer) error { return r.Store.Digest(blob, into) }

	verified, err := cms.Verify(content, signature, roots, signed.Fingerprint, r.now())
	if err != nil {
		return fmt.Errorf("%w: %s: %w", verify.ErrEvidence, signatureAddress, err)
	}

	subject := verified.Signer.Subject
	if subject.CommonName != signed.CommonName || !slices.Equal(subject.Organization, []string{signed.Organization}) {
		return fmt.Errorf("%w: %s is signed by the certificate of %q (%q), not of %q (%q)",
			verify.ErrEvidence, signatureAddress,
			subject.CommonName, strings.Join(subject.Organization, ", "), signed.CommonName, signed.Organization)
	}

	return nil
}
