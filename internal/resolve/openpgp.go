package resolve

import (
	"context"
	"fmt"
	"io"
	"slices"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/openpgp"
	"github.com/forkcloser/hermetic/internal/verify"
)

// pgp is an OpenPGP signature the publisher serves, for one file: the key's
// fingerprint, and where the key block, the signature and the checksums are.
type pgp struct {
	fingerprint, key, signature, checksums string
}

// maxKeysTried is how many keys of a served block a signature the pinned key
// did not make is tried against, to say whose it is.
const maxKeysTried = 32

// pgpCheck verifies what is signed against keys, and returns who signed and the
// checksums as the signature vouches for them, when there are any.
type pgpCheck func(keys []openpgp.Key) (openpgp.Fingerprint, []byte, error)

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
	exchange fetch.Level,
) error {
	block, err := r.Fetch.Read(ctx, signed.key, exchange, maxEvidence)
	if err != nil {
		return err
	}

	keys, err := openpgp.ParseKeys(block)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", verify.ErrEvidence, signed.key, err)
	}

	// The pin picks the signer: a file several keys signed holds when the
	// pinned one is among them, wherever its signature stands.
	pinned := slices.DeleteFunc(slices.Clone(keys), func(key openpgp.Key) bool {
		return string(key.Fingerprint) != signed.fingerprint
	})

	check, where, err := r.pgpSigned(ctx, signed, blob, exchange)
	if err != nil {
		return err
	}

	_, checksums, err := check(pinned)
	if err != nil {
		// Refused: say who did sign when the block knows them, and that the
		// block lacks the key pinned when that is why.
		// Among the first keys of the block alone: this is said to help, and a
		// block is as long as whoever serves it likes.
		if other, _, otherErr := check(keys[:min(len(keys), maxKeysTried)]); otherErr == nil {
			return fmt.Errorf("%w: %s is signed by %s, not by the key pinned, %s",
				verify.ErrEvidence, where, other, signed.fingerprint)
		}

		if len(pinned) == 0 {
			return fmt.Errorf("%w: %s holds no key with the fingerprint pinned, %s",
				verify.ErrEvidence, signed.key, signed.fingerprint)
		}

		return fmt.Errorf("%w: %s: %w", verify.ErrEvidence, where, err)
	}

	if signed.checksums == "" {
		return nil
	}

	if err := listed(checksums, file, blob); err != nil {
		return fmt.Errorf("%s: %w", signed.checksums, err)
	}

	return nil
}

// pgpSigned fetches what an entry's OpenPGP evidence is made of, and returns the
// check of it against keys, with the address of what carries the signature.
func (r Resolver) pgpSigned(
	ctx context.Context,
	signed pgp,
	blob digest.Digest,
	exchange fetch.Level,
) (pgpCheck, string, error) {
	var checksums []byte

	if signed.checksums != "" {
		read, err := r.Fetch.Read(ctx, signed.checksums, exchange, maxEvidence)
		if err != nil {
			return nil, "", err
		}

		checksums = read
	}

	if signed.signature == "" {
		return func(keys []openpgp.Key) (openpgp.Fingerprint, []byte, error) {
			verified, err := openpgp.VerifyClearsigned(checksums, keys)

			return verified.Signer, verified.Text, err
		}, signed.checksums, nil
	}

	signature, err := r.Fetch.Read(ctx, signed.signature, exchange, maxEvidence)
	if err != nil {
		return nil, "", err
	}

	content := openpgp.Bytes(checksums)
	if signed.checksums == "" {
		content = func(into io.Writer) error { return r.Store.Digest(blob, into) }
	}

	return func(keys []openpgp.Key) (openpgp.Fingerprint, []byte, error) {
		signer, err := openpgp.VerifyDetached(content, signature, keys)

		return signer, checksums, err
	}, signed.signature, nil
}
