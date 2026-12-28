package github_test

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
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

	client := github.Client{Fetch: newFetch(t, fetch.Options{Roots: served.Roots}), API: served.URL}

	releases, err := client.Releases(t.Context(), repository)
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

	one, err := client.Release(t.Context(), repository, "v2.0.0")
	if err != nil || !one.Since.Equal(day(7)) {
		t.Errorf("v2.0.0: got %v, %v", one, err)
	}

	for _, tag := range []string{"v2.1.0", "v9.9.9"} {
		if _, err := client.Release(
			t.Context(),
			repository,
			tag,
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

// paged answers a listing of count entries as GitHub's API does: the page asked
// for, of as many entries as asked for.
func paged(count int, entry func(number int) string) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		asked := request.URL.Query()

		number, wrong := strconv.Atoi(asked.Get("page"))
		size, wronger := strconv.Atoi(asked.Get("per_page"))

		if wrong != nil || wronger != nil || number < 1 || size < 1 {
			http.Error(writer, "no page asked for", http.StatusBadRequest)

			return
		}

		var entries []string

		for at := (number - 1) * size; at < min(count, number*size); at++ {
			entries = append(entries, entry(at))
		}

		_, _ = fmt.Fprintf(writer, "[%s]", strings.Join(entries, ","))
	}
}

func TestAListingIsReadToItsEnd(t *testing.T) {
	t.Parallel()

	release := func(number int) string {
		return fmt.Sprintf(`{"tag_name":"v1.%d.0","published_at":"2026-03-01T12:00:00Z"}`, number)
	}

	tag := func(number int) string {
		return fmt.Sprintf(`{"name":"v1.%d.0"}`, number)
	}

	// How many entries the repository has, and how many requests list them: a
	// page that is full says nothing of whether another follows.
	for count, requests := range map[int]int{0: 1, 99: 1, 100: 2, 250: 3, 3000: 31} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			t.Parallel()

			served := releasetest.Serve(t, nil)
			served.Handle("/repos/"+repository+"/releases", paged(count, release))
			served.Handle("/repos/"+repository+"/tags", paged(count, tag))

			client := github.Client{Fetch: newFetch(t, fetch.Options{Roots: served.Roots}), API: served.URL}

			releases, err := client.Releases(t.Context(), repository)
			if err != nil || len(releases) != count {
				t.Fatalf("%d releases: got %d, %v", count, len(releases), err)
			}

			if count > 0 && (releases[0].Tag != "v1.0.0" || releases[count-1].Tag != fmt.Sprintf("v1.%d.0", count-1)) {
				t.Errorf("%d releases: from %s to %s", count, releases[0].Tag, releases[count-1].Tag)
			}

			if asked := served.Requests("/repos/" + repository + "/releases"); asked != requests {
				t.Errorf("%d releases: %d requests, want %d", count, asked, requests)
			}

			tags, err := client.Tags(t.Context(), repository)
			if err != nil || len(tags) != count {
				t.Errorf("%d tags: got %d, %v", count, len(tags), err)
			}
		})
	}

	t.Run("more than is listed", func(t *testing.T) {
		t.Parallel()

		served := releasetest.Serve(t, nil)
		served.Handle("/repos/"+repository+"/releases", paged(3001, release))
		served.Handle("/repos/"+repository+"/tags", paged(3001, tag))

		client := github.Client{Fetch: newFetch(t, fetch.Options{Roots: served.Roots}), API: served.URL}

		// A part of the releases is not the releases: one that is not in it
		// would read as one the repository never published.
		releases, err := client.Releases(t.Context(), repository)
		if !errors.Is(err, github.ErrAnswer) || releases != nil ||
			!strings.HasSuffix(err.Error(), repository+" has more than 3000 releases") {
			t.Errorf("3001 releases: got %d, %v", len(releases), err)
		}

		if asked := served.Requests("/repos/" + repository + "/releases"); asked != 31 {
			t.Errorf("3001 releases: %d requests, want 31", asked)
		}

		tags, err := client.Tags(t.Context(), repository)
		if !errors.Is(err, github.ErrAnswer) || tags != nil ||
			!strings.HasSuffix(err.Error(), repository+" has more than 3000 tags") {
			t.Errorf("3001 tags: got %d, %v", len(tags), err)
		}
	})
}
