package github_test

import (
	"errors"
	"testing"
	"time"

	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/github"
	"github.com/forkcloser/hermetic/internal/releasetest"
)

func day(of int) time.Time {
	return time.Date(2026, time.March, of, 12, 0, 0, 0, time.UTC)
}

func TestReleases(t *testing.T) {
	t.Parallel()

	served := releasetest.Serve(t, nil)
	served.Publish(t, repository,
		releasetest.Release{Tag: "v3.0.0-rc.1", Published: day(9), Prerelease: true},
		releasetest.Release{Tag: "v2.1.0", Published: day(8), Draft: true},
		releasetest.Release{Tag: "v2.0.0", Published: day(5), Changed: day(7)},
		releasetest.Release{Tag: "v1.0.0", Published: day(1), Changed: day(1).Add(-time.Hour)},
	)

	client := github.Client{Fetch: fetch.New(fetch.Options{Roots: served.Roots}), API: served.URL}

	releases, err := client.Releases(t.Context(), repository, fetch.HybridOnly)
	if err != nil {
		t.Fatal(err)
	}

	// A draft is not a release; a file replaced after the publication dates the
	// release, and one uploaded before it does not.
	want := []github.Release{
		{Tag: "v3.0.0-rc.1", Since: day(9), Prerelease: true},
		{Tag: "v2.0.0", Since: day(7)},
		{Tag: "v1.0.0", Since: day(1)},
	}

	if len(releases) != len(want) {
		t.Fatalf("got %v", releases)
	}

	for index, each := range want {
		if got := releases[index]; got.Tag != each.Tag || !got.Since.Equal(each.Since) ||
			got.Prerelease != each.Prerelease {
			t.Errorf("release %d: got %v, want %v", index, got, each)
		}
	}

	one, err := client.Release(t.Context(), repository, "v2.0.0", fetch.HybridOnly)
	if err != nil || !one.Since.Equal(day(7)) {
		t.Errorf("v2.0.0: got %v, %v", one, err)
	}

	for _, tag := range []string{"v2.1.0", "v9.9.9"} {
		if _, err := client.Release(
			t.Context(),
			repository,
			tag,
			fetch.HybridOnly,
		); !errors.Is(
			err,
			github.ErrNoRelease,
		) {
			t.Errorf("%s: got %v, want ErrNoRelease", tag, err)
		}
	}

	// An answer for another tag is not the release asked for.
	served.Set(
		"/repos/"+repository+"/releases/tags/v1.5.0",
		[]byte(`{"tag_name":"v1.0.0","published_at":"2026-03-01T12:00:00Z"}`),
	)

	if _, err := client.Release(
		t.Context(),
		repository,
		"v1.5.0",
		fetch.HybridOnly,
	); !errors.Is(
		err,
		github.ErrAnswer,
	) {
		t.Errorf("another tag's release: got %v, want ErrAnswer", err)
	}
}

func TestSource(t *testing.T) {
	t.Parallel()

	for address, want := range map[string]string{
		"https://github.com/acme/fmt/releases/download/{tag}/fmt.tar.gz": "acme/fmt",
		"https://github.com/acme/fmt/archive/refs/tags/v1.tar.gz":        "",
		"https://github.com/acme/{name}/releases/download/v1/fmt.tar.gz": "",
		"https://github.com.example.org/acme/fmt/releases/download/v1/f": "",
		"https://example.org/acme/fmt/releases/download/v1/fmt.tar.gz":   "",
	} {
		if got, _ := (github.Client{}).Source(address); got != want {
			t.Errorf("%s: got %q, want %q", address, got, want)
		}
	}

	elsewhere := github.Client{Web: "https://git.example.org"}
	if got, _ := elsewhere.Source("https://git.example.org/acme/fmt/releases/download/v1/f"); got != "acme/fmt" {
		t.Errorf("another GitHub: got %q", got)
	}
}
