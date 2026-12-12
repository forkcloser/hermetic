package resolve

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/version"
)

// ErrFreshness is the error for a version that is taken only by a decision
// nobody made: one inside the cooldown, or older than the one locked.
var ErrFreshness = errors.New("the version is not taken without a decision")

// Allowed is the decisions made for one writing of the lock, by tool.
type Allowed struct {
	// Young is the tools whose version is taken inside the cooldown.
	Young map[string]bool
	// Downgrade is the tools whose version is taken though older than the one
	// locked.
	Downgrade map[string]bool
}

// Origin is where a tool's versions come from, as a cooldown names it:
// "github:<owner>/<repository>" for a release of GitHub, "https://<host>"
// otherwise.
func (r Resolver) Origin(entry manifest.Tool) string {
	if repo, onGitHub := r.GitHub.Source(entry.Source); onGitHub {
		return "github:" + repo
	}

	host, _, _ := strings.Cut(strings.TrimPrefix(entry.Source, "https://"), "/")

	return "https://" + host
}

func (r Resolver) now() time.Time {
	if r.Now == nil {
		return time.Now()
	}

	return r.Now()
}

// exchange is the key exchange a tool's hosts are held to.
func exchange(entry manifest.Tool) fetch.KeyExchange {
	if _, optedOut := entry.OptOut[manifest.OptOutTLSPQ]; optedOut {
		return fetch.ClassicalToo
	}

	return fetch.HybridOnly
}

// fresh refuses a version that needs a decision the manifest cannot make: one
// older than the version locked, or published within the cooldown.
func (r Resolver) fresh(
	ctx context.Context,
	name string,
	entry manifest.Tool,
	locked lockfile.Tool,
	cooldown time.Duration,
	allowed Allowed,
) error {
	// The same version described otherwise is no other version.
	if locked.Version == entry.Version {
		return nil
	}

	if locked.Version != "" && !allowed.Downgrade[name] {
		if err := upgrade(name, locked.Version, entry.Version); err != nil {
			return err
		}
	}

	if cooldown == 0 || allowed.Young[name] {
		return nil
	}

	since, dated, err := r.Since(ctx, entry)

	switch {
	case err != nil:
		return fmt.Errorf("%s %s: %w", name, entry.Version, err)
	case !dated:
		origin := r.Origin(entry)

		return fmt.Errorf("%w: hermetic cannot tell when %s published %s %s, and the cooldown is %s; "+
			"to take this version: hermetic update %s@%s; to take any version of it: "+
			"cooldown = { %q = \"0\" } in the manifest",
			ErrFreshness, origin, name, entry.Version, Period(cooldown), name, entry.Version, origin)
	case r.now().Sub(since) < cooldown:
		return fmt.Errorf("%w: %s %s was published %s ago, inside the cooldown of %s; "+
			"it is taken from %s, or now with: hermetic update %s@%s",
			ErrFreshness, name, entry.Version, Period(r.now().Sub(since)), Period(cooldown),
			since.Add(cooldown).UTC().Format(time.RFC3339), name, entry.Version)
	default:
		return nil
	}
}

// Since is the moment from which the release of a tool's version is what it is
// today, and whether its origin is one that says: only a release of GitHub is
// dated.
func (r Resolver) Since(ctx context.Context, entry manifest.Tool) (time.Time, bool, error) {
	repo, onGitHub := r.GitHub.Source(entry.Source)
	if !onGitHub {
		return time.Time{}, false, nil
	}

	release, err := r.GitHub.Release(ctx, repo, entry.Release(), exchange(entry))
	if err != nil {
		return time.Time{}, false, err
	}

	return release.Since, true, nil
}

// Age is how long ago a moment was.
func (r Resolver) Age(since time.Time) time.Duration {
	return r.now().Sub(since)
}

// upgrade refuses a version that is older than the one locked, or that cannot be
// told not to be.
func upgrade(name, locked, wanted string) error {
	from, fromOrdered := version.Parse(locked)
	target, targetOrdered := version.Parse(wanted)

	switch {
	case !fromOrdered || !targetOrdered:
		return fmt.Errorf("%w: %s: hermetic cannot order %s and %s, which is locked, so this may be a downgrade; "+
			"to take it: hermetic update %s@%s --allow-downgrade",
			ErrFreshness, name, wanted, locked, name, wanted)
	case target.Compare(from) < 0:
		return fmt.Errorf("%w: %s %s is older than %s, which is locked; "+
			"to go back to it: hermetic update %s@%s --allow-downgrade",
			ErrFreshness, name, wanted, locked, name, wanted)
	default:
		return nil
	}
}

// Period writes a length of time as people say it: in days from two days on, in
// hours under that, in minutes under an hour.
func Period(length time.Duration) string {
	const day = 24 * time.Hour

	count, unit := int(length/time.Minute), "minute"

	switch {
	case length >= 2*day:
		count, unit = int(length/day), "day"
	case length >= time.Hour:
		count, unit = int(length/time.Hour), "hour"
	}

	if count == 1 {
		return "1 " + unit
	}

	return fmt.Sprintf("%d %ss", count, unit)
}
