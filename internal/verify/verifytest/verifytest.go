// Package verifytest holds a real signed release for tests: one file of
// packcloser/curl v8.23.0.5, built from its tag and signed by a release lane that
// lives in another repository, with the evidence published for it and sigstore's
// public trust root as it was when they were taken.
package verifytest

import (
	"embed"
	"testing"
)

//go:embed release
var release embed.FS

const (
	// File is the name of the release's file.
	File = "curl_8.23.0.5_linux_amd64.tar.gz.sbom.json"
	// Attestation is the attestation GitHub holds for [File]: a sigstore bundle
	// that states how it was built.
	Attestation = File + ".attestation.json"
	// Checksums is the release's file of checksums, which lists [File].
	Checksums = "checksums.txt"
	// Signature is the sigstore bundle that signs [Checksums].
	Signature = Checksums + ".sigstore.json"
	// TrustRoot is sigstore's trusted_root.json.
	TrustRoot = "trusted_root.json"

	// Version is the release's version.
	Version = "v8.23.0.5"
	// Tag is the ref the release was built from.
	Tag = "refs/tags/" + Version
	// Repository is the source the release was built from.
	Repository = "packcloser/curl"
	// RepositoryID is GitHub's number for [Repository].
	RepositoryID = 1368697612
	// OwnerID is GitHub's number for the owner of [Repository].
	OwnerID = 361740014
	// Workflow is the workflow that signed.
	Workflow = "farcloser/limen/.github/workflows/limen-release-matrix.yaml"
)

// Read is one of the release's files, by the names above.
func Read(t *testing.T, name string) []byte {
	t.Helper()

	content, err := release.ReadFile("release/" + name)
	if err != nil {
		t.Fatal(err)
	}

	return content
}
