package manifest

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/forkcloser/hermetic/internal/platform"
)

// Kinds of evidence an entry can name.
const (
	// EvidenceAttestation is an attestation GitHub holds for the file.
	EvidenceAttestation = "attestation"
	// EvidenceSigstore is a sigstore bundle the publisher serves: over the
	// file, or over a file of checksums that lists it.
	EvidenceSigstore = "sigstore"
)

// Runners a signing workflow may have run on.
const (
	// RunnersHosted is GitHub's own, the default.
	RunnersHosted = "hosted"
	// RunnersAny accepts the publisher's own machines as well.
	RunnersAny = "any"
)

const urlPlaceholder = "{url}"

// Authenticity is the evidence an entry says its publisher offers, and whom each
// must be from. Every piece named is verified; none is optional.
type Authenticity struct {
	// Attestation, when set, is who GitHub's attestation of the file is from.
	Attestation *Identity
	// Sigstore, when set, is a bundle the publisher serves.
	Sigstore *Sigstore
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
	// tool's version and * any run of characters.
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

	return kinds
}

// Signed is where the tool's sigstore bundle is for a platform, and the file of
// checksums it signs, or empty when it signs the tool's file.
func (t Tool) Signed(target platform.Platform) (bundle, checksums string) {
	address, _ := t.Asset(target)

	expand := strings.NewReplacer(
		urlPlaceholder, address,
		versionPlaceholder, t.Version,
		osPlaceholder, named(t.OS, target.OS()),
		archPlaceholder, named(t.Arch, target.Arch()),
	)

	return expand.Replace(t.Authenticity.Sigstore.Bundle), expand.Replace(t.Authenticity.Sigstore.Checksums)
}

// RefFor is the source's ref for a version of the tool.
func (s Source) RefFor(version string) string {
	return strings.ReplaceAll(s.Ref, versionPlaceholder, version)
}

// authenticity, identity and the rest are the manifest as TOML holds it.
type authenticity struct {
	Attestation *identity `toml:"attestation"`
	Sigstore    *sigstore `toml:"sigstore"`
}

type identity struct {
	Source *source `toml:"source"`
	Signer signer  `toml:"signer"`
}

type sigstore struct {
	Bundle    string  `toml:"bundle"`
	Checksums string  `toml:"checksums"`
	Source    *source `toml:"source"`
	Signer    signer  `toml:"signer"`
}

type source struct {
	Repository string `toml:"repository"`
	ID         int64  `toml:"id"`
	OwnerID    int64  `toml:"owner-id"`
	Ref        string `toml:"ref"`
}

type signer struct {
	Workflow string `toml:"workflow"`
	Runners  string `toml:"runners"`
	Issuer   string `toml:"issuer"`
	Subject  string `toml:"subject"`
}

var (
	repositoryName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+$`)
	workflowPath   = regexp.MustCompile(
		`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+/\.github/workflows/[A-Za-z0-9._-]+\.ya?ml$`,
	)
	refPattern = regexp.MustCompile(`^refs/(heads|tags)/[A-Za-z0-9._/{}*+-]+$`)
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

	return checked, nil
}

// checkMaterial checks where a piece of evidence is: an https URL, written whole
// or from the tool's own.
func checkMaterial(where, address string, required bool) error {
	switch {
	case address == "" && !required:
		return nil
	case !strings.HasPrefix(address, "https://") && !strings.HasPrefix(address, urlPlaceholder):
		return fmt.Errorf("%w: %s = %q is not an https URL, nor one made from %s",
			ErrInvalid, where, address, urlPlaceholder)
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
		return invalid("source.ref = %q is not a branch or a tag (refs/tags/%s)", from.Ref, versionPlaceholder)
	case !workflowPath.MatchString(signedBy.Workflow):
		return invalid("signer.workflow = %q is not owner/repository/.github/workflows/<file>", signedBy.Workflow)
	case signedBy.Runners != "" && signedBy.Runners != RunnersHosted && signedBy.Runners != RunnersAny:
		return invalid("signer.runners = %q is neither %s nor %s", signedBy.Runners, RunnersHosted, RunnersAny)
	}

	if err := checkPlaceholders(where+".source.ref", from.Ref, versionPlaceholder); err != nil {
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

	return lines
}
