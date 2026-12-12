package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"strings"
	"time"

	"github.com/forkcloser/hermetic/internal/fetch"
)

// Web is where GitHub serves its pages and a release's files.
const Web = "https://github.com"

// ErrNoRelease is the error for a tag a repository has no published release of.
var ErrNoRelease = errors.New("no such release")

// Release is a published release of a repository.
type Release struct {
	// Tag is the release's tag.
	Tag string
	// Since is the moment from which the release is what it is today: the later
	// of its publication and of the last change to any of its files.
	Since time.Time
	// Prerelease is whether the publisher marks it as not for general use.
	Prerelease bool
}

// release and file are a release as GitHub's API gives it.
type release struct {
	Tag        string    `json:"tag_name"` //nolint:tagliatelle // GitHub's name.
	Draft      bool      `json:"draft"`
	Prerelease bool      `json:"prerelease"`
	Published  time.Time `json:"published_at"` //nolint:tagliatelle // GitHub's name.
	Assets     []file    `json:"assets"`
}

type file struct {
	Updated time.Time `json:"updated_at"` //nolint:tagliatelle // GitHub's name.
}

// published is the release as this package gives it, and whether it is one: a
// draft is nobody's release yet.
func (r release) published() (Release, bool) {
	if r.Draft || r.Tag == "" || r.Published.IsZero() {
		return Release{}, false
	}

	since := r.Published

	// A file replaced after the publication makes the release as young as the
	// file: its date is otherwise the one thing of a release that never moves.
	for _, each := range r.Assets {
		if each.Updated.After(since) {
			since = each.Updated
		}
	}

	return Release{Tag: r.Tag, Since: since, Prerelease: r.Prerelease}, true
}

// Source reports whether address is a file of a release of this GitHub, and of
// which repository: "https://github.com/<owner>/<repository>/releases/download/…".
func (c Client) Source(address string) (string, bool) {
	web := c.Web
	if web == "" {
		web = Web
	}

	rest, found := strings.CutPrefix(address, web+"/")
	if !found {
		return "", false
	}

	owner, rest, _ := strings.Cut(rest, "/")
	name, rest, _ := strings.Cut(rest, "/")
	repo := owner + "/" + name

	if !strings.HasPrefix(rest, "releases/download/") || !Repository(repo) {
		return "", false
	}

	return repo, true
}

// Release returns a repository's release of a tag. None published is
// [ErrNoRelease].
func (c Client) Release(ctx context.Context, repo, tag string, exchange fetch.KeyExchange) (Release, error) {
	if !Repository(repo) {
		return Release{}, fmt.Errorf("%w: %q is not a repository of GitHub", ErrAnswer, repo)
	}

	address := fmt.Sprintf("%s/repos/%s/releases/tags/%s", c.API, repo, url.PathEscape(tag))

	content, err := c.Fetch.Read(ctx, address, exchange, maxAnswer)
	if errors.Is(err, fs.ErrNotExist) {
		return Release{}, fmt.Errorf("%w: %s has published none of %s", ErrNoRelease, repo, tag)
	}

	if err != nil {
		return Release{}, err
	}

	var answered release

	if err := json.Unmarshal(content, &answered); err != nil {
		return Release{}, fmt.Errorf("%w: %s: %w", ErrAnswer, address, err)
	}

	found, isPublished := answered.published()

	switch {
	case !isPublished:
		return Release{}, fmt.Errorf("%w: %s has published none of %s", ErrNoRelease, repo, tag)
	case found.Tag != tag:
		return Release{}, fmt.Errorf("%w: %s answers for %s with the release of %s", ErrAnswer, repo, tag, found.Tag)
	}

	return found, nil
}

// Releases returns a repository's published releases, the latest created first:
// the hundred latest, and no more.
func (c Client) Releases(ctx context.Context, repo string, exchange fetch.KeyExchange) ([]Release, error) {
	if !Repository(repo) {
		return nil, fmt.Errorf("%w: %q is not a repository of GitHub", ErrAnswer, repo)
	}

	address := fmt.Sprintf("%s/repos/%s/releases?per_page=%d", c.API, repo, page)

	content, err := c.Fetch.Read(ctx, address, exchange, maxAnswer)
	if err != nil {
		return nil, err
	}

	var answered []release

	if err := json.Unmarshal(content, &answered); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrAnswer, address, err)
	}

	releases := make([]Release, 0, len(answered))

	for _, each := range answered {
		if found, isPublished := each.published(); isPublished {
			releases = append(releases, found)
		}
	}

	return releases, nil
}
