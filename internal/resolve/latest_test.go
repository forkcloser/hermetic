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
