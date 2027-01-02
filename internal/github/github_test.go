package github_test

import (
	"errors"
	"fmt"
	"iter"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/klauspost/compress/snappy"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/github"
	"github.com/forkcloser/hermetic/internal/releasetest"
)

const repository = "acme/fmt"

func path(of digest.Digest) string {
	return "/repos/" + repository + "/attestations/" + of.String()
}

func ask(t *testing.T, served *releasetest.Server, of digest.Digest) ([][]byte, error) {
	t.Helper()

	client := github.Client{Fetch: newFetch(t, fetch.Options{Roots: served.Roots}), API: served.URL}

	return every(client.Attestations(t.Context(), repository, of))
}

// every is the bundles of a sequence, and the error that ended it.
func every(attestations iter.Seq2[[]byte, error]) ([][]byte, error) {
	var bundles [][]byte

	for bundle, err := range attestations {
		if err != nil {
			return bundles, err
		}

		bundles = append(bundles, bundle)
	}

	return bundles, nil
}

// cursored makes a server answer for the attestations of a file with pages of a
// size, each saying where the next is as GitHub does: a link among others, to
// another path than the one first asked, with a cursor.
func cursored(served *releasetest.Server, of digest.Digest, size int, attestations ...string) {
	const after = "/repositories/81234567/attestations/"

	answer := func(writer http.ResponseWriter, request *http.Request) {
		from, _ := strconv.Atoi(request.URL.Query().Get("after"))
		rest := attestations[min(from, len(attestations)):]

		links := `<https://docs.example/api-versions>; rel="deprecation"; type="text/html"`

		if len(rest) > size {
			rest = rest[:size]
			links = fmt.Sprintf(
				`<%s%s%s?per_page=100&after=%d>; rel="next", %s`,
				served.URL,
				after,
				of,
				from+size,
				links,
			)
		}

		writer.Header().Set("Link", links)
		_, _ = writer.Write([]byte(`{"attestations":[` + strings.Join(rest, ",") + `]}`))
	}

	served.Handle(path(of), answer)
	served.Handle(after+of.String(), answer)
}

func TestAttestationsAreReadInlineOrFromWhereGitHubKeepsThem(t *testing.T) {
	t.Parallel()

	file := digest.Of([]byte("a file"))
	served := releasetest.Serve(t, map[string][]byte{
		"/kept/1.json.sn": snappy.Encode(nil, []byte(`{"kept":"elsewhere"}`)),
	})
	served.Set(path(file), []byte(`{"attestations":[
		{"bundle":{"inline":true},"bundle_url":""},
		{"bundle":null,"bundle_url":"`+served.URL+`/kept/1.json.sn"}
	]}`))

	bundles, err := ask(t, served, file)
	if err != nil {
		t.Fatal(err)
	}

	if len(bundles) != 2 || string(bundles[0]) != `{"inline":true}` || string(bundles[1]) != `{"kept":"elsewhere"}` {
		t.Errorf("got %q", bundles)
	}
}

func TestAttestationsRefuses(t *testing.T) {
	t.Parallel()

	file := digest.Of([]byte("a file"))

	// A compressed bundle that says it is a gigabyte long, in five bytes.
	claims := []byte{0x80, 0x80, 0x80, 0x80, 0x04}

	for name, test := range map[string]struct {
		answer string
		kept   []byte
		want   error
	}{
		"a file GitHub does not know": {answer: "", want: github.ErrNone},
		"an empty list":               {answer: `{"attestations":[]}`, want: github.ErrNone},
		"what is not JSON":            {answer: `<html>`, want: github.ErrAnswer},
		"an attestation with no bundle": {
			answer: `{"attestations":[{"bundle":null,"bundle_url":""}]}`, want: github.ErrAnswer,
		},
		"a bundle that claims a length it is not held to": {
			answer: `{"attestations":[{"bundle":null,"bundle_url":"KEPT"}]}`, kept: claims, want: github.ErrAnswer,
		},
		"a bundle that does not decompress": {
			answer: `{"attestations":[{"bundle":null,"bundle_url":"KEPT"}]}`,
			kept:   []byte{0x05, 0xff, 0xff}, want: github.ErrAnswer,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			served := releasetest.Serve(t, map[string][]byte{"/kept": test.kept})
			if test.answer != "" {
				served.Set(path(file), []byte(strings.Replace(test.answer, "KEPT", served.URL+"/kept", 1)))
			}

			if _, err := ask(t, served, file); !errors.Is(err, test.want) {
				t.Fatalf("got %v, want %v", err, test.want)
			}
		})
	}

	served := releasetest.Serve(t, nil)
	client := github.Client{Fetch: newFetch(t, fetch.Options{Roots: served.Roots}), API: served.URL}

	if _, err := every(client.Attestations(t.Context(), "acme/fmt/../../x", file)); !errors.Is(
		err, github.ErrAnswer,
	) {
		t.Fatalf("got %v, want a repository refused", err)
	}
}

