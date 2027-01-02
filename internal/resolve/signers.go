package resolve

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/store"
	"github.com/forkcloser/hermetic/internal/verify"
)

// Signers is the workflow that signed each kind of evidence a tool's entry
// names, for the entry's version and one platform's file: "attestation",
// "sigstore". Evidence an account or a key signs has no workflow, and is not
// among them.
//
// A workflow is returned only for a signature that holds and that the entry's
// own source accounts for: the same repository by GitHub's numbers, the same
// owner, the ref the entry names, a runner GitHub hosts. The workflow alone is
// left open, since it is what the caller asks: it may differ from the one the
// entry trusts, and be in another repository.
func (r Resolver) Signers(
	ctx context.Context,
	entry manifest.Tool,
	target platform.Platform,
) (map[string]string, error) {
	entry, err := r.found(ctx, entry, target)
	if err != nil {
		return nil, err
	}

	return r.signing(ctx, entry, target)
}

// signing is [Resolver.Signers] for an entry whose file is named.
func (r Resolver) signing(
	ctx context.Context,
	entry manifest.Tool,
	target platform.Platform,
) (map[string]string, error) {
	attested, signed := entry.Authenticity.Attestation, entry.Authenticity.Sigstore
	byWorkflow := func(who *manifest.Identity) bool { return who != nil && who.Signer.Workflow != "" }

	found := map[string]string{}

	if !byWorkflow(attested) && (signed == nil || !byWorkflow(&signed.Identity)) {
		return found, nil
	}

	address := entry.Asset(target).URL

	file, err := lockfile.FileName(address)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDescription, err)
	}

	blob, _, err := r.held(ctx, address)
	if err != nil {
		return nil, err
	}

	if byWorkflow(attested) {
		if found[manifest.EvidenceAttestation], err = r.attesting(ctx, entry, *attested, blob); err != nil {
			return nil, unverified(manifest.EvidenceAttestation, err)
		}
	}

	if signed != nil && byWorkflow(&signed.Identity) {
		bundleAddress, checksumsAddress := entry.Signed(target)

		bundle, covered, err := r.covered(ctx, bundleAddress, checksumsAddress, file, blob)
		if err != nil {
			return nil, unverified(manifest.EvidenceSigstore, err)
		}

		source := identity(signed.Identity, entry.Ref(signed.Source)).Source

		if found[manifest.EvidenceSigstore], err = r.accounted(
			ctx,
			[][]byte{bundle},
			covered,
			source,
			signed.Signer.Workflow,
		); err != nil {
			return nil, unverified(manifest.EvidenceSigstore, err)
		}
	}

	return found, nil
}

// attesting is the workflow of an attestation GitHub holds for a file, that the
// source of the identity an entry trusts accounts for.
func (r Resolver) attesting(
	ctx context.Context,
	entry manifest.Tool,
	who manifest.Identity,
	blob digest.Digest,
) (string, error) {
	source := identity(who, entry.Ref(who.Source)).Source

	bundles, err := r.GitHub.Attestations(ctx, source.Repository, blob)
	if err != nil {
		return "", err
	}

	return r.accounted(ctx, bundles, blob, source, who.Signer.Workflow)
}

// held fetches a file into the store and returns its digest and its size.
func (r Resolver) held(ctx context.Context, address string) (digest.Digest, int64, error) {
	content, err := r.Fetch.Get(ctx, address)
	if err != nil {
		return digest.Digest{}, 0, err
	}

	blob, size, err := r.Store.AddBlob(ctx, content)

	switch closed := content.Close(); {
	case errors.Is(err, store.ErrTooLarge):
		// The store knows no address: the one that serves too much is named.
		err = fmt.Errorf("get %s: %w", address, err)
	case err == nil && closed != nil && !errors.Is(closed, io.EOF):
		err = fmt.Errorf("get %s: %w", address, closed)
	}

	return blob, size, err
}

// accounted is the workflow of a bundle that holds over a file and that a source
// accounts for: the one trusted when a bundle is its own, and otherwise the
// first.
func (r Resolver) accounted(
	ctx context.Context,
	bundles [][]byte,
	file digest.Digest,
	source verify.Source,
	trusted string,
) (string, error) {
	var (
		first   string
		refused []error
	)

	for _, bundle := range bundles {
		holder, err := r.Verify.Signed(ctx, bundle, file)
		if err == nil {
			// Any workflow: which one signs is what is asked.
			err = holder.Accounts(source, holder.Workflow)
		}

		switch {
		case err != nil:
			refused = append(refused, err)
		case holder.Workflow == trusted:
			return trusted, nil
		case first == "":
			first = holder.Workflow
		}
	}

	if first == "" {
		return "", fmt.Errorf("of %d, none holds from %s (repository %d, owner %d) at %s: %w",
			len(bundles), source.Repository, source.ID, source.OwnerID, source.Ref, errors.Join(refused...))
	}

	return first, nil
}
