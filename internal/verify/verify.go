// Package verify establishes who released a file, from the evidence its
// publisher offers and the identity a manifest names.
//
// It is given bytes and returns what holds. It reads nothing of the environment,
// and makes no client of its own: the trust root it keeps is refreshed through
// the one it is given.
package verify

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	// ErrEvidence is the error for evidence that does not hold: a signature
	// that does not verify, or that covers something else.
	ErrEvidence = errors.New("the evidence does not hold")
	// ErrIdentity is the error for evidence that holds, from another publisher
	// than the one named.
	ErrIdentity = errors.New("the evidence is not from the identity named")
	// ErrOutsider is the error for evidence that holds, signed by a workflow
	// that is not in the repository it built and that nobody named.
	ErrOutsider = errors.New("the signing workflow is outside the repository")
	// ErrTrust is the error for a trust root that cannot be had: one that is
	// not a trust root, or that its repository published and that does not
	// hold. A repository that could not be read is not this error: it is the
	// request that failed.
	ErrTrust = errors.New("no trust root")
)

// The issuer of the tokens GitHub gives a workflow's run, and where its
// repositories are.
const (
	actionsIssuer = "https://token.actions.githubusercontent.com"
	gitHub        = "https://github.com/"
	hostedRunner  = "github-hosted"
)

// Identity is who must have signed: a workflow building a source repository, or
// an account.
type Identity struct {
	// Source is the repository the workflow built, when the signer is a
	// workflow.
	Source Source
	// Workflow is the signing workflow, as owner/repository/path. It may be in
	// another repository than the source: a release lane several share.
	Workflow string
	// AnyRunner accepts a run on a runner GitHub does not host.
	AnyRunner bool
	// Issuer and Subject name an account instead: who vouches for it, and the
	// name it is vouched for by.
	Issuer, Subject string
}

// Source is a repository, pinned by name and by the numbers that survive a
// rename or a takeover of the name, at a ref.
type Source struct {
	// Repository is owner/repository.
	Repository string
	// ID and OwnerID are GitHub's numbers for the repository and its owner.
	ID, OwnerID int64
	// Ref is the git ref built: literal, but for "*", any run of characters.
	Ref string
}

// certificate is what a signing certificate says of its holder.
type certificate struct {
	Issuer, Subject                        string
	Signer, Runner                         string
	Repository, Ref, RepositoryID, OwnerID string
}

// check reports how a certificate differs from the identity, each difference
// naming both values; nil when it is the identity's.
func (i Identity) check(found certificate) error {
	var differences []string

	differ := func(what, wanted, got string) {
		if wanted != got {
			differences = append(differences, fmt.Sprintf("%s is %q, and %q is named", what, got, wanted))
		}
	}

	if i.Issuer != "" {
		differ("the issuer", i.Issuer, found.Issuer)
		differ("the subject", i.Subject, found.Subject)
	} else {
		differ("the issuer", actionsIssuer, found.Issuer)
		differ("the source repository", gitHub+i.Source.Repository, found.Repository)
		differ("the source repository's id", strconv.FormatInt(i.Source.ID, 10), found.RepositoryID)
		differ("the source owner's id", strconv.FormatInt(i.Source.OwnerID, 10), found.OwnerID)

		if !matchRef(i.Source.Ref, found.Ref) {
			differ("the source ref", i.Source.Ref, found.Ref)
		}

		// The workflow is named without its ref: the one it ran at is the
		// source's choice, and the source's ref is held above.
		workflow, _, pinned := strings.Cut(found.Signer, "@")
		if !pinned || workflow != gitHub+i.Workflow || found.Subject != found.Signer {
			differ("the signing workflow", gitHub+i.Workflow, found.Signer)
		}

		if !i.AnyRunner {
			differ("the runner", hostedRunner, found.Runner)
		}
	}

	if len(differences) > 0 {
		return fmt.Errorf("%w: %s", ErrIdentity, strings.Join(differences, "; "))
	}

	return nil
}

// matchRef reports whether a ref is one the pattern allows.
func matchRef(pattern, ref string) bool {
	parts := strings.Split(pattern, "*")
	for i, part := range parts {
		parts[i] = regexp.QuoteMeta(part)
	}

	matched, err := regexp.MatchString("^"+strings.Join(parts, ".+")+"$", ref)

	return err == nil && matched
}
