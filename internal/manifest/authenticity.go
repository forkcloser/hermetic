package manifest

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"go.farcloser.world/trust/minisign"

	"github.com/forkcloser/hermetic/internal/platform"
)

// Kinds of evidence an entry can name.
const (
	// EvidenceAttestation is an attestation GitHub holds for the file.
	EvidenceAttestation = "attestation"
	// EvidenceSigstore is a sigstore bundle the publisher serves: over the
	// file, or over a file of checksums that lists it.
	EvidenceSigstore = "sigstore"
	// EvidenceMinisign is a minisign signature the publisher serves, by a key
	// the entry holds: over the file, or over a file of checksums that lists
	// it. It says who released the file, and nothing of how it was built.
	EvidenceMinisign = "minisign"
	// EvidenceOpenPGP is an OpenPGP signature the publisher serves, by a key
	// the entry pins by its fingerprint: over the file, over a file of
	// checksums that lists it, or within such a file, clearsigned. It says who
	// released the file, and nothing of how it was built.
	EvidenceOpenPGP = "openpgp"
	// EvidenceCMS is a detached CMS signature the publisher serves, by a
	// code-signing certificate the entry names by its subject, under a
	// certificate of its authority the entry pins by its fingerprint. It says
	// who released the file, and nothing of how it was built.
	EvidenceCMS = "cms"
	// EvidenceRelease is what GitHub itself states of a release it holds
	// immutable: that the file is one of the release with the entry's tag, of
	// the repository the entry names. It says where the file was published,
	// and nothing of how it was built.
	EvidenceRelease = "release"
)

// Runners a signing workflow may have run on.
const (
	// RunnersHosted is GitHub's own, the default.
	RunnersHosted = "hosted"
	// RunnersAny accepts the publisher's own machines as well.
	RunnersAny = "any"
)

const urlPlaceholder = "{url}"

// Kinds is every kind of evidence there is.
func Kinds() []string {
	return []string{
		EvidenceAttestation, EvidenceSigstore, EvidenceMinisign, EvidenceOpenPGP, EvidenceCMS, EvidenceRelease,
	}
}

// Authenticity is the evidence an entry says its publisher offers, and whom each
// must be from. Every piece named is verified; none is optional.
type Authenticity struct {
	// Attestation, when set, is who GitHub's attestation of the file is from.
	Attestation *Identity
	// Sigstore, when set, is a bundle the publisher serves.
	Sigstore *Sigstore
	// Minisign, when set, is a signature the publisher serves.
	Minisign *Minisign
	// OpenPGP, when set, is a signature the publisher serves.
	OpenPGP *OpenPGP
	// CMS, when set, is a signature the publisher serves.
	CMS *CMS
	// Release, when set, is the repository whose release GitHub must state
	// the file is of.
	Release *Released
}

// Released is a repository of GitHub, pinned by name and by GitHub's numbers
// for it and for its owner: the one whose release, with the entry's tag, holds
// the file.
type Released struct {
	Repository  string
	ID, OwnerID int64
}

// CMS is a signature the publisher serves, and the certificate it must be by.
type CMS struct {
	// Signature is where the detached signature of the tool's file is, with
	// placeholders.
	Signature string
	// Organization and CommonName are the signer's certificate's subject: the
	// organization its authority vouches for, and the name it gave it.
	Organization, CommonName string
	// Root, when set, is where the certificate pinned is. It is transport: one
	// from anywhere serves when it has Fingerprint, and none is needed when
	// the signature carries it.
	Root string
	// Fingerprint is the SHA-256, 64 hexadecimal digits, small, of the one
	// certificate trusted, which the signer's chain ends at: the authority's
	// root, or one of its intermediates.
	Fingerprint string
	// Timestamp, when set, is the authority trusted to say when the signature
	// was made. The signer's certificate is then held to that time and not to
	// the day of the lock, and a signature no such authority dated is refused.
	Timestamp *Authority
}

// Authority is a timestamp authority, by the certificate it is under.
type Authority struct {
	// Root, when set, is where the certificate pinned is, as transport; none
	// is needed when the timestamp carries it.
	Root string
	// Fingerprint is the SHA-256, 64 hexadecimal digits, small, of the one
	// certificate trusted: the authority's root, or one of its intermediates.
	Fingerprint string
}

