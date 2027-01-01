package resolve

import (
	"context"
	"errors"
	"fmt"
	"io"

	"go.farcloser.world/trust"
	"go.farcloser.world/trust/openpgp"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/verify"
)

// pgp is an OpenPGP signature the publisher serves, for one file: the key's
// fingerprint, and where the key block, the signature and the checksums are.
type pgp struct {
	fingerprint, key, signature, checksums string
}

// openPGPSigned verifies an OpenPGP signature the publisher serves, by the key
// the entry pins and no other: a detached one over the file, or over a file of
// checksums, or the one within a clearsigned file of checksums, of which only
// the text signed is read. The checksums list the file under its name with its
// digest.
func (r Resolver) openPGPSigned(
	ctx context.Context,
	signed pgp,
	file string,
	blob digest.Digest,
) error {
	publisher, err := openpgp.ParsePublisher(signed.fingerprint)
	if err != nil {
		return fmt.Errorf("%w: %w", verify.ErrIdentity, err)
	}

	block, err := r.Fetch.Read(ctx, signed.key, maxEvidence)
	if err != nil {
		return err
	}

	keys, err := publisher.Keys(block)
	if errors.Is(err, openpgp.ErrNoKey) {
		return fmt.Errorf("%w: %s holds no key with the fingerprint pinned, %s",
			verify.ErrEvidence, signed.key, signed.fingerprint)
	}

	if err != nil {
		return refused(signed.key, err)
	}

	checksums, err := r.pgpSigned(ctx, keys, signed, blob)
	if err != nil || signed.checksums == "" {
		return err
	}

	if err := listed(checksums, file, blob); err != nil {
		return fmt.Errorf("%s: %w", signed.checksums, err)
	}

	return nil
}

// pgpSigned fetches what an entry's OpenPGP evidence is made of and verifies it
// by keys. It returns the checksums as the signature vouches for them, when
// there are any.
func (r Resolver) pgpSigned(
	ctx context.Context,
	keys openpgp.Keys,
	signed pgp,
	blob digest.Digest,
) ([]byte, error) {
	var checksums []byte

	if signed.checksums != "" {
		read, err := r.Fetch.Read(ctx, signed.checksums, maxEvidence)
		if err != nil {
			return nil, err
		}

		checksums = read
	}

	if signed.signature == "" {
		text, err := keys.Clearsigned(checksums)
		if err != nil {
			return nil, refused(signed.checksums, err)
		}

		return text, nil
	}

	signature, err := r.Fetch.Read(ctx, signed.signature, maxEvidence)
	if err != nil {
		return nil, err
	}

	content := trust.Bytes(checksums)
	if signed.checksums == "" {
		content = func(into io.Writer) error { return r.Store.Digest(ctx, blob, into) }
	}

	if err := keys.Signed(content, signature); err != nil {
		return nil, refused(signed.signature, err)
	}

	return checksums, nil
}
