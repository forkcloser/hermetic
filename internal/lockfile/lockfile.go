// Package lockfile reads and writes a project's lock, the file in which hermetic
// writes what it resolved for the manifest: for each tool and platform, the exact
// file, its digest and size, how it unpacks, and where in what it unpacks to
// each name it provides is.
//
// The lock holds answers, not patterns: installing and running read it and
// compute nothing. People do not edit it; [Lock.Render] writes it whole, in one
// canonical form.
//
//	schema = 1
//
//	[tools.fmt]
//	version = "v1.4.2"
//	decision = "sha256:…"
//	evidence = ["attestation"]
//	provenance = true
//
//	[tools.fmt.platforms."linux/amd64"]
//	url = "https://example.org/fmt/v1.4.2/fmt_linux_amd64.tar.gz"
//	digest = "sha256:…"
//	size = 5361664
//	unpack = "tar.gz"
//	provides = { fmt = "fmt_linux_amd64/bin/fmt" }
//
//	[artifacts.corpus]
//	version = "2026.10"
//	decision = "sha256:…"
//	url = "https://example.org/corpus-2026.10.tar.zst"
//	digest = "sha256:…"
//	size = 73400320
//	unpack = "tar.zst"
package lockfile

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	toml "go.farcloser.world/toml"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/drawn"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/store"
)

const (
	// File is the lock's name, beside the manifest.
	File = "hermetic.lock"
	// Schema is the format this package reads and writes.
	Schema = 1
)

var (
	// ErrInvalid is the error for a lock that is not one this package wrote.
	ErrInvalid = errors.New("invalid lock")
	// ErrStale is the error for a lock that was not resolved for the manifest
	// it is checked against.
	ErrStale = errors.New("the lock is stale")
)

// Lock is a project's lock, valid as a whole.
type Lock struct {
	// Tools is what was resolved, by tool.
	Tools map[string]Tool
	// Artifacts is what was resolved, by artifact.
	Artifacts map[string]Artifact
}

// Artifact is what was resolved for one artifact: one file, the same on every
// platform.
type Artifact struct {
	// Version is the version resolved, or empty for an artifact that has none.
	Version string
	// Decision, Evidence and Provenance are as a [Tool]'s.
	Decision   digest.Digest
	Evidence   []string
	Provenance bool
	// Asset is the file; it provides nothing.
	Asset Asset
}

// Resolves reports whether what was locked is what an entry of the manifest
// decides today.
func (a Artifact) Resolves(entry manifest.Tool) bool {
	return a.Decision == entry.Decision() && a.Version == entry.Version
}

// Tool is what was resolved for one tool.
type Tool struct {
	// Version is the version resolved.
	Version string
	// Decision is the [manifest.Tool.Decision] this was resolved for.
	Decision digest.Digest
	// Evidence is the kinds of evidence that were verified, for every platform,
	// when the tool was resolved; none when its entry gives authenticity up.
	Evidence []string
	// Provenance is whether that evidence says, for every platform, how the
	// file was built: by which workflow, from which source.
	Provenance bool
	// Assets is the tool's file, by platform.
	Assets map[platform.Platform]Asset
}

// Asset is a tool's file for one platform.
type Asset struct {
	// URL is where the publisher serves the file.
	URL string
	// Digest and Size are the file's.
	Digest digest.Digest
	Size   int64
	// Unpack is how the file becomes a tree.
	Unpack store.Format
	// Provides maps each name the tool is run by to its path in the tree.
	Provides map[string]string
	// OutsideLinks is the symbolic links of the file, by their path, that the
	// tree holds though they point out of it.
	OutsideLinks []string
}

// Resolves reports whether what was locked is what an entry of the manifest
// decides today, for every one of platforms.
func (t Tool) Resolves(entry manifest.Tool, platforms []platform.Platform) bool {
	if t.Decision != entry.Decision() || t.Version != entry.Version {
		return false
	}

	for _, target := range platforms {
		if _, resolved := t.Assets[target]; !resolved {
			return false
		}
	}

	return true
}

// file, tool and asset are the lock as TOML holds it.
type file struct {
	Schema    int                 `toml:"schema"`
	Tools     map[string]tool     `toml:"tools"`
	Artifacts map[string]artifact `toml:"artifacts"`
}

type artifact struct {
	Version    string        `toml:"version"`
	Decision   digest.Digest `toml:"decision"`
	Evidence   []string      `toml:"evidence"`
	Provenance bool          `toml:"provenance"`
	URL        string        `toml:"url"`
	Digest     digest.Digest `toml:"digest"`
	Size       int64         `toml:"size"`
	Unpack     string        `toml:"unpack"`
}