// OpenPGP is a signature the publisher serves, and the key it must be by.
type OpenPGP struct {
	// Signature, when set, is where a detached signature is, with
	// placeholders: of the tool's file, or of Checksums when that is set.
	Signature string
	// Checksums is a file of checksums, which must list the tool's file. With
	// no Signature it is clearsigned, and only the text signed is read.
	Checksums string
	// Key is where the publisher's public key block is. It is transport: a
	// block from anywhere serves when it holds the key with Fingerprint.
	Key string
	// Fingerprint is the key's, whole: 40 hexadecimal digits, in capitals.
	Fingerprint string
}

// Minisign is a signature the publisher serves, and the key it must be by.
type Minisign struct {
	// Signature is where the signature is, with placeholders.
	Signature string
	// Checksums, when set, is the file the signature signs: one of checksums,
	// which must list the tool's file.
	Checksums string
	// Key is the publisher's public key, as minisign writes it.
	Key string
}

// Identity is a publisher, as the project trusts it.
type Identity struct {
	Source Source
	Signer Signer
}

// Source is the repository a release is built from.
type Source struct {
	// Repository is owner/repository on GitHub; ID and OwnerID are GitHub's
	// numbers for it and for its owner.
	Repository  string
	ID, OwnerID int64
	// Ref is the git ref a release is built from, where {version} is the
	// tool's version, {tag} its release's tag and * any run of characters.
	Ref string
}

// Signer is who signs: a workflow, or an account.
type Signer struct {
	// Workflow is owner/repository/path of the workflow that signs, and
	// Runners where it may run.
	Workflow, Runners string
	// Issuer and Subject name an account instead.
	Issuer, Subject string
}

// Sigstore is a bundle the publisher serves, and whom it must be from.
type Sigstore struct {
	Identity

	// Bundle is where the bundle is, with placeholders.
	Bundle string
	// Checksums, when set, is the file the bundle signs: one of checksums,
	// which must list the tool's file.
	Checksums string
}

// Evidence is the kinds of evidence the entry names, in order.
func (t Tool) Evidence() []string {
	var kinds []string

	if t.Authenticity.Attestation != nil {
		kinds = append(kinds, EvidenceAttestation)
	}

	if t.Authenticity.Sigstore != nil {
		kinds = append(kinds, EvidenceSigstore)
	}

	if t.Authenticity.Minisign != nil {
		kinds = append(kinds, EvidenceMinisign)
	}

	if t.Authenticity.OpenPGP != nil {
		kinds = append(kinds, EvidenceOpenPGP)
	}

	if t.Authenticity.CMS != nil {
		kinds = append(kinds, EvidenceCMS)
	}

	if t.Authenticity.Release != nil {
		kinds = append(kinds, EvidenceRelease)
	}

	return kinds
}

// Signed is where the tool's sigstore bundle is for a platform, and the file of
// checksums it signs, or empty when it signs the tool's file.
func (t Tool) Signed(target platform.Platform) (bundle, checksums string) {
	expand := strings.NewReplacer(append(t.expansions(target), urlPlaceholder, t.Asset(target).URL)...)

	return expand.Replace(t.Authenticity.Sigstore.Bundle), expand.Replace(t.Authenticity.Sigstore.Checksums)
}

// Minisigned is where the tool's minisign signature is for a platform, and the
// file of checksums it signs, or empty when it signs the tool's file.
func (t Tool) Minisigned(target platform.Platform) (signature, checksums string) {
	expand := strings.NewReplacer(append(t.expansions(target), urlPlaceholder, t.Asset(target).URL)...)

	return expand.Replace(t.Authenticity.Minisign.Signature), expand.Replace(t.Authenticity.Minisign.Checksums)
}

// OpenPGPSigned is where the tool's OpenPGP signature, the file of checksums
// and the publisher's key block are for a platform; signature or checksums is
// empty when the entry names none.
func (t Tool) OpenPGPSigned(target platform.Platform) (signature, checksums, key string) {
	expand := strings.NewReplacer(append(t.expansions(target), urlPlaceholder, t.Asset(target).URL)...)
	signed := t.Authenticity.OpenPGP

	return expand.Replace(signed.Signature), expand.Replace(signed.Checksums), expand.Replace(signed.Key)
}

