package github_test

import (
	"errors"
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

	return client.Attestations(t.Context(), repository, of, fetch.Hybrid)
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
		"a full page, which may not be all of them": {
			answer: `{"attestations":[` + strings.TrimSuffix(strings.Repeat(`{"bundle":{}},`, 100), ",") + `]}`,
			want:   github.ErrAnswer,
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

	if _, err := client.Attestations(t.Context(), "acme/fmt/../../x", file, fetch.Hybrid); !errors.Is(
		err, github.ErrAnswer,
	) {
		t.Fatalf("got %v, want a repository refused", err)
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
