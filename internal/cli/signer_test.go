package cli_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/verify/verifytest"
)

func TestUpdateAcceptsANewSignerOfTheSameSource(t *testing.T) {
	t.Parallel()

	const before = "packcloser/curl/.github/workflows/release-before.yaml"

	rigged := signedRig(t)
	written := filepath.Join(rigged.project, manifest.Directory, manifest.File)
	named := "sbom@" + verifytest.Version

	// The workflow the manifest trusts is not the one that signed.
	rigged.signed(strings.ReplaceAll(attested(rigged)+sigstore(rigged), verifytest.Workflow, before))

	refused := rigged.hermetic(rigged.environ(), "update", named)
	if refused.status != cli.ExitUnverified ||
		!strings.HasSuffix(refused.stderr, ": hermetic update --accept-signer "+named+"\n") {
		t.Errorf("update, the signer changed: %+v; want exit %d, and the command as it was named",
			refused, cli.ExitUnverified)
	}

	accepted := rigged.hermetic(rigged.environ(), "update", "--accept-signer", named)
	if accepted.status != 0 {
		t.Fatalf("update --accept-signer: %+v", accepted)
	}

	for _, kind := range []string{"attestation", "sigstore"} {
		want := "sbom " + verifytest.Version + ": " + kind + " is signed by " + verifytest.Workflow + ", and was by " + before
		if !strings.Contains(accepted.stdout, want) {
			t.Errorf("update --accept-signer did not say %q:\n%s", want, accepted.stdout)
		}
	}

	content, err := os.ReadFile(written)
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(content), before) || strings.Count(string(content), verifytest.Workflow) != 2 {
		t.Errorf("the manifest does not trust the new signer for both kinds:\n%s", content)
	}

	// Locked: what the manifest now says is what was verified.
	rigged.must("install")

	// Nothing to accept the second time, and nothing said.
	if again := rigged.must("update", "--accept-signer", named); strings.Contains(again, "signed by") {
		t.Errorf("update --accept-signer, with nothing changed, said:\n%s", again)
	}

	// Another repository under the same name is no change of signer.
	rigged.signed(strings.ReplaceAll(
		strings.ReplaceAll(attested(rigged)+sigstore(rigged), verifytest.Workflow, before),
		strconv.Itoa(verifytest.RepositoryID), "42",
	))

	elsewhere := rigged.hermetic(rigged.environ(), "update", "--accept-signer", named)
	if elsewhere.status != cli.ExitUnverified || !strings.Contains(elsewhere.stderr, "repository 42") {
		t.Errorf("update --accept-signer, another repository: %+v; want exit %d", elsewhere, cli.ExitUnverified)
	}

	if kept, err := os.ReadFile(written); err != nil || !strings.Contains(string(kept), before) {
		t.Errorf("a refused update rewrote the manifest: %v\n%s", err, kept)
	}
}
