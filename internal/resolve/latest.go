package resolve

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/version"
)

// ErrUnlisted is the error for a tool whose versions hermetic cannot list or
// cannot order.
var ErrUnlisted = errors.New("the versions cannot be listed")

// Published is one version a publisher released, and since when it is what it
// is today.
type Published struct {
	Version string
	Since   time.Time
}

// Latest is what updating a tool would take.
type Latest struct {
	// Take is the latest version for general use that is past the cooldown and
	// later than the one the tool is at; nil when there is none.
	Take *Published
	// Waiting is the latest version for general use that is later still and
	// inside the cooldown; nil when there is none.
	Waiting *Published
}

// Latest lists the versions a tool's publisher released, and says which one an
// update takes under a cooldown. A tool whose origin lists no versions, or whose
// version cannot be ordered, is [ErrUnlisted].
func (r Resolver) Latest(
	ctx context.Context,
	name string,
	entry manifest.Tool,
	cooldown time.Duration,
) (Latest, error) {
	repo, onGitHub := r.GitHub.Source(entry.Source)
	if !onGitHub {
		return Latest{}, fmt.Errorf("%w: hermetic lists no versions of %s; name one: hermetic update %s@<version>",
			ErrUnlisted, r.Origin(entry), name)
	}

	current, ordered := version.Parse(entry.Version)
	if !ordered {
		return Latest{}, fmt.Errorf("%w: hermetic cannot order %s, the version of %s; "+
			"name one: hermetic update %s@<version>", ErrUnlisted, entry.Version, name, name)
	}

	releases, err := r.GitHub.Releases(ctx, repo, exchange(entry))
	if err != nil {
		return Latest{}, err
	}

	var (
		latest       Latest
		take, behind = current, current
		now          = r.now()
	)

	for _, release := range releases {
		written, isVersion := entry.VersionOf(release.Tag)
		parsed, isOrdered := version.Parse(written)

		if !isVersion || !isOrdered || release.Prerelease || !parsed.Stable() {
			continue
		}

		found := &Published{Version: written, Since: release.Since}

		switch young := now.Sub(release.Since) < cooldown; {
		case !young && parsed.Compare(take) > 0:
			latest.Take, take = found, parsed
		case young && parsed.Compare(behind) > 0:
			latest.Waiting, behind = found, parsed
		}
	}

	// What waits is of interest only when it is later than what is taken.
	if latest.Waiting != nil && behind.Compare(take) <= 0 {
		latest.Waiting = nil
	}

	return latest, nil
}
