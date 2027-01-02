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
	// Later is the latest version that is later than the one the tool is at
	// and, like it, not for general use: a pre-release by its name or by its
	// publisher's word. It is past the cooldown, or has no date: its Since is
	// then the zero time. It is set when nothing is taken and nothing waits,
	// and is never taken: whoever is at such a version names the next one.
	Later *Published
	// LaterWaiting is to Later what Waiting is to Take: the latest such
	// version that is later still and inside the cooldown.
	LaterWaiting *Published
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
		ahead        = earlyFrom(current)
	)

	for _, release := range releases {
		ahead.see(entry, release.Tag, release.Prerelease, release.Since, now.Sub(release.Since) < cooldown)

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

	latest.Later, latest.LaterWaiting = ahead.told(latest)

	return latest, nil
}

// early is what the versions a publisher lists say to a tool at a version that
// is not for general use: whether it is at one, by its name or by the mark of
// its own release, and the latest later ones of that kind, past the cooldown
// and inside it.
type early struct {
	is                 bool
	from, last, behind version.Version
	passed, held       *Published
}

// earlyFrom is what a tool at the version current starts from.
func earlyFrom(current version.Version) early {
	return early{is: !current.Stable(), from: current, last: current, behind: current}
}

// see takes one listed version: the tag it is listed under, whether its
// publisher marked it a pre-release, since when it is published, and whether
// that is inside the cooldown.
func (e *early) see(entry manifest.Tool, tag string, marked bool, since time.Time, young bool) {
	written, isVersion := entry.VersionOf(tag)
	parsed, isOrdered := version.Parse(written)

	switch {
	case !isVersion || !isOrdered || !parsed.Comparable(e.from) || (!marked && parsed.Stable()):
	case written == entry.Version:
		e.is = true
	case !young && parsed.Compare(e.last) > 0:
		e.passed, e.last = &Published{Version: written, Since: since}, parsed
	case young && parsed.Compare(e.behind) > 0:
		e.held, e.behind = &Published{Version: written, Since: since}, parsed
	}
}

// told is the versions such a tool is told of, the one past the cooldown and
// the one that waits later still: none when it is at a version for general
// use, or when one is taken or waits.
func (e *early) told(latest Latest) (later, waiting *Published) {
	if !e.is || latest.Take != nil || latest.Waiting != nil {
		return nil, nil
	}

	if e.behind.Compare(e.last) <= 0 {
		return e.passed, nil
	}

	return e.passed, e.held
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
		ahead  = earlyFrom(current)
	)

	for _, tag := range tags {
		// A tag has no date: what it is told of says so under a cooldown.
		ahead.see(entry, tag, false, time.Time{}, false)

		written, isVersion := entry.VersionOf(tag)
		parsed, isOrdered := version.Parse(written)

		if isVersion && isOrdered && parsed.Comparable(current) && parsed.Stable() && parsed.Compare(take) > 0 {
			latest.Take, take = &Published{Version: written}, parsed
		}
	}

	latest.Later, _ = ahead.told(latest)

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