type tool struct {
	Version    string           `toml:"version"`
	Decision   digest.Digest    `toml:"decision"`
	Evidence   []string         `toml:"evidence"`
	Provenance bool             `toml:"provenance"`
	Platforms  map[string]asset `toml:"platforms"`
}

type asset struct {
	URL      string            `toml:"url"`
	Digest   digest.Digest     `toml:"digest"`
	Size     int64             `toml:"size"`
	Unpack   string            `toml:"unpack"`
	Provides map[string]string `toml:"provides"`
	Outside  []string          `toml:"outside-links"`
}

var providedName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

// Parse reads a lock. What it returns is valid: every digest, platform, format
// and path in it can be used without checking it again.
func Parse(content []byte) (Lock, error) {
	var read file

	// The reader names a key as the document writes it, whatever it holds.
	if err := toml.Decode(content, &read); err != nil {
		return Lock{}, fmt.Errorf("%w: %w", ErrInvalid, drawn.Error(err))
	}

	if read.Schema != Schema {
		return Lock{}, fmt.Errorf("%w: its schema is %d, and this hermetic reads %d", ErrInvalid, read.Schema, Schema)
	}

	if err := checkText(content); err != nil {
		return Lock{}, err
	}

	parsed := Lock{Tools: map[string]Tool{}, Artifacts: map[string]Artifact{}}

	for name, entry := range read.Tools {
		checked, err := checkTool(name, entry)
		if err != nil {
			return Lock{}, err
		}

		parsed.Tools[name] = checked
	}

	for name, entry := range read.Artifacts {
		checked, err := checkArtifact(name, entry)
		if err != nil {
			return Lock{}, err
		}

		parsed.Artifacts[name] = checked
	}

	return parsed, nil
}

// checkText refuses a lock one of whose keys or strings holds a character that
// draws nothing. A lock is a file of the project as its manifest is, written
// by whoever wrote that, and what it says is written to a terminal as it is.
//
// It reads the document as written and not as [Parse] holds it, so that a key
// added to the format is checked without being named here.
func checkText(content []byte) error {
	var written map[string]any

	if err := toml.Decode(content, &written); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, drawn.Error(err))
	}

	if err := drawn.Document(written); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	return nil
}

// checkArtifact checks one artifact's entry.
func checkArtifact(name string, entry artifact) (Artifact, error) {
	where := "artifacts." + name

	if entry.Decision.IsZero() {
		return Artifact{}, fmt.Errorf("%w: %s has no decision", ErrInvalid, where)
	}

	if err := checkEvidence(where, entry.Evidence, entry.Provenance); err != nil {
		return Artifact{}, err
	}

	found, err := checkAsset(asset{
		URL: entry.URL, Digest: entry.Digest, Size: entry.Size, Unpack: entry.Unpack,
	}, where, false)
	if err != nil {
		return Artifact{}, err
	}

	return Artifact{
		Version: entry.Version, Decision: entry.Decision,
		Evidence: entry.Evidence, Provenance: entry.Provenance, Asset: found,
	}, nil
}

// checkEvidence checks what an entry says was verified.
func checkEvidence(where string, evidence []string, provenance bool) error {
	for _, kind := range evidence {
		if !slices.Contains(manifest.Kinds(), kind) {
			return fmt.Errorf("%w: %s: %q is not a kind of evidence", ErrInvalid, where, kind)
		}
	}

	if provenance && len(evidence) == 0 {
		return fmt.Errorf("%w: %s has provenance and no evidence", ErrInvalid, where)
	}

	return nil
}

// checkTool checks one tool's entry.
func checkTool(name string, entry tool) (Tool, error) {
	if entry.Version == "" || entry.Decision.IsZero() {
		return Tool{}, fmt.Errorf("%w: tools.%s has no version or no decision", ErrInvalid, name)
	}

	if err := checkEvidence("tools."+name, entry.Evidence, entry.Provenance); err != nil {
		return Tool{}, err
	}

	assets := map[platform.Platform]Asset{}

	for target, found := range entry.Platforms {
		checked, err := checkAsset(found, "tools."+name+", "+target, true)
		if err != nil {
			return Tool{}, err
		}

		parsedTarget, err := platform.Parse(target)
		if err != nil {
			return Tool{}, fmt.Errorf("%w: tools.%s: %w", ErrInvalid, name, err)
		}

		assets[parsedTarget] = checked
	}

	return Tool{
		Version: entry.Version, Decision: entry.Decision,
		Evidence: entry.Evidence, Provenance: entry.Provenance, Assets: assets,
	}, nil
}

