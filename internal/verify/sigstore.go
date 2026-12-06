package verify

import (
	"context"
	"encoding/hex"
	"fmt"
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

	once     sync.Once
	material root.TrustedMaterial
	failed   error
}

// Bundle verifies a sigstore bundle, as JSON, over the file with a digest: that
// its signature holds, that its certificate was issued by the trust root's
// authority and logged, that the signature was logged while the certificate was
// valid, and that the certificate is the identity's. A bundle that signs a
// statement must make it about that file.
func (v *Verifier) Bundle(ctx context.Context, content []byte, file digest.Digest, who Identity) (Statement, error) {
	v.once.Do(func() { v.material, v.failed = v.Trust.material(ctx) })

	if v.failed != nil {
		return Statement{}, v.failed
	}

	var read bundle.Bundle

	if err := read.UnmarshalJSON(content); err != nil {
		return Statement{}, fmt.Errorf("%w: not a sigstore bundle: %w", ErrEvidence, err)
	}

	raw, err := hex.DecodeString(file.Hex())
	if err != nil {
		return Statement{}, fmt.Errorf("%w: %w", ErrEvidence, err)
	}

	verifier, err := verify.NewVerifier(
		v.material,
		verify.WithSignedCertificateTimestamps(1),
		verify.WithTransparencyLog(1),
		verify.WithObserverTimestamps(1),
	)
	if err != nil {
		return Statement{}, fmt.Errorf("%w: %w", ErrTrust, err)
	}

	// The identity is checked below, field by field, so that a refusal names
	// what the certificate says and what was named.
	result, err := verifier.Verify(
		&read,
		verify.NewPolicy(verify.WithArtifactDigest(file.Algorithm(), raw), verify.WithoutIdentitiesUnsafe()),
	)
	if err != nil {
		return Statement{}, fmt.Errorf("%w: %w", ErrEvidence, err)
	}

	if result.Signature == nil || result.Signature.Certificate == nil {
		return Statement{}, fmt.Errorf("%w: it is signed with a key, and no certificate names its holder", ErrIdentity)
	}

	holder := result.Signature.Certificate

	if err := who.check(certificate{
		Issuer: holder.Issuer, Subject: holder.SubjectAlternativeName,
		Signer: holder.BuildSignerURI, Runner: holder.RunnerEnvironment,
		Repository: holder.SourceRepositoryURI, Ref: holder.SourceRepositoryRef,
		RepositoryID: holder.SourceRepositoryIdentifier, OwnerID: holder.SourceRepositoryOwnerIdentifier,
	}); err != nil {
		return Statement{}, err
	}

	if result.Statement == nil {
		return Statement{}, nil
	}

	return Statement{Predicate: result.Statement.GetPredicateType()}, nil
}
