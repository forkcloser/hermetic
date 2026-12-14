package resolve

import (
	"context"
	"fmt"
	"io"

	"github.com/forkcloser/go-integrity/cms"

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
	pin := cms.Pin{Root: signed.Fingerprint, CommonName: signed.CommonName, Organization: signed.Organization}
	if signed.Timestamp != nil {
		pin.TimestampRoot = signed.Timestamp.Fingerprint
	}

	publisher, err := cms.ParsePublisher(pin)
	if err != nil {
		return fmt.Errorf("%w: %w", verify.ErrIdentity, err)
	}

	signature, err := r.Fetch.Read(ctx, served.signature, exchange, maxEvidence)
	if err != nil {
		return err
	}

	for _, address := range []string{served.root, served.timestampRoot} {
		if address == "" {
			continue
		}

		roots, err := r.Fetch.Read(ctx, address, exchange, maxEvidence)
		if err != nil {
			return err
		}

		if publisher, err = publisher.Roots(roots); err != nil {
			return refused(address, err)
		}
	}

	content := func(into io.Writer) error { return r.Store.Digest(blob, into) }

	if err := publisher.Signed(content, signature, r.now()); err != nil {
		return refused(served.signature, err)
	}

	return nil
}
