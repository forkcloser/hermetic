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
	"regexp"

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

// Attestations returns the attestations GitHub holds, in a repository, for the
// file with a digest: each a sigstore bundle, as JSON. None is [ErrNone].
func (c Client) Attestations(
	ctx context.Context,
	repo string,
	file digest.Digest,
	exchange fetch.KeyExchange,
) ([][]byte, error) {
	if !Repository(repo) {
		return nil, fmt.Errorf("%w: %q is not a repository of GitHub", ErrAnswer, repo)
	}

	address := fmt.Sprintf("%s/repos/%s/attestations/%s?per_page=%d", c.API, repo, file, page)

	content, err := c.Fetch.Read(ctx, address, exchange, maxAnswer)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: GitHub holds none in %s for %s", ErrNone, repo, file)
	}

	if err != nil {
		return nil, err
	}

	var answered answer

	if err := json.Unmarshal(content, &answered); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrAnswer, address, err)
	}

	switch {
	case len(answered.Attestations) == 0:
		return nil, fmt.Errorf("%w: GitHub holds none in %s for %s", ErrNone, repo, file)
	case len(answered.Attestations) >= page:
		// A second page is not read, and a part of the attestations is not all
		// of them.
		return nil, fmt.Errorf("%w: %s holds %d attestations or more for %s",
			ErrAnswer, repo, page, file)
	}

	bundles := make([][]byte, 0, len(answered.Attestations))

	for _, each := range answered.Attestations {
		bundle, err := c.bundle(ctx, each.Bundle, each.BundleURL, exchange)
		if err != nil {
			return nil, err
		}

		bundles = append(bundles, bundle)
	}

	return bundles, nil
}

// bundle is one attestation: as GitHub gave it inline, or fetched from where
// GitHub says it is, where it is compressed with snappy.
func (c Client) bundle(
	ctx context.Context,
	inline json.RawMessage,
	address string,
	exchange fetch.KeyExchange,
) ([]byte, error) {
	if len(inline) > 0 && string(inline) != "null" {
		return inline, nil
	}

	if address == "" {
		return nil, fmt.Errorf("%w: an attestation with no bundle and no address of one", ErrAnswer)
	}

	compressed, err := c.Fetch.Read(ctx, address, exchange, maxBundle)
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
