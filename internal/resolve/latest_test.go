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
