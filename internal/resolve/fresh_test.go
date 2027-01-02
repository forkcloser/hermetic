package resolve_test

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/github"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/releasetest"
	"github.com/forkcloser/hermetic/internal/resolve"
	"github.com/forkcloser/hermetic/internal/store"
	"github.com/forkcloser/hermetic/internal/store/storetest"
)

const forge = "acme/fmt"

func at(day int) time.Time {
	return time.Date(2026, time.March, day, 12, 0, 0, 0, time.UTC)
}

// dated is a publisher that is GitHub too, with releases of one tool, and a
// resolver whose clock the test holds.
type dated struct {
	publisher *releasetest.Server
	resolver  resolve.Resolver
	now       *time.Time
}

func newDated(t *testing.T, releases ...releasetest.Release) dated {
	t.Helper()

	publisher := releasetest.Serve(t, nil)
	publisher.Publish(t, forge, releases...)

	for _, release := range releases {
		publisher.Set("/"+forge+"/releases/download/"+release.Tag+"/fmt", []byte("fmt "+release.Tag))
	}

	base := t.TempDir()
	storetest.Writable(t, base)

	held, err := store.Open(store.Places{
		Trees: filepath.Join(
			base,
			"store",
		),
		Blobs: filepath.Join(base, "store"),
	}, store.Limits{})
	if err != nil {
		t.Fatal(err)
	}

	now := at(20)
	client := newFetch(t, fetch.Options{Roots: publisher.Roots})

	return dated{
		publisher: publisher, now: &now,
		resolver: resolve.Resolver{
			Store: held, Fetch: client, Report: func(string) {}, Now: func() time.Time { return now },
			GitHub: github.Client{Fetch: client, API: publisher.URL, Web: publisher.URL},
		},
	}
}

// at is a manifest of the tool at a version, with lines before its table.
func (d dated) at(t *testing.T, version string, lines ...string) manifest.Manifest {
	t.Helper()

	parsed, err := manifest.Parse([]byte(`schema = 1
platforms = ["linux/amd64"]
` + strings.Join(lines, "\n") + `
[tools.fmt]
source = "` + d.publisher.URL + `/` + forge + `/releases/download/{tag}/fmt"
version = "` + version + `"
tag = "v{version}"
unpack = "none"
provides = { fmt = "fmt" }
opt-out.authenticity = "not signed"
`))
	if err != nil {
		t.Fatal(err)
	}

	return parsed
}

func TestAVersionInsideTheCooldownNeedsADecision(t *testing.T) {
	t.Parallel()

	rigged := newDated(t, releasetest.Release{Tag: "v1.5.0", Published: at(18)})
	young := rigged.at(t, "1.5.0")

	_, err := rigged.resolver.Lock(t.Context(), young, lockfile.Lock{}, resolve.Allowed{})
	if !errors.Is(err, resolve.ErrFreshness) ||
		!strings.Contains(err.Error(), "published 2 days ago, inside the cooldown of 3 days") ||
		!strings.Contains(err.Error(), "taken from 2026-03-21T12:00:00Z") ||
		!strings.Contains(err.Error(), "hermetic update fmt@1.5.0") {
		t.Fatalf("a version two days old: got %v", err)
	}

	if asked := rigged.publisher.Requests("/" + forge + "/releases/download/v1.5.0/fmt"); asked != 0 {
		t.Errorf("the file of a version not taken was asked for %d times", asked)
	}

	// The decision, made; a cooldown the manifest shortens; the cooldown, over.
	if _, err := rigged.resolver.Lock(t.Context(), young, lockfile.Lock{},
		resolve.Allowed{Young: map[string]bool{"fmt": true}}); err != nil {
		t.Errorf("allowed: %v", err)
	}

	for _, line := range []string{`cooldown = { default = "1d" }`, `cooldown = { "github:acme/*" = "0" }`} {
		if _, err := rigged.resolver.Lock(t.Context(), rigged.at(t, "1.5.0", line), lockfile.Lock{},
			resolve.Allowed{}); err != nil {
			t.Errorf("%s: %v", line, err)
		}
	}

	*rigged.now = at(21)

	if _, err := rigged.resolver.Lock(t.Context(), young, lockfile.Lock{}, resolve.Allowed{}); err != nil {
		t.Errorf("three days on: %v", err)
	}
}

func TestAReleaseIsAsYoungAsItsLastFile(t *testing.T) {
	t.Parallel()

	rigged := newDated(t, releasetest.Release{Tag: "v1.5.0", Published: at(1), Changed: at(19)})

	_, err := rigged.resolver.Lock(t.Context(), rigged.at(t, "1.5.0"), lockfile.Lock{}, resolve.Allowed{})
	if !errors.Is(err, resolve.ErrFreshness) {
		t.Fatalf("a file replaced yesterday in an old release: got %v", err)
	}
}