// A file that is the same bytes in many releases has an attestation for each:
// all of them are what GitHub holds, a page after the other.
func TestAttestationsAreReadToTheEndOfTheirListing(t *testing.T) {
	t.Parallel()

	file := digest.Of([]byte("a file"))

	for _, count := range []int{99, 100, 101, 250, 300} {
		attestations := make([]string, count)
		for number := range attestations {
			attestations[number] = fmt.Sprintf(`{"bundle":{"number":%d}}`, number)
		}

		served := releasetest.Serve(t, nil)
		cursored(served, file, 100, attestations...)

		bundles, err := ask(t, served, file)
		if err != nil || len(bundles) != count {
			t.Fatalf("of %d: got %d, %v", count, len(bundles), err)
		}

		for number, bundle := range bundles {
			if want := fmt.Sprintf(`{"number":%d}`, number); string(bundle) != want {
				t.Fatalf("of %d: bundle %d is %s", count, number, bundle)
			}
		}
	}
}

// An attestation is asked for when its reader comes to it, and a page when the
// one before it is read: what a reader stops before is not fetched, nor held.
func TestAnAttestationIsReadWhenItsReaderComesToIt(t *testing.T) {
	t.Parallel()

	file := digest.Of([]byte("a file"))
	served := releasetest.Serve(t, map[string][]byte{
		"/kept/0": snappy.Encode(nil, []byte(`{"number":0}`)),
		"/kept/1": snappy.Encode(nil, []byte(`{"number":1}`)),
		"/kept/2": snappy.Encode(nil, []byte(`{"number":2}`)),
	})
	cursored(served, file, 2,
		`{"bundle_url":"`+served.URL+`/kept/0"}`,
		`{"bundle_url":"`+served.URL+`/kept/1"}`,
		`{"bundle_url":"`+served.URL+`/kept/2"}`,
	)

	client := github.Client{Fetch: newFetch(t, fetch.Options{Roots: served.Roots}), API: served.URL}
	asked := func() [4]int {
		return [4]int{
			served.Requests("/kept/0"), served.Requests("/kept/1"), served.Requests("/kept/2"),
			served.Requests("/repositories/81234567/attestations/" + file.String()),
		}
	}

	read := 0

	for bundle, err := range client.Attestations(t.Context(), repository, file) {
		if err != nil {
			t.Fatal(err)
		}

		if want := fmt.Sprintf(`{"number":%d}`, read); string(bundle) != want {
			t.Fatalf("bundle %d is %s", read, bundle)
		}

		// Of the first page, the first alone; then the second, and no other page.
		if got, want := asked(), [4]int{1, read, 0, 0}; got != want {
			t.Fatalf("at bundle %d, asked %v; want %v", read, got, want)
		}

		read++
		if read == 2 {
			break
		}
	}

	if got, want := asked(), [4]int{1, 1, 0, 0}; read != 2 || got != want {
		t.Errorf("read %d, asked %v; want 2 and %v", read, got, want)
	}
}

// What was read of a listing that fails is not the listing: the failure is
// what its reader gets, after what came before it. A page that names its next
// one elsewhere than GitHub's API is no answer of GitHub's, and nothing of it
// is read.
func TestAListingOfAttestationsThatFailsIsNotReadAsItsEnd(t *testing.T) {
	t.Parallel()

	file := digest.Of([]byte("a file"))
	one := `{"bundle":{"number":0}}`

	for title, test := range map[string]struct {
		next string
		read int
		want error
	}{
		"a next page GitHub has not":      {next: "API/repos/acme/fmt/gone", read: 1, want: fetch.ErrStatus},
		"a next page that is not JSON":    {next: "API/not-json", read: 1, want: github.ErrAnswer},
		"a next page at another host":     {next: "https://other.example/repos/acme/fmt/attestations", want: github.ErrAnswer},
		"a next page at a host that adds": {next: "API.other.example/attestations", want: github.ErrAnswer},
		"a next page over http":           {next: "http://api.example/attestations", want: github.ErrAnswer},
		// A listing that never ends is read for thirty pages, and no more.
		"a next page that is itself": {next: "API/loop", read: 30, want: github.ErrAnswer},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			served := releasetest.Serve(t, map[string][]byte{"/not-json": []byte("<html>")})
			next := strings.Replace(test.next, "API", served.URL, 1)
			page := func(writer http.ResponseWriter, _ *http.Request) {
				writer.Header().Set("Link", `<`+next+`>; rel="next"`)
				_, _ = writer.Write([]byte(`{"attestations":[` + one + `]}`))
			}

			served.Handle(path(file), page)
			served.Handle("/loop", page)

			bundles, err := ask(t, served, file)
			if !errors.Is(err, test.want) || errors.Is(err, github.ErrNone) || len(bundles) != test.read {
				t.Fatalf("got %d, %v; want %d, then %v", len(bundles), err, test.read, test.want)
			}

			if looped := served.Requests("/loop"); test.next == "API/loop" && looped != 29 {
				t.Errorf("asked the page that names itself %d times", looped)
			}
		})
	}
}

// newFetch is a client, or the end of the test.
func newFetch(t *testing.T, options fetch.Options) *fetch.Client {
	t.Helper()

	client, err := fetch.New(options)
	if err != nil {
		t.Fatal(err)
	}

	return client
}
