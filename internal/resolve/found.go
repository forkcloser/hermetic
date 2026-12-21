package resolve

import (
	"context"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/forkcloser/hermetic/internal/fetch"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
)

// anyRun is what a source's file name holds where the publisher's name is not a
// function of the version: any run of characters.
const anyRun = "*"

// found is the entry with the file of a platform named as its release names it,
// when the entry's source names it with a pattern; any other entry is returned
// as it is. The pattern is matched against the files of the release of GitHub
// the source is in, and exactly one answers to it: none, or several, is
// [ErrDescription], naming them.
func (r Resolver) found(
	ctx context.Context,
	entry manifest.Tool,
	target platform.Platform,
	exchange fetch.Level,
) (manifest.Tool, error) {
	address := entry.Asset(target).URL

	directory, pattern := path.Split(address)
	if !strings.Contains(pattern, anyRun) {
		return entry, nil
	}

	repo, onGitHub := r.GitHub.Source(address)
	if !onGitHub {
		return manifest.Tool{}, fmt.Errorf("%w: %s names its file with a pattern, which is matched against "+
			"the files of a release of GitHub, and it is not one", ErrDescription, address)
	}

	release, err := r.GitHub.Release(ctx, repo, entry.Release(), exchange)
	if err != nil {
		return manifest.Tool{}, err
	}

	var answering []string

	for _, file := range release.Files {
		// The pattern is a file's name: no separator, and a malformed one
		// matches nothing.
		if matched, _ := path.Match(pattern, file); matched {
			answering = append(answering, file)
		}
	}

	slices.Sort(answering)

	switch len(answering) {
	case 0:
		return manifest.Tool{}, fmt.Errorf("%w: no file of the release %s of %s is named %s; it holds %s",
			ErrDescription, release.Tag, repo, pattern, strings.Join(slices.Sorted(slices.Values(release.Files)), ", "))
	case 1:
	default:
		return manifest.Tool{}, fmt.Errorf("%w: %d files of the release %s of %s are named %s: %s",
			ErrDescription, len(answering), release.Tag, repo, pattern, strings.Join(answering, ", "))
	}

	// What differs for the platform is its file, by its name: every address
	// written from the file's own ({url}) is then the one found.
	differs := entry.Platform[target]
	differs.Source = directory + answering[0]

	entry.Platform = maps.Clone(entry.Platform)
	if entry.Platform == nil {
		entry.Platform = map[platform.Platform]manifest.Override{}
	}

	entry.Platform[target] = differs

	return entry, nil
}