func TestAVersionWithNoReleaseIsRefused(t *testing.T) {
	t.Parallel()

	rigged := newDated(t, releasetest.Release{Tag: "v1.5.0", Published: at(1)})
	rigged.publisher.Set("/"+forge+"/releases/download/v1.6.0/fmt", []byte("fmt, of no release"))

	_, err := rigged.resolver.Lock(t.Context(), rigged.at(t, "1.6.0"), lockfile.Lock{}, resolve.Allowed{})
	if !errors.Is(err, github.ErrNoRelease) {
		t.Fatalf("got %v", err)
	}
}

func TestAnOlderVersionNeedsADecision(t *testing.T) {
	t.Parallel()

	rigged := newDated(t,
		releasetest.Release{Tag: "v1.5.0", Published: at(1)},
		releasetest.Release{Tag: "v1.4.0", Published: at(1)},
		releasetest.Release{Tag: "vnightly", Published: at(1)},
		releasetest.Release{Tag: "v1.6.0.windows.1", Published: at(1)},
		releasetest.Release{Tag: "v1.5p1", Published: at(1)},
		releasetest.Release{Tag: "v1.5p2", Published: at(1)},
		releasetest.Release{Tag: "v1.6rc1", Published: at(1)},
	)

	locked, err := rigged.resolver.Lock(t.Context(), rigged.at(t, "1.5.0"), lockfile.Lock{}, resolve.Allowed{})
	if err != nil {
		t.Fatal(err)
	}

	for version, want := range map[string]string{
		"1.4.0":   "fmt 1.4.0 is older than 1.5.0, which is locked",
		"nightly": "cannot order nightly and 1.5.0",
		// Later by its numbers, and nothing says what its word makes of it.
		"1.6.0.windows.1": "cannot order 1.6.0.windows.1 and 1.5.0",
		"1.5p1":           "cannot order 1.5p1 and 1.5.0",
		"1.6rc1":          "cannot order 1.6rc1 and 1.5.0",
	} {
		_, err := rigged.resolver.Lock(t.Context(), rigged.at(t, version), locked, resolve.Allowed{})
		if !errors.Is(err, resolve.ErrFreshness) || !strings.Contains(err.Error(), want) ||
			!strings.Contains(err.Error(), "hermetic update --allow-downgrade fmt@"+version) {
			t.Errorf("%s: got %v", version, err)
		}

		back, err := rigged.resolver.Lock(t.Context(), rigged.at(t, version), locked,
			resolve.Allowed{Downgrade: map[string]bool{"fmt": true}})
		if err != nil || back.Tools["fmt"].Version != version {
			t.Errorf("%s, allowed: got %v, %v", version, back.Tools["fmt"].Version, err)
		}
	}
}

// A word against a number is ordered among the versions that have it there:
// the later is taken with no decision, and the earlier needs one.
func TestAVersionWithAWordAgainstANumberIsOrderedAmongItsOwn(t *testing.T) {
	t.Parallel()

	rigged := newDated(t,
		releasetest.Release{Tag: "v1.5p1", Published: at(1)},
		releasetest.Release{Tag: "v1.5p2", Published: at(1)},
		releasetest.Release{Tag: "v1.6p1", Published: at(1)},
		releasetest.Release{Tag: "v1.5rc3", Published: at(1)},
	)

	locked, err := rigged.resolver.Lock(t.Context(), rigged.at(t, "1.5p2"), lockfile.Lock{}, resolve.Allowed{})
	if err != nil {
		t.Fatal(err)
	}

	later, err := rigged.resolver.Lock(t.Context(), rigged.at(t, "1.6p1"), locked, resolve.Allowed{})
	if err != nil || later.Tools["fmt"].Version != "1.6p1" {
		t.Errorf("1.6p1 after 1.5p2: got %v, %v", later.Tools["fmt"].Version, err)
	}

	for version, want := range map[string]string{
		"1.5p1":  "fmt 1.5p1 is older than 1.5p2, which is locked",
		"1.5rc3": "cannot order 1.5rc3 and 1.5p2",
	} {
		_, err := rigged.resolver.Lock(t.Context(), rigged.at(t, version), locked, resolve.Allowed{})
		if !errors.Is(err, resolve.ErrFreshness) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v", version, err)
		}
	}
}

func TestTheSameVersionDescribedOtherwiseNeedsNone(t *testing.T) {
	t.Parallel()

	rigged := newDated(t, releasetest.Release{Tag: "v1.5.0", Published: at(1)})

	locked, err := rigged.resolver.Lock(t.Context(), rigged.at(t, "1.5.0"), lockfile.Lock{}, resolve.Allowed{})
	if err != nil {
		t.Fatal(err)
	}

	// Yesterday's file would make the release young, were it asked about.
	rigged.publisher.Publish(t, forge, releasetest.Release{Tag: "v1.5.0", Published: at(1), Changed: at(19)})

	described := rigged.at(t, "1.5.0", `path = ["{project}/bin"]`)
	entry := described.Tools["fmt"]
	entry.OptOut = map[string]string{manifest.OptOutAuthenticity: "x"}
	described.Tools["fmt"] = entry

	if _, err := rigged.resolver.Lock(t.Context(), described, locked, resolve.Allowed{}); err != nil {
		t.Errorf("got %v", err)
	}
}

