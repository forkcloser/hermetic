package resolve_test

import (
	"errors"
	"testing"
	"time"

	"github.com/forkcloser/hermetic/internal/releasetest"
	"github.com/forkcloser/hermetic/internal/resolve"
)

func TestLatest(t *testing.T) {
	t.Parallel()

	rigged := newDated(t,
		releasetest.Release{Tag: "v2.0.0-rc.1", Published: at(2)},
		releasetest.Release{Tag: "v1.9.0", Published: at(2), Prerelease: true},
		releasetest.Release{Tag: "v1.8.0", Published: at(19)},
		releasetest.Release{Tag: "v1.7.0", Published: at(18)},
		releasetest.Release{Tag: "v1.6.0", Published: at(10)},
		releasetest.Release{Tag: "fmt-1.6.5", Published: at(2)},
		releasetest.Release{Tag: "v1.5.0", Published: at(1)},
	)

	const cooldown = 3 * 24 * time.Hour

	latest, err := rigged.resolver.Latest(t.Context(), "fmt", rigged.at(t, "1.5.0").Tools["fmt"], cooldown)
	if err != nil {
		t.Fatal(err)
	}

	if latest.Take == nil || latest.Take.Version != "1.6.0" || !latest.Take.Since.Equal(at(10)) {
		t.Errorf("taken: %+v, want 1.6.0", latest.Take)
	}

	if latest.Waiting == nil || latest.Waiting.Version != "1.8.0" {
		t.Errorf("waiting: %+v, want 1.8.0", latest.Waiting)
	}

	// With no cooldown, the latest for general use; at the latest, nothing.
	latest, err = rigged.resolver.Latest(t.Context(), "fmt", rigged.at(t, "1.5.0").Tools["fmt"], 0)
	if err != nil || latest.Take == nil || latest.Take.Version != "1.8.0" || latest.Waiting != nil {
		t.Errorf("no cooldown: %+v, %v", latest, err)
	}

	latest, err = rigged.resolver.Latest(t.Context(), "fmt", rigged.at(t, "1.8.0").Tools["fmt"], 0)
	if err != nil || latest.Take != nil || latest.Waiting != nil {
		t.Errorf("at the latest: %+v, %v", latest, err)
	}

	if _, err := rigged.resolver.Latest(t.Context(), "fmt", rigged.at(t, "nightly").Tools["fmt"], 0); !errors.Is(
		err, resolve.ErrUnlisted,
	) {
		t.Errorf("a version that is not ordered: %v", err)
	}

	plain := newRig(t)

	if _, err := plain.resolver.Latest(t.Context(), "fmt", plain.manifestFor(t).Tools["fmt"], 0); !errors.Is(
		err, resolve.ErrUnlisted,
	) {
		t.Errorf("an origin that lists nothing: %v", err)
	}
}

// A version with a word among its numbers moves to a later one with the same
// word at the same place, and to no other.
func TestLatestAmongVersionsWithWords(t *testing.T) {
	t.Parallel()

	rigged := newDated(t,
		releasetest.Release{Tag: "v2.58.0", Published: at(18)},
		releasetest.Release{Tag: "v2.58.0.linux.1", Published: at(18)},
		releasetest.Release{Tag: "v2.57.0.windows.1", Published: at(18)},
		releasetest.Release{Tag: "v2.56.1.windows.10", Published: at(10)},
		releasetest.Release{Tag: "v2.56.1.windows.2", Published: at(2)},
		releasetest.Release{Tag: "v2.56.1.windows.1", Published: at(1)},
	)

	entry := rigged.at(t, "2.56.1.windows.1").Tools["fmt"]

	latest, err := rigged.resolver.Latest(t.Context(), "fmt", entry, 0)
	if err != nil || latest.Take == nil || latest.Take.Version != "2.57.0.windows.1" || latest.Waiting != nil {
		t.Errorf("no cooldown: %+v, %v; want 2.57.0.windows.1", latest, err)
	}

	latest, err = rigged.resolver.Latest(t.Context(), "fmt", entry, 3*24*time.Hour)
	if err != nil || latest.Take == nil || latest.Take.Version != "2.56.1.windows.10" ||
		latest.Waiting == nil || latest.Waiting.Version != "2.57.0.windows.1" {
		t.Errorf("a cooldown: %+v, %v; want 2.56.1.windows.10, and 2.57.0.windows.1 waiting", latest, err)
	}

	// From numbers alone, a version with a word is not a later one.
	latest, err = rigged.resolver.Latest(t.Context(), "fmt", rigged.at(t, "2.56.0").Tools["fmt"], 0)
	if err != nil || latest.Take == nil || latest.Take.Version != "2.58.0" {
		t.Errorf("from numbers alone: %+v, %v; want 2.58.0", latest, err)
	}
}