// CMSSigned is where the tool's CMS signature, the authority's root and the
// timestamp authority's root are for a platform; a root is empty when the
// entry names none.
func (t Tool) CMSSigned(target platform.Platform) (signature, root, timestampRoot string) {
	expand := strings.NewReplacer(append(t.expansions(target), urlPlaceholder, t.Asset(target).URL)...)
	signed := t.Authenticity.CMS

	if signed.Timestamp != nil {
		timestampRoot = expand.Replace(signed.Timestamp.Root)
	}

	return expand.Replace(signed.Signature), expand.Replace(signed.Root), timestampRoot
}

// Ref is the ref a source of the tool is built from, for the tool's version.
func (t Tool) Ref(from Source) string {
	return strings.NewReplacer(versionPlaceholder, t.Version, tagPlaceholder, t.Release()).Replace(from.Ref)
}

// authenticity, identity and the rest are the manifest as TOML holds it.
type authenticity struct {
	Attestation *identity   `toml:"attestation"`
	Sigstore    *sigstore   `toml:"sigstore"`
	Minisign    *minisigned `toml:"minisign"`
	OpenPGP     *openPGP    `toml:"openpgp"`
	CMS         *cmsSigned  `toml:"cms"`
	Release     *released   `toml:"release"`
}

type released struct {
	Repository string `toml:"repository,omitempty"`
	ID         int64  `toml:"id,omitempty"`
	OwnerID    int64  `toml:"owner-id,omitempty"`
}

type cmsSigned struct {
	Signature    string     `toml:"signature,omitempty"`
	Organization string     `toml:"organization,omitempty"`
	CommonName   string     `toml:"common-name,omitempty"`
	Root         string     `toml:"root,omitempty"`
	Fingerprint  string     `toml:"fingerprint,omitempty"`
	Timestamp    *authority `toml:"timestamp,omitempty"`
}

type authority struct {
	Root        string `toml:"root,omitempty"`
	Fingerprint string `toml:"fingerprint,omitempty"`
}

type openPGP struct {
	Signature   string `toml:"signature,omitempty"`
	Checksums   string `toml:"checksums,omitempty"`
	Key         string `toml:"key,omitempty"`
	Fingerprint string `toml:"fingerprint,omitempty"`
}

type minisigned struct {
	Signature string `toml:"signature,omitempty"`
	Checksums string `toml:"checksums,omitempty"`
	Key       string `toml:"key,omitempty"`
}

type identity struct {
	Source *source `toml:"source,omitempty"`
	Signer signer  `toml:"signer,omitempty"`
}

type sigstore struct {
	Bundle    string  `toml:"bundle,omitempty"`
	Checksums string  `toml:"checksums,omitempty"`
	Source    *source `toml:"source,omitempty"`
	Signer    signer  `toml:"signer,omitempty"`
}

type source struct {
	Repository string `toml:"repository,omitempty"`
	ID         int64  `toml:"id,omitempty"`
	OwnerID    int64  `toml:"owner-id,omitempty"`
	Ref        string `toml:"ref,omitempty"`
}

type signer struct {
	Workflow string `toml:"workflow,omitempty"`
	Runners  string `toml:"runners,omitempty"`
	Issuer   string `toml:"issuer,omitempty"`
	Subject  string `toml:"subject,omitempty"`
}

