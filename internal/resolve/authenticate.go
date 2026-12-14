package resolve

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	integrity "github.com/forkcloser/go-integrity"
	"github.com/forkcloser/go-integrity/minisign"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/verify"
)

// The longest bundle, and the longest file of checksums, read.
const maxEvidence = 16 << 20

// authenticate verifies every piece of evidence a tool's entry names for one
// platform's file, named file and held in the store as blob. It reports whether
// some of it says how the file was built.
func (r Resolver) authenticate(
	ctx context.Context,
	entry manifest.Tool,
	target platform.Platform,
	file string,
	blob digest.Digest,
	exchange fetch.Level,
) (bool, error) {
	provenance := false

	if who := entry.Authenticity.Attestation; who != nil {
		built, err := r.attested(ctx, identity(*who, entry.Ref(who.Source)), blob, exchange)
		if err != nil {
			return false, fmt.Errorf("%w: %s: %w", ErrUnverified, manifest.EvidenceAttestation, err)
		}

		provenance = provenance || built
	}

	if signed := entry.Authenticity.Sigstore; signed != nil {
		bundle, checksums := entry.Signed(target)

		statement, err := r.signed(
			ctx,
			identity(signed.Identity, entry.Ref(signed.Source)),
			bundle,
			checksums,
			file,
			blob,
			exchange,
		)
		if err != nil {
			return false, fmt.Errorf("%w: %s: %w", ErrUnverified, manifest.EvidenceSigstore, err)
		}

		provenance = provenance || statement.Provenance()
	}

	if err := r.keyed(ctx, entry, target, file, blob, exchange); err != nil {
		return false, err
	}

	return provenance, nil
}

// keyed verifies the evidence an entry names that is by a key or a certificate
// the entry holds or pins, or GitHub's own word: it says who released the file,
// and nothing of how it was built.
func (r Resolver) keyed(
	ctx context.Context,
	entry manifest.Tool,
	target platform.Platform,
	file string,
	blob digest.Digest,
	exchange fetch.Level,
) error {
	if signed := entry.Authenticity.Minisign; signed != nil {
		signature, checksums := entry.Minisigned(target)

		if err := r.minisigned(ctx, signed.Key, signature, checksums, file, blob, exchange); err != nil {
			return fmt.Errorf("%w: %s: %w", ErrUnverified, manifest.EvidenceMinisign, err)
		}
	}

	if signed := entry.Authenticity.OpenPGP; signed != nil {
		signature, checksums, key := entry.OpenPGPSigned(target)

		err := r.openPGPSigned(ctx, pgp{signed.Fingerprint, key, signature, checksums}, file, blob, exchange)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrUnverified, manifest.EvidenceOpenPGP, err)
		}
	}

	if signed := entry.Authenticity.CMS; signed != nil {
		signature, root, timestampRoot := entry.CMSSigned(target)

		err := r.cmsSigned(ctx, *signed, cmsServed{signature, root, timestampRoot}, blob, exchange)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrUnverified, manifest.EvidenceCMS, err)
		}
	}

	if from := entry.Authenticity.Release; from != nil {
		if err := r.released(ctx, *from, entry.Release(), blob, exchange); err != nil {
			return fmt.Errorf("%w: %s: %w", ErrUnverified, manifest.EvidenceRelease, err)
		}
	}

	return nil
}

// minisigned verifies a minisign signature the publisher serves, by the key the
// entry holds: over the file, or over a file of checksums that lists the file
// under its name with its digest.
func (r Resolver) minisigned(
	ctx context.Context,
	publisher, signatureAddress, checksumsAddress, file string,
	blob digest.Digest,
	exchange fetch.Level,
) error {
	key, err := minisign.ParsePublisher(publisher)
	if err != nil {
		return fmt.Errorf("%w: %w", verify.ErrIdentity, err)
	}

	signature, err := r.Fetch.Read(ctx, signatureAddress, exchange, maxEvidence)
	if err != nil {
		return err
	}

	content := integrity.Content(func(into io.Writer) error { return r.Store.Digest(blob, into) })

	if checksumsAddress != "" {
		checksums, err := r.Fetch.Read(ctx, checksumsAddress, exchange, maxEvidence)
		if err != nil {
			return err
		}

		if err := listed(checksums, file, blob); err != nil {
			return fmt.Errorf("%s: %w", checksumsAddress, err)
		}

		content = integrity.Bytes(checksums)
	}

	if err := key.Signed(content, signature); err != nil {
		return refused(signatureAddress, err)
	}

	return nil
}

