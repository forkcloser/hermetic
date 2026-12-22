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

// ErrUndated is the error for a later version whose age nothing tells, under
// a cooldown that cannot then be checked.
var ErrUndated = errors.New("nothing tells when the version was published")

// Latest lists the versions a tool's publisher released, and says which one an
// update takes under a cooldown. A tool whose origin lists no versions, or whose
// version cannot be ordered, is [ErrUnlisted].
//
// Versions listed from tags have no date. With no cooldown the latest is taken,
// its Since the zero time; under a cooldown a later one is [ErrUndated], which
// names it: it is taken by name, or not at all.
func (r Resolver) Latest(
	ctx context.Context,
	name string,
	entry manifest.Tool,
	cooldown time.Duration,
) (Latest, error) {
	repo, onGitHub := r.GitHub.Source(entry.Source)
	if !onGitHub && entry.Versions.GitHubTags == "" {
		return Latest{}, fmt.Errorf("%w: hermetic lists no versions of %s; name one: hermetic update %s@<version>",
			ErrUnlisted, r.Origin(entry), name)
	}

	current, ordered := version.Parse(entry.Version)
	if !ordered {
		return Latest{}, fmt.Errorf("%w: hermetic cannot order %s, the version of %s; "+
			"name one: hermetic update %s@<version>", ErrUnlisted, entry.Version, name, name)
	}

	if tagged := entry.Versions.GitHubTags; tagged != "" {
		return r.tagged(ctx, name, entry, current, cooldown)
	}

	releases, err := r.GitHub.Releases(ctx, repo)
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

		if !isVersion || !isOrdered || !parsed.Comparable(current) || release.Prerelease || !parsed.Stable() {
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

// tagged is [Resolver.Latest] for a tool whose versions are a repository's tags.
func (r Resolver) tagged(
	ctx context.Context,
	name string,
	entry manifest.Tool,
	current version.Version,
	cooldown time.Duration,
) (Latest, error) {
	tags, err := r.GitHub.Tags(ctx, entry.Versions.GitHubTags)
	if err != nil {
		return Latest{}, err
	}

	var (
		latest Latest
		take   = current
	)

	for _, tag := range tags {
		written, isVersion := entry.VersionOf(tag)
		parsed, isOrdered := version.Parse(written)

		if isVersion && isOrdered && parsed.Comparable(current) && parsed.Stable() && parsed.Compare(take) > 0 {
			latest.Take, take = &Published{Version: written}, parsed
		}
	}

	if latest.Take != nil && cooldown > 0 {
		return Latest{}, fmt.Errorf(
			"%w: %s is the latest %s tagged, and a tag has no date, so the cooldown of %s for %s cannot be "+
				"checked; to take it: hermetic update %s@%s",
			ErrUndated, latest.Take.Version, entry.Versions.GitHubTags, Period(cooldown), r.Origin(entry),
			name, latest.Take.Version,
		)
	}

	return latest, nil
}