var (
	repositoryName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+$`)
	workflowPath   = regexp.MustCompile(
		`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+/\.github/workflows/[A-Za-z0-9._-]+\.ya?ml$`,
	)
	refPattern     = regexp.MustCompile(`^refs/(heads|tags)/[A-Za-z0-9._/{}*+-]+$`)
	pgpFingerprint = regexp.MustCompile(`^[0-9A-Fa-f]{40}$`)
	sha256Hex      = regexp.MustCompile(`^[0-9A-Fa-f]{64}$`)
)

// checkAuthenticity checks the evidence an entry names; table names the entry.
func checkAuthenticity(table string, read authenticity) (Authenticity, error) {
	var checked Authenticity

	if read.Attestation != nil {
		who, err := checkIdentity(table+".authenticity.attestation", read.Attestation.Source, read.Attestation.Signer)
		if err != nil {
			return Authenticity{}, err
		}

		if who.Signer.Issuer != "" {
			return Authenticity{}, fmt.Errorf(
				"%w: %s.authenticity.attestation.signer: GitHub attests what a workflow built, not an account",
				ErrInvalid, table,
			)
		}

		checked.Attestation = &who
	}

	if read.Sigstore != nil {
		where := table + ".authenticity.sigstore"

		who, err := checkIdentity(where, read.Sigstore.Source, read.Sigstore.Signer)
		if err != nil {
			return Authenticity{}, err
		}

		if err := checkMaterial(where+".bundle", read.Sigstore.Bundle, true); err != nil {
			return Authenticity{}, err
		}

		if err := checkMaterial(where+".checksums", read.Sigstore.Checksums, false); err != nil {
			return Authenticity{}, err
		}

		checked.Sigstore = &Sigstore{Identity: who, Bundle: read.Sigstore.Bundle, Checksums: read.Sigstore.Checksums}
	}

	return checkKeyed(table, read, checked)
}

// checkKeyed checks the evidence an entry names that is by a key the entry
// holds or pins, and adds it to what is checked.
func checkKeyed(table string, read authenticity, checked Authenticity) (Authenticity, error) {
	if read.Minisign != nil {
		signed, err := checkMinisign(table+".authenticity.minisign", *read.Minisign)
		if err != nil {
			return Authenticity{}, err
		}

		checked.Minisign = &signed
	}

	if read.OpenPGP != nil {
		signed, err := checkOpenPGP(table+".authenticity.openpgp", *read.OpenPGP)
		if err != nil {
			return Authenticity{}, err
		}

		checked.OpenPGP = &signed
	}

	if read.CMS != nil {
		signed, err := checkCMS(table+".authenticity.cms", *read.CMS)
		if err != nil {
			return Authenticity{}, err
		}

		checked.CMS = &signed
	}

	if read.Release != nil {
		where := table + ".authenticity.release"

		switch {
		case !repositoryName.MatchString(read.Release.Repository):
			return Authenticity{}, fmt.Errorf("%w: %s.repository = %q is not owner/repository",
				ErrInvalid, where, read.Release.Repository)
		case read.Release.ID <= 0 || read.Release.OwnerID <= 0:
			return Authenticity{}, fmt.Errorf(
				"%w: %s: id and owner-id are required: GitHub's numbers for %s and its owner, "+
					"which a rename or a new owner of the name does not keep (gh api repos/%s --jq '.id, .owner.id')",
				ErrInvalid, where, read.Release.Repository, read.Release.Repository,
			)
		}

		stated := Released(*read.Release)
		checked.Release = &stated
	}

	return checked, nil
}

// checkCMS checks a signature an entry names, and the certificate it must be by.
func checkCMS(where string, read cmsSigned) (CMS, error) {
	if err := checkMaterial(where+".signature", read.Signature, true); err != nil {
		return CMS{}, err
	}

	if err := checkMaterial(where+".root", read.Root, false); err != nil {
		return CMS{}, err
	}

	if read.Organization == "" || read.CommonName == "" {
		return CMS{}, fmt.Errorf(
			"%w: %s names the signer by organization and common-name, both as its certificate writes them: "+
				"a public authority vouches for every organization it sold a certificate to",
			ErrInvalid, where,
		)
	}

	if !sha256Hex.MatchString(read.Fingerprint) {
		return CMS{}, fmt.Errorf(
			"%w: %s.fingerprint = %q is not the SHA-256 of a certificate, the authority's root or one of its "+
				"intermediates: 64 hexadecimal digits",
			ErrInvalid, where, read.Fingerprint,
		)
	}

	checked := CMS{
		Signature: read.Signature, Organization: read.Organization, CommonName: read.CommonName,
		Root: read.Root, Fingerprint: strings.ToLower(read.Fingerprint),
	}

	if dated := read.Timestamp; dated != nil {
		if err := checkMaterial(where+".timestamp.root", dated.Root, false); err != nil {
			return CMS{}, err
		}

		if !sha256Hex.MatchString(dated.Fingerprint) {
			return CMS{}, fmt.Errorf(
				"%w: %s.timestamp.fingerprint = %q is not the SHA-256 of the timestamp authority's root "+
					"certificate, 64 hexadecimal digits",
				ErrInvalid, where, dated.Fingerprint,
			)
		}

		checked.Timestamp = &Authority{Root: dated.Root, Fingerprint: strings.ToLower(dated.Fingerprint)}
	}

	return checked, nil
}

// checkOpenPGP checks a signature an entry names, and the key it must be by.
func checkOpenPGP(where string, read openPGP) (OpenPGP, error) {
	if read.Signature == "" && read.Checksums == "" {
		return OpenPGP{}, fmt.Errorf(
			"%w: %s names neither a signature nor checksums: a detached signature of the file, "+
				"one of a file of checksums, or checksums that are clearsigned",
			ErrInvalid, where,
		)
	}

	if err := checkMaterial(where+".signature", read.Signature, false); err != nil {
		return OpenPGP{}, err
	}

	if err := checkMaterial(where+".checksums", read.Checksums, false); err != nil {
		return OpenPGP{}, err
	}

	if err := checkMaterial(where+".key", read.Key, true); err != nil {
		return OpenPGP{}, err
	}

	if !pgpFingerprint.MatchString(read.Fingerprint) {
		return OpenPGP{}, fmt.Errorf(
			"%w: %s.fingerprint = %q is not a key's whole fingerprint, 40 hexadecimal digits: "+
				"a shorter key ID can be made to collide",
			ErrInvalid, where, read.Fingerprint,
		)
	}

	read.Fingerprint = strings.ToUpper(read.Fingerprint)

	return OpenPGP(read), nil
}

// checkMinisign checks a signature an entry names, and the key it must be by.
func checkMinisign(where string, read minisigned) (Minisign, error) {
	if err := checkMaterial(where+".signature", read.Signature, true); err != nil {
		return Minisign{}, err
	}

	if err := checkMaterial(where+".checksums", read.Checksums, false); err != nil {
		return Minisign{}, err
	}

	if _, err := minisign.ParsePublisher(read.Key); err != nil {
		return Minisign{}, fmt.Errorf("%w: %s.key = %q: %w: it is the line of base64 in the publisher's .pub file",
			ErrInvalid, where, read.Key, err)
	}

	return Minisign(read), nil
}

// checkMaterial checks where a piece of evidence is: an https URL, written whole
// or from the tool's own.
func checkMaterial(where, address string, required bool) error {
	switch {
	case address == "" && !required:
		return nil
	case strings.HasPrefix(address, urlPlaceholder):
	case !strings.HasPrefix(address, "https://"):
		return fmt.Errorf("%w: %s = %q is not an https URL, nor one made from %s",
			ErrInvalid, where, address, urlPlaceholder)
	default:
		if err := checkAddress(where, address); err != nil {
			return err
		}
	}

	return checkPlaceholders(where, address, append(assetPlaceholders(), urlPlaceholder)...)
}

// checkIdentity checks whom a piece of evidence must be from: a workflow and the
// source it builds, or an account and no source.
func checkIdentity(where string, from *source, signedBy signer) (Identity, error) {
	invalid := func(format string, args ...any) (Identity, error) {
		return Identity{}, fmt.Errorf("%w: %s: %s", ErrInvalid, where, fmt.Sprintf(format, args...))
	}

	if signedBy.Issuer != "" || signedBy.Subject != "" {
		switch {
		case signedBy.Workflow != "" || signedBy.Runners != "" || from != nil:
			return invalid("signer names an account: it has no workflow, no runners and no source")
		case !strings.HasPrefix(signedBy.Issuer, "https://") || signedBy.Subject == "":
			return invalid("signer names an account by an https issuer and a subject")
		}

		return Identity{Signer: Signer{Issuer: signedBy.Issuer, Subject: signedBy.Subject}}, nil
	}

	switch {
	case from == nil:
		return invalid("source is required: the repository the signer builds")
	case !repositoryName.MatchString(from.Repository):
		return invalid("source.repository = %q is not owner/repository", from.Repository)
	case from.ID <= 0 || from.OwnerID <= 0:
		return invalid("source.id and source.owner-id are required: GitHub's numbers for %s and its owner, "+
			"which a rename or a new owner of the name does not keep (gh api repos/%s --jq '.id, .owner.id')",
			from.Repository, from.Repository)
	case !refPattern.MatchString(from.Ref):
		return invalid("source.ref = %q is not a branch or a tag (refs/tags/%s)", from.Ref, tagPlaceholder)
	case !workflowPath.MatchString(signedBy.Workflow):
		return invalid("signer.workflow = %q is not owner/repository/.github/workflows/<file>", signedBy.Workflow)
	case signedBy.Runners != "" && signedBy.Runners != RunnersHosted && signedBy.Runners != RunnersAny:
		return invalid("signer.runners = %q is neither %s nor %s", signedBy.Runners, RunnersHosted, RunnersAny)
	}

	if err := checkPlaceholders(where+".source.ref", from.Ref, versionPlaceholder, tagPlaceholder); err != nil {
		return Identity{}, err
	}

	runners := signedBy.Runners
	if runners == "" {
		runners = RunnersHosted
	}

	return Identity{
		Source: Source{Repository: from.Repository, ID: from.ID, OwnerID: from.OwnerID, Ref: from.Ref},
		Signer: Signer{Workflow: signedBy.Workflow, Runners: runners},
	}, nil
}

// decisions is the lines of a [Tool.Decision] for the evidence named.
func (a Authenticity) decisions() []string {
	var lines []string

	add := func(kind string, who Identity) {
		prefix := "authenticity." + kind + "."
		lines = append(lines,
			line(prefix+"source.repository", who.Source.Repository),
			line(prefix+"source.id", strconv.FormatInt(who.Source.ID, 10)),
			line(prefix+"source.owner-id", strconv.FormatInt(who.Source.OwnerID, 10)),
			line(prefix+"source.ref", who.Source.Ref),
			line(prefix+"signer.workflow", who.Signer.Workflow),
			line(prefix+"signer.runners", who.Signer.Runners),
			line(prefix+"signer.issuer", who.Signer.Issuer),
			line(prefix+"signer.subject", who.Signer.Subject),
		)
	}

	if a.Attestation != nil {
		add(EvidenceAttestation, *a.Attestation)
	}

	if a.Sigstore != nil {
		add(EvidenceSigstore, a.Sigstore.Identity)
		lines = append(lines,
			line("authenticity.sigstore.bundle", a.Sigstore.Bundle),
			line("authenticity.sigstore.checksums", a.Sigstore.Checksums),
		)
	}

	if a.Minisign != nil {
		lines = append(lines,
			line("authenticity.minisign.signature", a.Minisign.Signature),
			line("authenticity.minisign.checksums", a.Minisign.Checksums),
			line("authenticity.minisign.key", a.Minisign.Key),
		)
	}

	if a.OpenPGP != nil {
		lines = append(lines,
			line("authenticity.openpgp.signature", a.OpenPGP.Signature),
			line("authenticity.openpgp.checksums", a.OpenPGP.Checksums),
			line("authenticity.openpgp.key", a.OpenPGP.Key),
			line("authenticity.openpgp.fingerprint", a.OpenPGP.Fingerprint),
		)
	}

	if a.CMS != nil {
		lines = append(lines,
			line("authenticity.cms.signature", a.CMS.Signature),
			line("authenticity.cms.organization", a.CMS.Organization),
			line("authenticity.cms.common-name", a.CMS.CommonName),
			line("authenticity.cms.root", a.CMS.Root),
			line("authenticity.cms.fingerprint", a.CMS.Fingerprint),
		)

		if dated := a.CMS.Timestamp; dated != nil {
			lines = append(lines,
				line("authenticity.cms.timestamp.root", dated.Root),
				line("authenticity.cms.timestamp.fingerprint", dated.Fingerprint),
			)
		}
	}

	if a.Release != nil {
		lines = append(lines,
			line("authenticity.release.repository", a.Release.Repository),
			line("authenticity.release.id", strconv.FormatInt(a.Release.ID, 10)),
			line("authenticity.release.owner-id", strconv.FormatInt(a.Release.OwnerID, 10)),
		)
	}

	return lines
}
