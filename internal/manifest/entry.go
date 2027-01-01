package manifest

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	toml "go.farcloser.world/toml"

	"github.com/forkcloser/hermetic/internal/platform"
)

// Add returns a manifest with a tool's entry in it, after the tools it holds,
// and every byte it held as it was. A package of that name already there, or an
// entry that is not valid, is an error.
func Add(content []byte, name string, entry Tool) ([]byte, error) {
	return added(content, toml.Key(tableTools, name), name, entry, nil)
}

// AddArtifact is [Add] for an artifact: a file the project uses and hermetic
// never runs, kept as it is or, with extract, unpacked.
func AddArtifact(content []byte, name string, entry Tool, extract bool) ([]byte, error) {
	return added(content, toml.Key(tableArtifacts, name), name, entry, &extract)
}

// added is a manifest with an entry written at a path no package is at.
func added(content []byte, table toml.Path, name string, entry Tool, extract *bool) ([]byte, error) {
	before, err := Parse(content)
	if err != nil {
		return nil, err
	}

	if _, _, found := before.Package(name); found {
		return nil, fmt.Errorf("%w: the manifest already has a tool or an artifact named %s", ErrInvalid, name)
	}

	document, err := toml.Parse(content)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	for _, each := range entry.parts(extract) {
		write := document.Set
		if each.section {
			write = document.SetTable
		}

		if err := write(table.Key(each.at...), each.value); err != nil {
			return nil, fmt.Errorf("add %s: %w", name, err)
		}
	}

	changed := document.Bytes()

	if _, err := Parse(changed); err != nil {
		return nil, err
	}

	return changed, nil
}

// Remove returns a manifest without the entry of a tool or of an artifact, the
// comments above its sections gone with them, and every other byte as it was.
func Remove(content []byte, name string) ([]byte, error) {
	document, err := toml.Parse(content)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	if err := document.Delete(toml.Key(tableOf(content, name), name)); err != nil {
		return nil, fmt.Errorf("remove %s: %w", name, err)
	}

	removed := document.Bytes()

	if _, err := Parse(removed); err != nil {
		return nil, err
	}

	return removed, nil
}

// part is one thing an entry writes: a table with a header of its own, or a
// key of the entry's table.
type part struct {
	at      []string
	value   any
	section bool
}

// own is the keys of an entry's own table, in the order they are written.
type own struct {
	Source   string            `toml:"source,omitempty"`
	Version  string            `toml:"version,omitempty"`
	Tag      string            `toml:"tag,omitempty"`
	Unpack   string            `toml:"unpack,omitempty"`
	Extract  bool              `toml:"extract,omitempty"`
	Ext      map[string]string `toml:"ext,omitempty"`
	Exclude  map[string]string `toml:"exclude,omitempty"`
	Provides map[string]string `toml:"provides,omitempty"`
}

// parts is the entry as a manifest writes it, in order. An artifact's says
// whether it is extracted, and never how: its name does.
func (t Tool) parts(extract *bool) []part {
	table := own{Source: t.Source, Version: t.Version, Tag: t.Tag, Ext: t.Ext, Provides: t.Provides}

	if extract == nil {
		table.Unpack = t.Unpack
	} else {
		table.Extract = *extract
	}

	if len(t.Excluded) > 0 {
		table.Exclude = make(map[string]string, len(t.Excluded))
		for target, why := range t.Excluded {
			table.Exclude[target.String()] = why
		}
	}

	parts := []part{{value: table, section: true}}

	if len(t.OS) > 0 {
		parts = append(parts, part{at: []string{"names", "os"}, value: t.OS})
	}

	if len(t.Arch) > 0 {
		parts = append(parts, part{at: []string{"names", "arch"}, value: t.Arch})
	}

	parts = append(parts, optOuts(nil, t.OptOut)...)
	parts = append(parts, t.Authenticity.written()...)

	targets := slices.SortedFunc(maps.Keys(t.Platform), func(one, other platform.Platform) int {
		return strings.Compare(one.String(), other.String())
	})

	for _, target := range targets {
		differs := t.Platform[target]
		where := []string{"platform", target.String()}

		parts = append(parts, part{at: where, section: true, value: override{
			Source: differs.Source, Unpack: differs.Unpack, Provides: provided(differs.Provides),
		}})
		parts = append(parts, optOuts(where, differs.OptOut)...)
	}

	return parts
}

// optOuts is each protection given up, as a key of its own under a table.
func optOuts(under []string, reasons map[string]string) []part {
	parts := make([]part, 0, len(reasons))

	for _, protection := range slices.Sorted(maps.Keys(reasons)) {
		parts = append(parts, part{at: append(slices.Clone(under), "opt-out", protection), value: reasons[protection]})
	}

	return parts
}

// provided is the names a platform's table writes: none is no key.
func provided(names map[string]string) map[string]any {
	if len(names) == 0 {
		return nil
	}

	written := make(map[string]any, len(names))
	for name, path := range names {
		written[name] = path
	}

	return written
}

// written is each kind of evidence the entry names, as a table of its own.
func (a Authenticity) written() []part {
	var parts []part

	section := func(kind string, value any) {
		parts = append(parts, part{at: []string{"authenticity", kind}, value: value, section: true})
	}

	if who := a.Attestation; who != nil {
		from, by := who.written()
		section(EvidenceAttestation, identity{Source: from, Signer: by})
	}

	if signed := a.Sigstore; signed != nil {
		from, by := signed.written()
		section(
			EvidenceSigstore,
			sigstore{Bundle: signed.Bundle, Checksums: signed.Checksums, Source: from, Signer: by},
		)
	}

	if signed := a.Minisign; signed != nil {
		section(EvidenceMinisign, minisigned{Signature: signed.Signature, Checksums: signed.Checksums, Key: signed.Key})
	}

	if signed := a.OpenPGP; signed != nil {
		section(EvidenceOpenPGP, openPGP{
			Signature: signed.Signature, Checksums: signed.Checksums, Key: signed.Key, Fingerprint: signed.Fingerprint,
		})
	}

	if signed := a.CMS; signed != nil {
		value := cmsSigned{
			Signature: signed.Signature, Organization: signed.Organization, CommonName: signed.CommonName,
			Root: signed.Root, Fingerprint: signed.Fingerprint,
		}

		if dated := signed.Timestamp; dated != nil {
			value.Timestamp = &authority{Root: dated.Root, Fingerprint: dated.Fingerprint}
		}

		section(EvidenceCMS, value)
	}

	if from := a.Release; from != nil {
		section(EvidenceRelease, released{Repository: from.Repository, ID: from.ID, OwnerID: from.OwnerID})
	}

	return parts
}

// written is the identity as a manifest writes it: a signer named by an issuer
// has no repository.
func (i Identity) written() (*source, signer) {
	if i.Signer.Issuer != "" {
		return nil, signer{Issuer: i.Signer.Issuer, Subject: i.Signer.Subject}
	}

	signedBy := signer{Workflow: i.Signer.Workflow}

	// The default is not written: an entry says what it decides.
	if i.Signer.Runners != RunnersHosted {
		signedBy.Runners = i.Signer.Runners
	}

	return &source{
		Repository: i.Source.Repository, ID: i.Source.ID, OwnerID: i.Source.OwnerID, Ref: i.Source.Ref,
	}, signedBy
}
