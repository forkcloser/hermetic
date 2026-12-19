package verify_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/forkcloser/hermetic/internal/digest"
	"github.com/forkcloser/hermetic/internal/verify"
	"github.com/forkcloser/hermetic/internal/verify/verifytest"
)

// gitHubs verifies under both trust roots, as hermetic does.
func gitHubs(t *testing.T) *verify.Verifier {
	t.Helper()

	return &verify.Verifier{Trust: verify.Trust{
		Root: fixture(t, verifytest.TrustRoot), GitHub: fixture(t, verifytest.GitHubTrustRoot),
	}}
}

func releasedFile(t *testing.T) digest.Digest {
	t.Helper()

	file, err := digest.Parse(verifytest.ReleasedFile)
	if err != nil {
		t.Fatal(err)
	}

	return file
}

func TestReleasedIsWhatGitHubStatesOfARelease(t *testing.T) {
	t.Parallel()

	stated, err := gitHubs(t).Released(t.Context(), fixture(t, verifytest.Released), releasedFile(t))
	if err != nil {
		t.Fatal(err)
	}

	err = stated.Of(
		verifytest.ReleasedRepository, verifytest.ReleasedRepositoryID, verifytest.ReleasedOwnerID,
		verifytest.ReleasedTag,
	)
	if err != nil {
		t.Fatal(err)
	}

	for title, other := range map[string]error{
		"another repository": stated.Of(
			"uutils/findutils", verifytest.ReleasedRepositoryID, verifytest.ReleasedOwnerID, verifytest.ReleasedTag,
		),
		"another repository's id": stated.Of(
			verifytest.ReleasedRepository, 1, verifytest.ReleasedOwnerID, verifytest.ReleasedTag,
		),
		"another owner's id": stated.Of(
			verifytest.ReleasedRepository, verifytest.ReleasedRepositoryID, 1, verifytest.ReleasedTag,
		),
		"another tag": stated.Of(
			verifytest.ReleasedRepository, verifytest.ReleasedRepositoryID, verifytest.ReleasedOwnerID, "0.12.1",
		),
	} {
		if !errors.Is(other, verify.ErrIdentity) {
			t.Errorf("%s: got %v, want another identity", title, other)
		}
	}
}

func TestReleasedRefusesWhatGitHubDidNotState(t *testing.T) {
	t.Parallel()

	whole := fixture(t, verifytest.Released)

	// A file the statement does not list.
	_, err := gitHubs(t).Released(t.Context(), whole, digest.Of([]byte("another file")))
	if !errors.Is(err, verify.ErrEvidence) {
		t.Errorf("another file: got %v, want evidence refused", err)
	}

	// The statement, one character of its base64 changed.
	marker := []byte(`"payload": "`)
	if !bytes.Contains(whole, marker) {
		marker = []byte(`"payload":"`)
	}

	at := bytes.Index(whole, marker) + len(marker) + 40

	altered := bytes.Clone(whole)
	if altered[at] == 'A' {
		altered[at] = 'B'
	} else {
		altered[at] = 'A'
	}

	if _, err = gitHubs(t).Released(t.Context(), altered, releasedFile(t)); !errors.Is(err, verify.ErrEvidence) {
		t.Errorf("an altered statement: got %v, want evidence refused", err)
	}

	// The public sigstore's authority is not GitHub's: under its trust root
	// alone, GitHub's statement holds for nothing, and a workflow's
	// attestation is no statement of GitHub's.
	public := &verify.Verifier{Trust: verify.Trust{GitHub: fixture(t, verifytest.TrustRoot)}}
	if _, err = public.Released(t.Context(), whole, releasedFile(t)); !errors.Is(err, verify.ErrEvidence) {
		t.Errorf("under the public trust root: got %v, want evidence refused", err)
	}

	_, err = gitHubs(t).Released(t.Context(), fixture(t, attestation), digest.Of(fixture(t, sbom)))
	if !errors.Is(err, verify.ErrEvidence) {
		t.Errorf("a workflow's attestation: got %v, want evidence refused", err)
	}

	// And GitHub's statement is no attestation of a workflow.
	if _, err = gitHubs(t).Signed(t.Context(), whole, releasedFile(t)); !errors.Is(err, verify.ErrEvidence) {
		t.Errorf("as a workflow's: got %v, want evidence refused", err)
	}
}