// checkAsset checks one file's entry; where names it in an error. A tool's
// provides something to run, and an artifact's nothing.
func checkAsset(found asset, where string, runs bool) (Asset, error) {
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s: %s", ErrInvalid, where, fmt.Sprintf(format, args...))
	}

	format := store.Format(found.Unpack)

	if _, err := FileName(found.URL); err != nil {
		return Asset{}, invalid("url = %q is not an https URL of a file", found.URL)
	}

	switch {
	case found.Digest.IsZero():
		return Asset{}, invalid("digest is required")
	case found.Size <= 0:
		return Asset{}, invalid("size = %d is not a file's size", found.Size)
	case !format.Known():
		return Asset{}, invalid("unpack = %q is not a format hermetic unpacks", found.Unpack)
	case runs != (len(found.Provides) > 0):
		return Asset{}, invalid("a tool provides something to run, and nothing else does")
	}

	for name, target := range found.Provides {
		switch {
		case !providedName.MatchString(name):
			return Asset{}, invalid("provides: %q is not a command's name", name)
		case target == "" || strings.Contains(target, `\`) || path.IsAbs(target) || path.Clean(target) != target ||
			target == ".." || strings.HasPrefix(target, "../"):
			return Asset{}, invalid("provides.%s = %q is not a path inside the tree", name, target)
		}
	}

	for _, link := range found.Outside {
		if link == "" || strings.Contains(link, `\`) || path.Clean(link) != link ||
			path.IsAbs(link) || link == ".." || strings.HasPrefix(link, "../") {
			return Asset{}, invalid("outside-links: %q is not a path inside the tree", link)
		}
	}

	return Asset{
		URL: found.URL, Digest: found.Digest, Size: found.Size,
		Unpack: format, Provides: found.Provides, OutsideLinks: found.Outside,
	}, nil
}

// Tree is the name of the tree the store unpacks the file to, see [store.Key]:
// the store's own name for it, which no lock holds.
func (a Asset) Tree() digest.Digest {
	// An asset names a file: [Parse] refuses one that does not.
	file, _ := FileName(a.URL)

	return store.Key(a.Digest, a.Unpack, file, a.OutsideLinks...)
}

// FileName is the name of the file an https URL serves: the last segment of its
// path. A URL that is not https, or that names no file, is [ErrInvalid].
func FileName(address string) (string, error) {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return "", fmt.Errorf("%w: %q is not an https URL", ErrInvalid, address)
	}

	name := path.Base(parsed.Path)
	if name == "." || name == "/" {
		return "", fmt.Errorf("%w: %q names no file", ErrInvalid, address)
	}

	return name, nil
}

// Check reports whether the lock was resolved for the manifest: every tool of
// the manifest is in it, for the decision the manifest makes today and for every
// platform of the manifest, and it holds no other tool. Otherwise the error is
// [ErrStale], naming each tool at fault and what resolves it.
func (l Lock) Check(against manifest.Manifest) error {
	var stale []string

	for _, name := range slices.Sorted(maps.Keys(against.Tools)) {
		wanted := against.Tools[name]
		locked, found := l.Tools[name]

		switch {
		case !found:
			stale = append(stale, name+" is not in the lock")
		case locked.Decision != wanted.Decision() || locked.Version != wanted.Version:
			stale = append(stale, name+" changed in the manifest since it was locked")
		default:
			for _, target := range wanted.For(against.Platforms) {
				if _, resolved := locked.Assets[target]; !resolved {
					stale = append(stale, fmt.Sprintf("%s is not locked for %s", name, target))
				}
			}
		}
	}

	for _, name := range slices.Sorted(maps.Keys(l.Tools)) {
		if _, wanted := against.Tools[name]; !wanted {
			stale = append(stale, name+" is in the lock and no longer in the manifest")
		}
	}

	stale = append(stale, l.staleArtifacts(against)...)

	if len(stale) > 0 {
		return fmt.Errorf("%w: %s; to resolve it: hermetic lock", ErrStale, strings.Join(stale, "; "))
	}

	return nil
}

// staleArtifacts says of each artifact at fault why the lock was not resolved
// for the manifest.
func (l Lock) staleArtifacts(against manifest.Manifest) []string {
	var stale []string

	for _, name := range slices.Sorted(maps.Keys(against.Artifacts)) {
		if locked, found := l.Artifacts[name]; !found {
			stale = append(stale, name+" is not in the lock")
		} else if !locked.Resolves(against.Artifacts[name]) {
			stale = append(stale, name+" changed in the manifest since it was locked")
		}
	}

	for _, name := range slices.Sorted(maps.Keys(l.Artifacts)) {
		if _, wanted := against.Artifacts[name]; !wanted {
			stale = append(stale, name+" is in the lock and no longer in the manifest")
		}
	}

	return stale
}
