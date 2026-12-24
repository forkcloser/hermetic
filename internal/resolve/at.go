package resolve

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/forkcloser/hermetic/internal/describe"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
)

// At is a tool to add from where one of its files is, as its owner asks for
// it: a publisher that lists nothing.
type At struct {
	// Address is the https URL of the tool's file for one platform.
	Address string
	// Name is the tool's name in the project, what a file that is the program
	// itself is run by; it may be empty for an archive.
	Name string
	// Version is the one the address is of, and is written in it.
	Version string
	// OptOut is the protections given up, each with its reason.
	OptOut map[string]string
	// Authenticity is the evidence the owner names for the files, as an entry
	// writes it.
	Authenticity manifest.Authenticity
	// Platforms is what the tool is described for.
	Platforms []platform.Platform
}

// DescribeAt writes the entry of a tool from the address of one of its files:
// how its files are named for each platform, and what each provides once
// unpacked. The file of another platform is looked for beside the one given,
// under the names publishers give one, and fetched. A platform with no such
// file is [ErrDescription]. The evidence is the owner's to name: a file is
// unpacked once what they named holds for it, or they gave authenticity up,
// and with neither it is [ErrUnverified].
func (r Resolver) DescribeAt(ctx context.Context, wanted At) (manifest.Tool, error) {
	dir, base := path.Split(wanted.Address)

	names := make([]string, 0, len(wanted.Platforms))

	for _, target := range wanted.Platforms {
		name, err := r.beside(ctx, dir, base, wanted.Version, target)
		if err != nil {
			return manifest.Tool{}, err
		}

		names = append(names, name)
	}

	entry := manifest.Tool{
		Version: wanted.Version, OptOut: wanted.OptOut, Platform: map[platform.Platform]manifest.Override{},
		Authenticity: wanted.Authenticity,
	}

	if _, optedOut := entry.OptOut[manifest.OptOutAuthenticity]; !optedOut && len(entry.Evidence()) == 0 {
		return manifest.Tool{}, fmt.Errorf("%w: nothing says who published %s", ErrUnverified, wanted.Address)
	}

	tag := r.tagAt(wanted.Address, wanted.Version)
	entry.Tag = tagLine(tag, wanted.Version)

	where := describe.Template(dir, wanted.Version, tag)

	// A name that says no platform is every platform's file.
	if _, platformed := describe.Beside(base, wanted.Version, wanted.Platforms[0]); !platformed {
		entry.Source = where + describe.Template(base, wanted.Version, tag)
		entry.Unpack = describe.Unpack(base)
	} else {
		recognised, err := describe.Recognise(wanted.Version, tag, names, wanted.Platforms)
		if err != nil {
			return manifest.Tool{}, fmt.Errorf("%w: %s: %w", ErrDescription, wanted.Address, err)
		}

		entry.Source, entry.Unpack, entry.Ext = where+recognised.Source, recognised.Unpack, recognised.Ext
		entry.OS, entry.Arch = recognised.OS, recognised.Arch

		for target, differs := range recognised.Differs {
			entry.Platform[target] = manifest.Override{Source: where + differs.Source, Unpack: differs.Unpack}
		}
	}

	blobs, err := r.fetched(ctx, entry, wanted.Platforms)
	if err != nil {
		return manifest.Tool{}, err
	}

	err = r.provides(ctx, &entry, tag, Wanted{Name: wanted.Name, Platforms: wanted.Platforms}, blobs)
	if err != nil {
		return manifest.Tool{}, err
	}

	return entry, nil
}

// beside finds the name of a platform's file in the directory of the one
// given: the first of the names it may have that the publisher serves.
func (r Resolver) beside(
	ctx context.Context, dir, base, version string, target platform.Platform,
) (string, error) {
	candidates, platformed := describe.Beside(base, version, target)
	if !platformed || len(candidates) == 0 {
		return base, nil
	}

	for _, name := range candidates {
		if name == base {
			return name, nil
		}

		content, err := r.Fetch.Get(ctx, dir+name)

		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return "", fmt.Errorf("%s (%s): %w", dir+name, target, err)
		}

		_ = content.Close()

		return name, nil
	}

	return "", fmt.Errorf(
		"%w: %s has no file for %s under any of the %d names tried (%s, …); a tool that is not for a platform"+
			" of the project is added without it: --exclude %s=\"<why>\", and one named another way has its"+
			" entry written by hand",
		ErrDescription, strings.TrimSuffix(dir, "/"), target, len(candidates), candidates[0], target,
	)
}

// tagAt is the tag of the release the file at an address is of, when the
// address is a file of a release of GitHub whose tag writes the version with
// something around it ("v1.2.3" for 1.2.3). For any other address it is the
// version: an entry then has no tag to say.
//
// An entry that wrote such a tag as "v{version}" in its source, and said no
// tag, would have 1.2.3 for the tag of its release: GitHub knows none by that
// name, and reads "v1.2.4" as a version.
func (r Resolver) tagAt(address, version string) string {
	if _, onGitHub := r.GitHub.Source(address); !onGitHub || version == "" {
		return version
	}

	_, rest, _ := strings.Cut(address, "/releases/download/")

	// A tag written over several segments, or escaped, is left as it is read;
	// so is one a tool's entry cannot say ("name@1.2.3").
	tag, file, found := strings.Cut(rest, "/")
	if !found || strings.Contains(file, "/") || strings.Contains(tag, "%") || strings.Count(tag, version) != 1 ||
		!manifest.ReleaseName(tag) {
		return version
	}

	return tag
}

// tagLine is how an entry says a tag that is not its version, and empty for
// one that is.
func tagLine(tag, version string) string {
	if tag == version {
		return ""
	}

	return strings.Replace(tag, version, "{version}", 1)
}

// SourceAt writes the address of a file that is every platform's as an entry's
// source does, and the tag the entry says with it, empty when it says none. An
// address of no version is written as it is.
func (r Resolver) SourceAt(address, version string) (source, tag string) {
	if version == "" {
		return address, ""
	}

	released := r.tagAt(address, version)

	return describe.Template(address, version, released), tagLine(released, version)
}

// EvidenceAt writes the addresses of the evidence its owner named for the file
// at an address as an entry does: one that begins as the file's does follows
// it on every platform, and any other says the version, and the tag of the
// file's release, by their placeholders.
func (r Resolver) EvidenceAt(named manifest.Authenticity, address, version string) manifest.Authenticity {
	place := func(evidence string) string {
		if rest, follows := strings.CutPrefix(evidence, address); follows {
			return urlPlaceholder + rest
		}

		if version == "" {
			return evidence
		}

		return describe.Template(evidence, version, r.tagAt(address, version))
	}

	if signed := named.Minisign; signed != nil {
		placed := *signed
		placed.Signature, placed.Checksums = place(signed.Signature), place(signed.Checksums)
		named.Minisign = &placed
	}

	if signed := named.OpenPGP; signed != nil {
		placed := *signed
		placed.Signature, placed.Checksums = place(signed.Signature), place(signed.Checksums)
		named.OpenPGP = &placed
	}

	return named
}
