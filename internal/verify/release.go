package verify

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"go.farcloser.world/trust/sigstore"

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
	gitHubs, err := v.gitHub.get(func() (sigstore.Authority, error) { return v.Trust.gitHub(ctx) })
	if err != nil {
		return Release{}, err
	}

	stated, err := signed(gitHubs, content, file, func(signer sigstore.Signer) error {
		// GitHub's authority also signs for the workflows of private
		// repositories: its word for a release is this name's alone.
		if signer.Subject != releaser {
			return fmt.Errorf("%w: it is signed by %q, and GitHub states a release as %q",
				ErrIdentity, signer.Subject, releaser)
		}

		return nil
	})
	if err != nil {
		return Release{}, err
	}

	if !strings.HasPrefix(stated.Type, releasePredicate) {
		return Release{}, fmt.Errorf("%w: it does not state a release", ErrEvidence)
	}

	var release struct {
		Repository   string `json:"repository"`
		RepositoryID string `json:"repositoryId"`
		OwnerID      string `json:"ownerId"`
		Tag          string `json:"tag"`
	}

	if err = json.Unmarshal(stated.Predicate, &release); err != nil {
		return Release{}, fmt.Errorf("%w: what it states of the release is not read: %w", ErrEvidence, err)
	}

	return Release{
		Repository: release.Repository, RepositoryID: release.RepositoryID,
		OwnerID: release.OwnerID, Tag: release.Tag,
	}, nil
}
