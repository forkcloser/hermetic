package verify

import (
	"context"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/verify"

	"github.com/forkcloser/hermetic/internal/digest"
)

// Predicates that say how a file was built.
const (
	provenanceV1  = "https://slsa.dev/provenance/v1"
	provenanceV02 = "https://slsa.dev/provenance/v0.2"
)

// Statement is what a bundle that holds says.
type Statement struct {
	// Predicate is the type of the statement signed about the file, and empty
	// when the file itself was signed.
	Predicate string
}

// Provenance reports whether the statement says how the file was built.
func (s Statement) Provenance() bool {
	return s.Predicate == provenanceV1 || s.Predicate == provenanceV02
}

// Verifier verifies evidence. The zero value is not usable; a Verifier is safe
// for use by several goroutines.
type Verifier struct {
	// Trust is where the trust root comes from.
	Trust Trust

	public, gitHub loaded
}

// loaded is a trust root, had once for all the evidence a Verifier verifies.
type loaded struct {
	once     sync.Once
	material root.TrustedMaterial
	failed   error
}

func (l *loaded) get(load func() (root.TrustedMaterial, error)) (root.TrustedMaterial, error) {
	l.once.Do(func() { l.material, l.failed = load() })

	return l.material, l.failed
}

// Holder is what the certificate of a signature that holds says of who signed.
// It is who signed, and no judgement of whether that is who should have.
type Holder struct {
	// Issuer vouches for Subject.
	Issuer, Subject string
	// Workflow is the signing workflow, as owner/repository/path, and Runner
	// where it ran, when GitHub's Actions issued the certificate.
	Workflow, Runner string
	// Repository is the repository built, as owner/repository, with GitHub's
	// numbers for it and its owner, and Ref the ref built.
	Repository, Ref       string
	RepositoryID, OwnerID string
	// Statement is what was signed about the file.
	Statement Statement
}

// Accounts reports whether a repository accounts for the holder: nil when the
// holder is a workflow, run on a runner GitHub hosts, that built the source at
// its ref, and that is either in the source repository or the one trusted, as
// owner/repository/path. A workflow elsewhere that nobody trusted is
// [ErrOutsider]; anything else is [ErrIdentity], naming what the certificate
// says.
//
// It is how an identity is first written: from the repository its owner named,
// never from what a signature says of itself.
func (h Holder) Accounts(source Source, trusted string) error {
	refuse := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrIdentity, fmt.Sprintf(format, args...))
	}

	switch {
	case h.Issuer != actionsIssuer || h.Runner != hostedRunner:
		return refuse("it is signed by %q, vouched for by %q, on a runner that is %q: "+
			"not a workflow on a runner GitHub hosts", h.Subject, h.Issuer, h.Runner)
	case h.Repository != source.Repository ||
		h.RepositoryID != strconv.FormatInt(source.ID, 10) || h.OwnerID != strconv.FormatInt(source.OwnerID, 10):
		return refuse("it was built from %s (repository %s, owner %s), and %s is repository %d, owner %d",
			h.Repository, h.RepositoryID, h.OwnerID, source.Repository, source.ID, source.OwnerID)
	case !matchRef(source.Ref, h.Ref):
		return refuse("it was built from %s, and %s is named", h.Ref, source.Ref)
	case h.Workflow != trusted && !strings.HasPrefix(h.Workflow, source.Repository+"/"):
		return fmt.Errorf("%w: it is signed by %s, which is not in %s", ErrOutsider, h.Workflow, source.Repository)
	}

	return nil
}

// Bundle verifies a sigstore bundle, as JSON, over the file with a digest: that
// its signature holds, that its certificate was issued by the trust root's
// authority and logged, that the signature was logged while the certificate was
// valid, and that the certificate is the identity's. A bundle that signs a
// statement must make it about that file.
func (v *Verifier) Bundle(ctx context.Context, content []byte, file digest.Digest, who Identity) (Statement, error) {
	found, statement, err := v.held(ctx, content, file)
	if err != nil {
		return Statement{}, err
	}

	if err := who.check(found); err != nil {
		return Statement{}, err
	}

	return statement, nil
}

// Signed verifies a sigstore bundle as [Verifier.Bundle] does, but for the
// identity: it returns who signed. It is for whoever has yet to decide whom to
// trust, and establishes nothing about the file until they have.
func (v *Verifier) Signed(ctx context.Context, content []byte, file digest.Digest) (Holder, error) {
	found, statement, err := v.held(ctx, content, file)
	if err != nil {
		return Holder{}, err
	}

	workflow, _, _ := strings.Cut(strings.TrimPrefix(found.Signer, gitHub), "@")

	return Holder{
		Issuer: found.Issuer, Subject: found.Subject, Workflow: workflow, Runner: found.Runner,
		Repository: strings.TrimPrefix(found.Repository, gitHub), Ref: found.Ref,
		RepositoryID: found.RepositoryID, OwnerID: found.OwnerID, Statement: statement,
	}, nil
}

// held verifies everything of a bundle but whose it is, and returns what its
// certificate says.
func (v *Verifier) held(ctx context.Context, content []byte, file digest.Digest) (certificate, Statement, error) {
	material, err := v.public.get(func() (root.TrustedMaterial, error) { return v.Trust.public(ctx) })
	if err != nil {
		return certificate{}, Statement{}, err
	}

	var read bundle.Bundle

	if err = read.UnmarshalJSON(content); err != nil {
		return certificate{}, Statement{}, fmt.Errorf("%w: not a sigstore bundle: %w", ErrEvidence, err)
	}

	raw, err := hex.DecodeString(file.Hex())
	if err != nil {
		return certificate{}, Statement{}, fmt.Errorf("%w: %w", ErrEvidence, err)
	}

	verifier, err := verify.NewVerifier(
		material,
		verify.WithSignedCertificateTimestamps(1),
		verify.WithTransparencyLog(1),
		verify.WithObserverTimestamps(1),
	)
	if err != nil {
		return certificate{}, Statement{}, fmt.Errorf("%w: %w", ErrTrust, err)
	}

	// The identity is checked by the caller, field by field, so that a refusal
	// names what the certificate says and what was named.
	result, err := verifier.Verify(
		&read,
		verify.NewPolicy(verify.WithArtifactDigest(file.Algorithm(), raw), verify.WithoutIdentitiesUnsafe()),
	)
	if err != nil {
		return certificate{}, Statement{}, fmt.Errorf("%w: %w", ErrEvidence, err)
	}

	if result.Signature == nil || result.Signature.Certificate == nil {
		return certificate{}, Statement{}, fmt.Errorf(
			"%w: it is signed with a key, and no certificate names its holder", ErrIdentity,
		)
	}

	holder := result.Signature.Certificate

	found := certificate{
		Issuer: holder.Issuer, Subject: holder.SubjectAlternativeName,
		Signer: holder.BuildSignerURI, Runner: holder.RunnerEnvironment,
		Repository: holder.SourceRepositoryURI, Ref: holder.SourceRepositoryRef,
		RepositoryID: holder.SourceRepositoryIdentifier, OwnerID: holder.SourceRepositoryOwnerIdentifier,
	}

	if result.Statement == nil {
		return found, Statement{}, nil
	}

	return found, Statement{Predicate: result.Statement.GetPredicateType()}, nil
}
