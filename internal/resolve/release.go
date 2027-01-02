package resolve

import (
	"context"
	"errors"
	"fmt"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/manifest"
)

// released verifies that GitHub states the file is one of the release tagged
// tag, of the repository the entry names: a statement GitHub makes of a release
// it holds immutable, and keeps with the attestations of the file. Those of the
// repository's workflows are kept there too, and are not held against the file.
func (r Resolver) released(
	ctx context.Context,
	from manifest.Released,
	tag string,
	blob digest.Digest,
) error {
	var refused []error

	for bundle, err := range r.GitHub.Attestations(ctx, from.Repository, blob) {
		if err != nil {
			return err
		}

		stated, err := r.Verify.Released(ctx, bundle, blob)
		if err == nil {
			err = stated.Of(from.Repository, from.ID, from.OwnerID, tag)
		}

		if err == nil {
			return nil
		}

		refused = append(refused, err)
	}

	return fmt.Errorf("of the %d GitHub holds for %s in %s, none states it is of the release %s: %w",
		len(refused), blob, from.Repository, tag, errors.Join(refused...))
}
