package manifest

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	toml "go.farcloser.world/toml"

	"github.com/forkcloser/hermetic/internal/platform"
)

var bareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// Add returns a manifest with a tool's entry written after everything it
// holds, and every byte it held as it was. A package of that name already
// there, or an entry that is not valid, is an error.
func Add(content []byte, name string, entry Tool) ([]byte, error) {
	return appended(content, name, entry.render(tableTools+"."+key(name), nil))
}

// AddArtifact is [Add] for an artifact: a file the project uses and hermetic
// never runs, kept as it is or, with extract, unpacked.
func AddArtifact(content []byte, name string, entry Tool, extract bool) ([]byte, error) {
	return appended(content, name, entry.render(tableArtifacts+"."+key(name), &extract))
}

// appended is a manifest with an entry written after everything it holds.
func appended(content []byte, name string, entry []byte) ([]byte, error) {
	before, err := Parse(content)
	if err != nil {
		return nil, err
	}

	if _, _, found := before.Package(name); found {
		return nil, fmt.Errorf("%w: the manifest already has a tool or an artifact named %s", ErrInvalid, name)
	}

	added := slices.Clone(content)
	if len(added) > 0 && added[len(added)-1] != '\n' {
		added = append(added, '\n')
	}

	if len(added) > 0 {
		added = append(added, '\n')
	}

	added = append(added, entry...)

	if _, err := Parse(added); err != nil {
		return nil, err
	}

	return added, nil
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

// render is the entry as a manifest writes it, in its table. An artifact's says
// whether it is extracted, and never how: its name does.
func (t Tool) render(table string, extract *bool) []byte {
	var text strings.Builder

	fmt.Fprintf(&text, "[%s]\n", table)
	pair(&text, "source", t.Source)
	pair(&text, "version", t.Version)
	pair(&text, "tag", t.Tag)

	switch {
	case extract == nil:
		pair(&text, "unpack", t.Unpack)
	case *extract:
		text.WriteString("extract = true\n")
	}

	inline(&text, "ext", t.Ext)

	excluded := make(map[string]string, len(t.Excluded))
	for target, why := range t.Excluded {
		excluded[target.String()] = why
	}

	inline(&text, "exclude", excluded)
	inline(&text, "provides", t.Provides)
	inline(&text, "names.os", t.OS)
	inline(&text, "names.arch", t.Arch)

	for _, protection := range slices.Sorted(maps.Keys(t.OptOut)) {
		pair(&text, "opt-out."+key(protection), t.OptOut[protection])
	}

	if who := t.Authenticity.Attestation; who != nil {
		fmt.Fprintf(&text, "\n[%s.authenticity.attestation]\n", table)
		who.render(&text)
	}

	if signed := t.Authenticity.Sigstore; signed != nil {
		fmt.Fprintf(&text, "\n[%s.authenticity.sigstore]\n", table)
		pair(&text, "bundle", signed.Bundle)
		pair(&text, "checksums", signed.Checksums)
		signed.render(&text)
	}

	if signed := t.Authenticity.Minisign; signed != nil {
		fmt.Fprintf(&text, "\n[%s.authenticity.minisign]\n", table)
		pair(&text, "signature", signed.Signature)
		pair(&text, "checksums", signed.Checksums)
		pair(&text, "key", signed.Key)
	}

	if signed := t.Authenticity.OpenPGP; signed != nil {
		fmt.Fprintf(&text, "\n[%s.authenticity.openpgp]\n", table)
		pair(&text, "signature", signed.Signature)
		pair(&text, "checksums", signed.Checksums)
		pair(&text, "key", signed.Key)
		pair(&text, "fingerprint", signed.Fingerprint)
	}

	if signed := t.Authenticity.CMS; signed != nil {
		fmt.Fprintf(&text, "\n[%s.authenticity.cms]\n", table)
		pair(&text, "signature", signed.Signature)
		pair(&text, "organization", signed.Organization)
		pair(&text, "common-name", signed.CommonName)
		pair(&text, "root", signed.Root)
		pair(&text, "fingerprint", signed.Fingerprint)

		if dated := signed.Timestamp; dated != nil {
			inline(&text, "timestamp", map[string]string{"root": dated.Root, "fingerprint": dated.Fingerprint})
		}
	}

	if from := t.Authenticity.Release; from != nil {
		fmt.Fprintf(&text, "\n[%s.authenticity.release]\n", table)
		fmt.Fprintf(&text, "repository = %s\nid = %d\nowner-id = %d\n", quote(from.Repository), from.ID, from.OwnerID)
	}

	targets := slices.SortedFunc(maps.Keys(t.Platform), func(one, other platform.Platform) int {
		return strings.Compare(one.String(), other.String())
	})

	for _, target := range targets {
		differs := t.Platform[target]

		fmt.Fprintf(&text, "\n[%s.platform.%s]\n", table, quote(target.String()))
		pair(&text, "source", differs.Source)
		pair(&text, "unpack", differs.Unpack)
		inline(&text, "provides", differs.Provides)

		for _, protection := range slices.Sorted(maps.Keys(differs.OptOut)) {
			pair(&text, "opt-out."+key(protection), differs.OptOut[protection])
		}
	}

	return []byte(text.String())
}

// render is the identity as a manifest writes it.
func (i Identity) render(text *strings.Builder) {
	if i.Signer.Issuer != "" {
		fmt.Fprintf(text, "signer = { issuer = %s, subject = %s }\n", quote(i.Signer.Issuer), quote(i.Signer.Subject))

		return
	}

	fmt.Fprintf(text, "source = { repository = %s, id = %d, owner-id = %d, ref = %s }\n",
		quote(i.Source.Repository), i.Source.ID, i.Source.OwnerID, quote(i.Source.Ref))

	// The default is not written: an entry says what it decides.
	if i.Signer.Runners != "" && i.Signer.Runners != RunnersHosted {
		fmt.Fprintf(text, "signer = { workflow = %s, runners = %s }\n",
			quote(i.Signer.Workflow), quote(i.Signer.Runners))

		return
	}

	fmt.Fprintf(text, "signer = { workflow = %s }\n", quote(i.Signer.Workflow))
}

// pair writes a key and its value, when there is one.
func pair(text *strings.Builder, name, value string) {
	if value != "" {
		fmt.Fprintf(text, "%s = %s\n", name, quote(value))
	}
}

// inline writes a key and a table of strings on one line, when it holds any.
func inline(text *strings.Builder, name string, values map[string]string) {
	if len(values) == 0 {
		return
	}

	pairs := make([]string, 0, len(values))

	for _, each := range slices.Sorted(maps.Keys(values)) {
		pairs = append(pairs, key(each)+" = "+quote(values[each]))
	}

	fmt.Fprintf(text, "%s = { %s }\n", name, strings.Join(pairs, ", "))
}

// key is a name as TOML writes a key: bare when it can be.
func key(name string) string {
	if bareKey.MatchString(name) {
		return name
	}

	return quote(name)
}

// quote is a TOML basic string. The escapes Go writes for what is not printable
// are TOML's own but for "\x", which is written as TOML's "\u".
func quote(value string) string {
	var text strings.Builder

	text.WriteByte('"')

	for _, char := range value {
		switch {
		case char == '"' || char == '\\':
			text.WriteByte('\\')
			text.WriteRune(char)
		case char < 0x20 || char == 0x7f:
			text.WriteString(`\u` + fmt.Sprintf("%04X", char))
		default:
			text.WriteRune(char)
		}
	}

	text.WriteByte('"')

	return text.String()
}
