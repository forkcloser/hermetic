// Package github reads what hermetic needs of GitHub: the attestations GitHub
// holds for a file, by the file's digest, and a repository's releases, with the
// date of each.
//
// What it returns is what GitHub answered and nothing more: an attestation is
// evidence only once it is verified, which is not done here.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"regexp"
	"strings"

	"github.com/klauspost/compress/snappy"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/fetch"
)

const (
	// API is where GitHub answers.
	API = "https://api.github.com"
	// Host is the host of [API], the one a credential for GitHub is presented to.
	Host = "api.github.com"

	// page is how many attestations are asked for at once, the most GitHub
	// gives.
	page = 100
	// The longest answer, and the longest attestation, read.
	maxAnswer = 32 << 20
	maxBundle = 16 << 20
)

var (
	// ErrNone is the error for a file GitHub holds no attestation of.
	ErrNone = errors.New("no attestation")
	// ErrAnswer is the error for an answer that is not what GitHub's API
	// describes.
	ErrAnswer = errors.New("unexpected answer from GitHub")

	repository = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+$`)
)

// Client asks GitHub.
type Client struct {
	// Fetch makes the requests.
	Fetch *fetch.Client
	// API is where GitHub answers: [API], unless GitHub is somewhere else.
	API string
	// Web is where that GitHub serves a release's files: [Web] when empty.
	Web string
}

// Repository reports whether name is an owner and a repository, as GitHub writes
// them.
func Repository(name string) bool {
	return repository.MatchString(name)
}

// answer is what GitHub says of a digest.
type answer struct {
	Attestations []held `json:"attestations"`
}

// held is one attestation GitHub holds.
type held struct {
	// Bundle is the attestation itself, or null when GitHub serves it from
	// BundleURL, compressed.
	Bundle    json.RawMessage `json:"bundle"`
	BundleURL string          `json:"bundle_url"` //nolint:tagliatelle // GitHub's name.
}

// Attestations is the attestations GitHub holds, in a repository, for the file
// with a digest: each a sigstore bundle, as JSON, read when the sequence comes
// to it, so that one is held at a time. None is [ErrNone]. An error is the last
// of the sequence.
//
// The listing is read to its end, a page after the other. What was read of it
// is not the listing: a caller that stops at an error has not seen what GitHub
// holds.
func (c Client) Attestations(ctx context.Context, repo string, file digest.Digest) iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		found := 0

		for listed, err := range c.listed(ctx, repo, file) {
			if err != nil {
				yield(nil, err)

				return
			}

			for _, each := range listed {
				bundle, err := c.bundle(ctx, each.Bundle, each.BundleURL)
				if !yield(bundle, err) || err != nil {
					return
				}

				found++
			}
		}

		if found == 0 {
			yield(nil, fmt.Errorf("%w: GitHub holds none in %s for %s", ErrNone, repo, file))
		}
	}
}

// listed is the pages of the attestations of a file, each asked for when the
// one before it is read, and as many as a listing has ([listedPages]). A file
// GitHub knows nothing of has none.
func (c Client) listed(ctx context.Context, repo string, file digest.Digest) iter.Seq2[[]held, error] {
	return func(yield func([]held, error) bool) {
		if !Repository(repo) {
			yield(nil, fmt.Errorf("%w: %q is not a repository of GitHub", ErrAnswer, repo))

			return
		}

		address := fmt.Sprintf("%s/repos/%s/attestations/%s?per_page=%d", c.API, repo, file, page)

		for number := 1; address != ""; number++ {
			if number > listedPages {
				yield(nil, fmt.Errorf("%w: %s holds more than %d attestations for %s",
					ErrAnswer, repo, listedPages*page, file))

				return
			}

			listed, next, err := c.pageAt(ctx, address)

			// GitHub answers so for a file it holds nothing for. A page after
			// the first that is not there is a listing that failed.
			if errors.Is(err, fs.ErrNotExist) && number == 1 {
				return
			}

			if !yield(listed, err) || err != nil {
				return
			}

			address = next
		}
	}
}

// pageAt reads one page of the attestations of a file, and where GitHub says
// the next one is: an address of its API, or the listing is refused.
func (c Client) pageAt(ctx context.Context, address string) ([]held, string, error) {
	content, next, err := c.Fetch.Page(ctx, address, maxAnswer)
	if err != nil {
		return nil, "", err
	}

	var answered answer

	if err := json.Unmarshal(content, &answered); err != nil {
		return nil, "", fmt.Errorf("%w: %s: %w", ErrAnswer, address, err)
	}

	// The credential for GitHub goes where its API is, and a page names the
	// next: it is not followed anywhere else.
	if next != "" && !strings.HasPrefix(next, c.API+"/") {
		return nil, "", fmt.Errorf("%w: %s says its next page is at %q, which is not of %s",
			ErrAnswer, address, next, c.API)
	}

	return answered.Attestations, next, nil
}

// bundle is one attestation: as GitHub gave it inline, or fetched from where
// GitHub says it is, where it is compressed with snappy.
func (c Client) bundle(
	ctx context.Context,
	inline json.RawMessage,
	address string,
) ([]byte, error) {
	if len(inline) > 0 && string(inline) != "null" {
		return inline, nil
	}

	if address == "" {
		return nil, fmt.Errorf("%w: an attestation with no bundle and no address of one", ErrAnswer)
	}

	compressed, err := c.Fetch.Read(ctx, address, maxBundle)
	if err != nil {
		return nil, err
	}

	// The length is the file's own claim: it is held to the limit before
	// anything is allocated for it.
	length, err := snappy.DecodedLen(compressed)
	if err != nil || length > maxBundle {
		return nil, fmt.Errorf("%w: an attestation that does not decompress within %d bytes", ErrAnswer, maxBundle)
	}

	bundle, err := snappy.Decode(nil, compressed)
	if err != nil {
		return nil, fmt.Errorf("%w: an attestation that does not decompress: %w", ErrAnswer, err)
	}

	return bundle, nil
}