func TestAnOriginThatDatesNothingNeedsADecision(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	origin := rigged.publisher.URL

	_, err := rigged.resolver.Lock(
		t.Context(), rigged.manifestFor(t, `cooldown = { default = "0" }`, ``), lockfile.Lock{}, resolve.Allowed{},
	)
	if !errors.Is(err, resolve.ErrFreshness) ||
		!strings.Contains(err.Error(), "cannot tell when "+origin+" published fmt v1.4.2") ||
		!strings.Contains(err.Error(), `cooldown = { "`+origin+`" = "0" }`) {
		t.Fatalf("got %v", err)
	}

	// Both tools wait, and the command that takes one would be refused for the
	// other: they are refused together, before anything is fetched.
	if !strings.Contains(err.Error(), "published query v0.9.0") ||
		!strings.Contains(err.Error(), "hermetic update fmt@v1.4.2 query@v0.9.0") || len(*rigged.reported) != 0 {
		t.Errorf("two versions that wait: got %v, having reported %v", err, *rigged.reported)
	}

	_, err = rigged.resolver.Lock(
		t.Context(), rigged.manifestFor(t, `cooldown = { default = "0" }`, ``), lockfile.Lock{},
		resolve.Allowed{Young: map[string]bool{"fmt": true}},
	)
	if !errors.Is(err, resolve.ErrFreshness) || strings.Contains(err.Error(), "versions wait") ||
		!strings.Contains(err.Error(), "to take this version: hermetic update query@v0.9.0") {
		t.Errorf("one version that waits: got %v", err)
	}

	named := rigged.manifestFor(t, `cooldown = { default = "0" }`, `cooldown = { "`+origin+`" = "0" }`)

	if _, err := rigged.resolver.Lock(t.Context(), named, lockfile.Lock{}, resolve.Allowed{}); err != nil {
		t.Errorf("with the origin's cooldown at none: %v", err)
	}
}

func TestPeriod(t *testing.T) {
	t.Parallel()

	for length, want := range map[time.Duration]string{
		30 * time.Second: "0 minutes", time.Minute: "1 minute", 59 * time.Minute: "59 minutes",
		time.Hour: "1 hour", 47 * time.Hour: "47 hours", 48 * time.Hour: "2 days", 72 * time.Hour: "3 days",
	} {
		if got := resolve.Period(length); got != want {
			t.Errorf("%s: got %q, want %q", length, got, want)
		}
	}
}

// An entry described otherwise is resolved again at the version locked, and a
// publisher that serves another file there since is not taken at its word.
func TestAFileReplacedAtTheVersionLockedNeedsADecision(t *testing.T) {
	t.Parallel()

	rigged := newDated(t, releasetest.Release{Tag: "v1.5.0", Published: at(1)})
	file := "/" + forge + "/releases/download/v1.5.0/fmt"

	locked, err := rigged.resolver.Lock(t.Context(), rigged.at(t, "1.5.0"), lockfile.Lock{}, resolve.Allowed{})
	if err != nil {
		t.Fatal(err)
	}

	target := platformNamed(t, "linux/amd64")
	first := locked.Tools["fmt"].Assets[target].Digest

	// The entry says something more of the same file: its lock is stale.
	described := rigged.at(t, "1.5.0")
	entry := described.Tools["fmt"]
	entry.OutsideLinks = []string{"dev/fd"}
	described.Tools["fmt"] = entry

	again, err := rigged.resolver.Lock(t.Context(), described, locked, resolve.Allowed{})
	if err != nil || again.Tools["fmt"].Assets[target].Digest != first {
		t.Fatalf("the same file, described otherwise: %v", err)
	}

	rigged.publisher.Set(file, []byte("other bytes"))

	_, err = rigged.resolver.Lock(t.Context(), described, locked, resolve.Allowed{})
	if !errors.Is(err, resolve.ErrReplaced) || !strings.Contains(err.Error(), first.String()) ||
		!strings.Contains(err.Error(), "hermetic update --allow-replaced fmt@1.5.0") {
		t.Fatalf("another file at the version locked: got %v", err)
	}

	// A lock that is current is kept, and asks the publisher nothing.
	kept, err := rigged.resolver.Lock(t.Context(), rigged.at(t, "1.5.0"), locked, resolve.Allowed{})
	if err != nil || kept.Tools["fmt"].Assets[target].Digest != first {
		t.Errorf("a current lock: %v", err)
	}

	// The decision made, the file served now is the one locked, stale or not.
	for title, from := range map[string]manifest.Manifest{"stale": described, "current": rigged.at(t, "1.5.0")} {
		taken, err := rigged.resolver.Lock(t.Context(), from, locked,
			resolve.Allowed{Replaced: map[string]bool{"fmt": true}})
		if err != nil || taken.Tools["fmt"].Assets[target].Digest == first {
			t.Errorf("%s, allowed: %v", title, err)
		}
	}
}

