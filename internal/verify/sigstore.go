package verify

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	integrity "go.farcloser.world/integrity/digest"
	"go.farcloser.world/trust/sigstore"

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

// Named is the source under the name the holder's certificate gives it, when
// GitHub's numbers say that it built this very repository: one renamed since
// keeps its numbers, and what it signed before keeps its former name for good.
// Any other source is returned as it is, for [Holder.Accounts] to refuse.
func (h Holder) Named(source Source) Source {
	if h.Repository != "" && h.RepositoryID == strconv.FormatInt(source.ID, 10) &&
		h.OwnerID == strconv.FormatInt(source.OwnerID, 10) {
		source.Repository = h.Repository
	}

	return source
}

// Bundle verifies a sigstore bundle, as JSON, over the file with a digest: that
// its signature holds, that its certificate was issued by the trust root's
// authority and logged, that the signature was logged while the certificate was
// valid, and that the certificate is the identity's. A bundle that signs a
// statement must make it about that file.
func (v *Verifier) Bundle(ctx context.Context, content []byte, file digest.Digest, who Identity) (Statement, error) {
	_, statement, err := v.held(ctx, content, file, who.check)

	return statement, err
}

// Signed verifies a sigstore bundle as [Verifier.Bundle] does, but for the
// identity: it returns who signed. It is for whoever has yet to decide whom to
// trust, and establishes nothing about the file until they have.
func (v *Verifier) Signed(ctx context.Context, content []byte, file digest.Digest) (Holder, error) {
	found, statement, err := v.held(ctx, content, file, func(certificate) error { return nil })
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

// held verifies a bundle under the public sigstore, whose it is being for
// judge to say, field by field, so that a refusal names what the certificate
// says and what was named. It returns what the certificate says.
func (v *Verifier) held(
	ctx context.Context, content []byte, file digest.Digest, judge func(certificate) error,
) (certificate, Statement, error) {
	public, err := v.public.get(func() (sigstore.Authority, error) { return v.Trust.public(ctx) })
	if err != nil {
		return certificate{}, Statement{}, err
	}

	var found certificate

	stated, err := signed(public, content, file, func(signer sigstore.Signer) error {
		found = certificate{
			Issuer: signer.Issuer, Subject: signer.Subject,
			Signer: signer.BuildSignerURI, Runner: signer.RunnerEnvironment,
			Repository: signer.SourceRepositoryURI, Ref: signer.SourceRepositoryRef,
			RepositoryID: signer.SourceRepositoryIdentifier, OwnerID: signer.SourceRepositoryOwnerIdentifier,
		}

		return judge(found)
	})
	if err != nil {
		return certificate{}, Statement{}, err
	}

	return found, Statement{Predicate: stated.Type}, nil
}

// signed asks a sigstore whether a bundle is a publisher's over a file. What
// the publisher refuses is the publisher's error; anything else that does not
// hold is [ErrEvidence].
func signed(
	under sigstore.Authority, content []byte, file digest.Digest, publisher func(sigstore.Signer) error,
) (sigstore.Statement, error) {
	named, err := integrity.Parse(file.String())
	if err != nil {
		return sigstore.Statement{}, fmt.Errorf("%w: %w", ErrEvidence, err)
	}

	stated, err := under.Signed(named, content, publisher)

	switch {
	case err == nil:
		return stated, nil
	case errors.Is(err, ErrIdentity):
		return sigstore.Statement{}, err //nolint:wrapcheck // the publisher's own error, which says what differs.
	default:
		return sigstore.Statement{}, fmt.Errorf("%w: %w", ErrEvidence, err)
	}
}