// refused is the error of evidence at an address that a verification did not
// take: the publisher's it is not, or the file could not be read.
func refused(address string, err error) error {
	if errors.Is(err, integrity.ErrRefused) {
		return fmt.Errorf("%w: %s: %w", verify.ErrEvidence, address, err)
	}

	return fmt.Errorf("%s: %w", address, err)
}

// attested verifies the attestations GitHub holds for a file. GitHub holds
// whatever anyone with write access to the repository attested, so one that
// holds for the identity is enough, and the others are not held against the
// file. It reports whether one that holds says how the file was built.
func (r Resolver) attested(
	ctx context.Context,
	who verify.Identity,
	blob digest.Digest,
	exchange fetch.Level,
) (bool, error) {
	bundles, err := r.GitHub.Attestations(ctx, who.Source.Repository, blob, exchange)
	if err != nil {
		return false, err
	}

	var (
		held, built bool
		refused     []error
	)

	for _, bundle := range bundles {
		statement, err := r.Verify.Bundle(ctx, bundle, blob, who)
		if err != nil {
			refused = append(refused, err)

			continue
		}

		held, built = true, built || statement.Provenance()
	}

	if !held {
		return false, fmt.Errorf("of the %d GitHub holds for %s in %s, none holds: %w",
			len(bundles), blob, who.Source.Repository, errors.Join(refused...))
	}

	return built, nil
}

// signed verifies a bundle the publisher serves: over the file, or over a file
// of checksums that lists the file under its name with its digest.
func (r Resolver) signed(
	ctx context.Context,
	who verify.Identity,
	bundleAddress, checksumsAddress, file string,
	blob digest.Digest,
	exchange fetch.Level,
) (verify.Statement, error) {
	bundle, covered, err := r.covered(ctx, bundleAddress, checksumsAddress, file, blob, exchange)
	if err != nil {
		return verify.Statement{}, err
	}

	return r.Verify.Bundle(ctx, bundle, covered, who)
}

// covered fetches a bundle the publisher serves, and returns it with the digest
// it must sign: the file's, or that of a file of checksums that lists the file
// under its name with its digest.
func (r Resolver) covered(
	ctx context.Context,
	bundleAddress, checksumsAddress, file string,
	blob digest.Digest,
	exchange fetch.Level,
) ([]byte, digest.Digest, error) {
	bundle, err := r.Fetch.Read(ctx, bundleAddress, exchange, maxEvidence)
	if err != nil {
		return nil, digest.Digest{}, err
	}

	if checksumsAddress == "" {
		return bundle, blob, nil
	}

	checksums, err := r.Fetch.Read(ctx, checksumsAddress, exchange, maxEvidence)
	if err != nil {
		return nil, digest.Digest{}, err
	}

	if err := listed(checksums, file, blob); err != nil {
		return nil, digest.Digest{}, fmt.Errorf("%s: %w", checksumsAddress, err)
	}

	return bundle, digest.Of(checksums), nil
}

// listed reports whether a file of checksums, in the form sha256sum writes,
// lists a file under its name with its digest, once.
func listed(checksums []byte, file string, content digest.Digest) error {
	found := false

	lines := bufio.NewScanner(bytes.NewReader(checksums))
	for lines.Scan() {
		sum, name, two := strings.Cut(strings.TrimSpace(lines.Text()), " ")
		if !two {
			continue
		}

		// Two spaces for a file read as text, a space and a star as binary.
		name = strings.TrimPrefix(strings.TrimPrefix(name, " "), "*")
		if name != file {
			continue
		}

		if found || !strings.EqualFold(sum, content.Hex()) {
			return fmt.Errorf("%w: it lists %s with %s, and the file is %s, or lists it twice",
				verify.ErrEvidence, file, sum, content)
		}

		found = true
	}

	if err := lines.Err(); err != nil || !found {
		return fmt.Errorf("%w: it does not list %s", verify.ErrEvidence, file)
	}

	return nil
}

// identity is whom the project trusts, building from a ref.
func identity(who manifest.Identity, ref string) verify.Identity {
	return verify.Identity{
		Source: verify.Source{
			Repository: who.Source.Repository, ID: who.Source.ID, OwnerID: who.Source.OwnerID,
			Ref: ref,
		},
		Workflow:  who.Signer.Workflow,
		AnyRunner: who.Signer.Runners == manifest.RunnersAny,
		Issuer:    who.Signer.Issuer,
		Subject:   who.Signer.Subject,
	}
}