// So does one with a word against a number: a patch level moves to a later
// patch level, and a release candidate never to the release.
func TestLatestAmongVersionsWithAWordAgainstANumber(t *testing.T) {
	t.Parallel()

	rigged := newDated(t,
		releasetest.Release{Tag: "v10.8", Published: at(18)},
		releasetest.Release{Tag: "v10.8rc1", Published: at(18)},
		releasetest.Release{Tag: "v10.7p1", Published: at(18)},
		releasetest.Release{Tag: "v10.6p2", Published: at(2)},
		releasetest.Release{Tag: "v10.6p1", Published: at(1)},
	)

	for from, want := range map[string]string{"10.6p1": "10.7p1", "10.6": "10.8"} {
		latest, err := rigged.resolver.Latest(t.Context(), "fmt", rigged.at(t, from).Tools["fmt"], 0)
		if err != nil || latest.Take == nil || latest.Take.Version != want {
			t.Errorf("from %s: %+v, %v; want %s", from, latest, err, want)
		}
	}

	latest, err := rigged.resolver.Latest(t.Context(), "fmt", rigged.at(t, "10.8rc1").Tools["fmt"], 0)
	if err != nil || latest.Take != nil {
		t.Errorf("from 10.8rc1: %+v, %v; want nothing later", latest, err)
	}
}

// A tool at a version that is not for general use is told of the latest later
// one of that kind, which no update takes: a publisher's dates and revisions
// read as pre-releases, and so does every release of one that marks them all.
func TestLatestOfAVersionNotForGeneralUseNamesTheNextOfItsKind(t *testing.T) {
	t.Parallel()

	for title, scene := range map[string]struct {
		releases                []releasetest.Release
		from                    string
		cooldown                time.Duration
		take, waits, next, held string
	}{
		"dates": {
			releases: []releasetest.Release{
				{Tag: "v2026-12-01", Published: at(3)},
				{Tag: "v2026-11-01", Published: at(2)},
				{Tag: "v2026-10-01", Published: at(1)},
				{Tag: "v2025-12-01", Published: at(1)},
			},
			from: "2026-10-01", next: "2026-12-01",
		},
		"revisions": {
			releases: []releasetest.Release{
				{Tag: "v1.2.3-1", Published: at(1)},
				{Tag: "v1.2.4-1", Published: at(3)},
				{Tag: "v1.2.3-2", Published: at(2)},
			},
			from: "1.2.3-1", next: "1.2.4-1",
		},
		"every release marked a pre-release": {
			releases: []releasetest.Release{
				{Tag: "v1.6.0", Published: at(2), Prerelease: true},
				{Tag: "v1.5.0", Published: at(1), Prerelease: true},
			},
			from: "1.5.0", next: "1.6.0",
		},
		"the latest of its kind": {
			releases: []releasetest.Release{
				{Tag: "v2026-10-01", Published: at(1)},
				{Tag: "v2026-09-01", Published: at(1)},
			},
			from: "2026-10-01",
		},
		"a later version for general use is what is taken": {
			releases: []releasetest.Release{
				{Tag: "v2.1.0-rc.1", Published: at(3)},
				{Tag: "v2.0.0", Published: at(2)},
				{Tag: "v2.0.0-rc.1", Published: at(1)},
			},
			from: "2.0.0-rc.1", take: "2.0.0",
		},
		"a later version for general use waits, and is what is said": {
			releases: []releasetest.Release{
				{Tag: "v2.1.0-rc.1", Published: at(19)},
				{Tag: "v2.0.0", Published: at(19)},
				{Tag: "v2.0.0-rc.1", Published: at(1)},
			},
			from: "2.0.0-rc.1", cooldown: 3 * 24 * time.Hour, waits: "2.0.0",
		},
		"a later one inside the cooldown is not the one named": {
			releases: []releasetest.Release{
				{Tag: "v2026-12-01", Published: at(19)},
				{Tag: "v2026-11-01", Published: at(10)},
				{Tag: "v2026-10-01", Published: at(1)},
			},
			from: "2026-10-01", cooldown: 3 * 24 * time.Hour, next: "2026-11-01", held: "2026-12-01",
		},
		"every later one inside the cooldown": {
			releases: []releasetest.Release{
				{Tag: "v1.6.0", Published: at(19), Prerelease: true},
				{Tag: "v1.5.0", Published: at(1), Prerelease: true},
			},
			from: "1.5.0", cooldown: 3 * 24 * time.Hour, held: "1.6.0",
		},
		"one inside the cooldown that the one named is later than": {
			releases: []releasetest.Release{
				{Tag: "v2026-12-01", Published: at(10)},
				{Tag: "v2026-11-01", Published: at(19)},
				{Tag: "v2026-10-01", Published: at(1)},
			},
			from: "2026-10-01", cooldown: 3 * 24 * time.Hour, next: "2026-12-01",
		},
		"a version for general use is told of none": {
			releases: []releasetest.Release{
				{Tag: "v2.0.0-rc.1", Published: at(3)},
				{Tag: "v1.9.0", Published: at(2), Prerelease: true},
				{Tag: "v1.8.0", Published: at(1)},
			},
			from: "1.8.0",
		},
	} {
		rigged := newDated(t, scene.releases...)

		latest, err := rigged.resolver.Latest(t.Context(), "fmt", rigged.at(t, scene.from).Tools["fmt"], scene.cooldown)
		if err != nil {
			t.Errorf("%s: %v", title, err)

			continue
		}

		said := func(published *resolve.Published) string {
			if published == nil {
				return ""
			}

			return published.Version
		}

		got := [4]string{said(latest.Take), said(latest.Waiting), said(latest.Later), said(latest.LaterWaiting)}
		if want := [4]string{scene.take, scene.waits, scene.next, scene.held}; got != want {
			t.Errorf("%s, from %s: takes, waits for, is told of and of one that waits %q; want %q",
				title, scene.from, got, want)
		}
	}
}