// The file locked for a version is the one a lock written again must find for
// a platform, whatever address serves it now: a publisher that puts other
// bytes under another name of the release, or an entry that takes the version
// from elsewhere, gives another file than the version that was locked.
func TestAnotherFileOfTheVersionLockedUnderAnotherAddressNeedsADecision(t *testing.T) {
	t.Parallel()

	rigged := newDated(t, releasetest.Release{Tag: "v1.5.0", Published: at(1)})
	file := "/" + forge + "/releases/download/v1.5.0/fmt"

	locked, err := rigged.resolver.Lock(t.Context(), rigged.at(t, "1.5.0"), lockfile.Lock{}, resolve.Allowed{})
	if err != nil {
		t.Fatal(err)
	}

	target := platformNamed(t, "linux/amd64")
	first := locked.Tools["fmt"].Assets[target]

	// from is the manifest whose entry takes the version from another address.
	from := func(suffix string) manifest.Manifest {
		moved := rigged.at(t, "1.5.0")
		entry := moved.Tools["fmt"]
		entry.Source += suffix
		// A file that is not unpacked keeps its name.
		entry.Provides = map[string]string{"fmt": "fmt" + suffix}
		moved.Tools["fmt"] = entry

		return moved
	}

	rigged.publisher.Set(file+"-renamed", []byte("fmt v1.5.0"))
	rigged.publisher.Set(file+"-other", []byte("other bytes"))

	same, err := rigged.resolver.Lock(t.Context(), from("-renamed"), locked, resolve.Allowed{})
	if err != nil || same.Tools["fmt"].Assets[target].Digest != first.Digest {
		t.Fatalf("the same bytes under another address: %v", err)
	}

	_, err = rigged.resolver.Lock(t.Context(), from("-other"), locked, resolve.Allowed{})
	if !errors.Is(err, resolve.ErrReplaced) || !strings.Contains(err.Error(), first.Digest.String()) ||
		!strings.Contains(err.Error(), "from "+first.URL+";") || !strings.Contains(err.Error(), file+"-other is ") ||
		!strings.Contains(err.Error(), "hermetic update --allow-replaced fmt@1.5.0") {
		t.Fatalf("other bytes under another address, at the version locked: got %v", err)
	}

	taken, err := rigged.resolver.Lock(t.Context(), from("-other"), locked,
		resolve.Allowed{Replaced: map[string]bool{"fmt": true}})
	if err != nil || taken.Tools["fmt"].Assets[target].Digest == first.Digest {
		t.Errorf("allowed: %v", err)
	}

	// A platform the lock held no file for has none to be held to.
	wider := from("-other")
	wider.Platforms = []platform.Platform{platformNamed(t, "linux/arm64")}

	if _, err := rigged.resolver.Lock(t.Context(), wider, locked, resolve.Allowed{}); err != nil {
		t.Errorf("a platform the lock did not hold: %v", err)
	}
}

// A package with no version is the file at its address: an entry edited to
// another address takes another file, and no version was locked that a
// decision could be made for.
func TestAPackageWithNoVersionMovedToAnotherAddressIsAnotherFile(t *testing.T) {
	t.Parallel()

	rigged := newDated(t)
	rigged.publisher.Set("/words/words.txt", []byte("words"))
	rigged.publisher.Set("/words/others.txt", []byte("other words"))

	at := func(file string) manifest.Manifest {
		parsed, err := manifest.Parse([]byte(`schema = 1
platforms = ["linux/amd64"]
cooldown = { default = "0" }

[artifacts.words]
source = "` + rigged.publisher.URL + `/words/` + file + `"
opt-out.authenticity = "not signed"
`))
		if err != nil {
			t.Fatal(err)
		}

		return parsed
	}

	locked, err := rigged.resolver.Lock(t.Context(), at("words.txt"), lockfile.Lock{}, resolve.Allowed{})
	if err != nil {
		t.Fatal(err)
	}

	moved, err := rigged.resolver.Lock(t.Context(), at("others.txt"), locked, resolve.Allowed{})
	if err != nil || moved.Artifacts["words"].Asset.Digest == locked.Artifacts["words"].Asset.Digest {
		t.Errorf("an artifact with no version, moved to another address: %v", err)
	}
}
