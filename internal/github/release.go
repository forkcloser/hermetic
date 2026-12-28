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
	// Files is the names of its files.
	Files []string
}

// Described is a repository as GitHub knows it.
type Described struct {
	// Name is owner/repository, as GitHub writes it today.
	Name string
	// ID and OwnerID are GitHub's numbers for it and for its owner, which a
	// rename or a new owner of the name does not keep.
	ID, OwnerID int64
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
	Name    string    `json:"name"`
	Updated time.Time `json:"updated_at"` //nolint:tagliatelle // GitHub's name.
}

// described is a repository as GitHub's API gives it.
type described struct {
	ID    int64  `json:"id"`
	Name  string `json:"full_name"` //nolint:tagliatelle // GitHub's name.
	Owner owner  `json:"owner"`
}

type owner struct {
	ID int64 `json:"id"`
}

// published is the release as this package gives it, and whether it is one: a
// draft is nobody's release yet.
func (r release) published() (Release, bool) {
	if r.Draft || r.Tag == "" || r.Published.IsZero() {
		return Release{}, false
	}

	since := r.Published

	var files []string

	// A file replaced after the publication makes the release as young as the
	// file: its date is otherwise the one thing of a release that never moves.
	for _, each := range r.Assets {
		if each.Updated.After(since) {
			since = each.Updated
		}

		if each.Name != "" {
			files = append(files, each.Name)
		}
	}

	return Release{Tag: r.Tag, Since: since, Prerelease: r.Prerelease, Files: files}, true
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
func (c Client) Release(ctx context.Context, repo, tag string) (Release, error) {
	if !Repository(repo) {
		return Release{}, fmt.Errorf("%w: %q is not a repository of GitHub", ErrAnswer, repo)
	}

	address := fmt.Sprintf("%s/repos/%s/releases/tags/%s", c.API, repo, url.PathEscape(tag))

	content, err := c.Fetch.Read(ctx, address, maxAnswer)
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

// Releases returns a repository's published releases, every one, the latest
// created first.
func (c Client) Releases(ctx context.Context, repo string) ([]Release, error) {
	if !Repository(repo) {
		return nil, fmt.Errorf("%w: %q is not a repository of GitHub", ErrAnswer, repo)
	}

	answered, err := every[release](ctx, c, repo, "releases")
	if err != nil {
		return nil, err
	}

	releases := make([]Release, 0, len(answered))

	for _, each := range answered {
		if found, isPublished := each.published(); isPublished {
			releases = append(releases, found)
		}
	}

	return releases, nil
}

// Tags returns the names of a repository's tags, every one. GitHub says nothing
// of when a tag was made: a tag's commit carries the date its author gave it.
func (c Client) Tags(ctx context.Context, repo string) ([]string, error) {
	if !Repository(repo) {
		return nil, fmt.Errorf("%w: %q is not a repository of GitHub", ErrAnswer, repo)
	}

	answered, err := every[struct {
		Name string `json:"name"`
	}](ctx, c, repo, "tags")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: GitHub has no repository %s", ErrNoRelease, repo)
	}

	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(answered))

	for _, each := range answered {
		names = append(names, each.Name)
	}

	return names, nil
}

// listedPages is how many pages of a listing are read: a repository with more
// is one hermetic does not list.
const listedPages = 30

// every reads a listing of a repository, "releases" or "tags", to its end. A
// part of a listing is never returned as the listing: what it lacks would read
// as what the repository does not have.
func every[T any](ctx context.Context, client Client, repo, listing string) ([]T, error) {
	var all []T

	for number := 1; ; number++ {
		address := fmt.Sprintf("%s/repos/%s/%s?per_page=%d&page=%d", client.API, repo, listing, page, number)

		content, err := client.Fetch.Read(ctx, address, maxAnswer)
		if err != nil {
			return nil, err
		}

		var answered []T

		if err := json.Unmarshal(content, &answered); err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrAnswer, address, err)
		}

		// A last page that is full says nothing of what follows it: the next
		// one does.
		if number > listedPages && len(answered) > 0 {
			return nil, fmt.Errorf("%w: %s has more than %d %s", ErrAnswer, repo, listedPages*page, listing)
		}

		all = append(all, answered...)

		if len(answered) < page {
			return all, nil
		}
	}
}

// Describe returns what GitHub knows a repository as: its name today and the
// numbers that identify it. A name that was another repository's before answers
// with that one's, under its new name.
func (c Client) Describe(ctx context.Context, repo string) (Described, error) {
	if !Repository(repo) {
		return Described{}, fmt.Errorf("%w: %q is not a repository of GitHub", ErrAnswer, repo)
	}

	address := fmt.Sprintf("%s/repos/%s", c.API, repo)

	content, err := c.Fetch.Read(ctx, address, maxAnswer)
	if errors.Is(err, fs.ErrNotExist) {
		return Described{}, fmt.Errorf("%w: GitHub has no repository %s", ErrNoRelease, repo)
	}

	if err != nil {
		return Described{}, err
	}

	var answered described

	if err := json.Unmarshal(content, &answered); err != nil {
		return Described{}, fmt.Errorf("%w: %s: %w", ErrAnswer, address, err)
	}

	if answered.ID <= 0 || answered.Owner.ID <= 0 || !Repository(answered.Name) {
		return Described{}, fmt.Errorf("%w: %s names no repository", ErrAnswer, address)
	}

	return Described{Name: answered.Name, ID: answered.ID, OwnerID: answered.Owner.ID}, nil
}

// Download is where this GitHub serves a file of a release of a repository.
func (c Client) Download(repo, tag, file string) string {
	web := c.Web
	if web == "" {
		web = Web
	}

	return web + "/" + repo + "/releases/download/" + tag + "/" + file
}
