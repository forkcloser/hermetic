package verify

import (
	"context"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/verify"

	"github.com/forkcloser/hermetic/internal/digest"
)

const (
	// releaser is the name GitHub signs under when it states what a release
	// holds.
	releaser = "https://dotcom.releases.github.com"
	// releasePredicate begins the type of such a statement, before its version.
	releasePredicate = "https://in-toto.io/attestation/release/"
)

// Release is what GitHub states of a release it holds immutable: whose it is,
// and its tag. It is GitHub's word for where a file was published, and says
// nothing of how the file was built.
type Release struct {
	// Repository is owner/repository, and RepositoryID and OwnerID GitHub's
	// numbers for it and its owner.
	Repository, RepositoryID, OwnerID string
	// Tag is the release's.
	Tag string
}

// Of reports how the release differs from the one of a repository, pinned by
// name and by GitHub's numbers, with a tag: each difference names both values;
// nil when it is that release.
func (r Release) Of(repository string, repositoryID, ownerID int64, tag string) error {
	var differences []string

	differ := func(what, wanted, got string) {
		if wanted != got {
			differences = append(differences, fmt.Sprintf("%s is %q, and %q is named", what, got, wanted))
		}
	}

	differ("the repository", repository, r.Repository)
	differ("the repository's id", strconv.FormatInt(repositoryID, 10), r.RepositoryID)
	differ("the owner's id", strconv.FormatInt(ownerID, 10), r.OwnerID)
	differ("the tag", tag, r.Tag)

	if len(differences) > 0 {
		return fmt.Errorf("%w: %s", ErrIdentity, strings.Join(differences, "; "))
	}

	return nil
}

// Released verifies a statement GitHub signed of a release it holds immutable,
// a sigstore bundle as JSON, over the file with a digest: that its signature
// holds, that its certificate was issued by GitHub's own authority for the name
// GitHub states releases under, that an authority GitHub trusts dated the
// signature while the certificate was valid, and that the statement lists the
// file. It returns the release stated, which is for the caller to hold to the
// one it expects.
//
// Nothing of it is in a public log: GitHub's sigstore keeps none.
func (v *Verifier) Released(ctx context.Context, content []byte, file digest.Digest) (Release, error) {
	material, err := v.gitHub.get(func() (root.TrustedMaterial, error) { return v.Trust.gitHub(ctx) })
	if err != nil {
		return Release{}, err
	}

	var read bundle.Bundle

	if err = read.UnmarshalJSON(content); err != nil {
		return Release{}, fmt.Errorf("%w: not a sigstore bundle: %w", ErrEvidence, err)
	}

	raw, err := hex.DecodeString(file.Hex())
	if err != nil {
		return Release{}, fmt.Errorf("%w: %w", ErrEvidence, err)
	}

	verifier, err := verify.NewVerifier(material, verify.WithSignedTimestamps(1))
	if err != nil {
		return Release{}, fmt.Errorf("%w: %w", ErrTrust, err)
	}

	result, err := verifier.Verify(
		&read,
		verify.NewPolicy(verify.WithArtifactDigest(file.Algorithm(), raw), verify.WithoutIdentitiesUnsafe()),
	)
	if err != nil {
		return Release{}, fmt.Errorf("%w: %w", ErrEvidence, err)
	}

	switch {
	case result.Signature == nil || result.Signature.Certificate == nil:
		return Release{}, fmt.Errorf("%w: it is signed with a key, and no certificate names its holder", ErrIdentity)
	case result.Signature.Certificate.SubjectAlternativeName != releaser:
		// GitHub's authority also signs for the workflows of private
		// repositories: its word for a release is this name's alone.
		return Release{}, fmt.Errorf("%w: it is signed by %q, and GitHub states a release as %q",
			ErrIdentity, result.Signature.Certificate.SubjectAlternativeName, releaser)
	case result.Statement == nil || !strings.HasPrefix(result.Statement.GetPredicateType(), releasePredicate):
		return Release{}, fmt.Errorf("%w: it does not state a release", ErrEvidence)
	}

	stated := result.Statement.GetPredicate().GetFields()

	return Release{
		Repository:   stated["repository"].GetStringValue(),
		RepositoryID: stated["repositoryId"].GetStringValue(),
		OwnerID:      stated["ownerId"].GetStringValue(),
		Tag:          stated["tag"].GetStringValue(),
	}, nil
}
