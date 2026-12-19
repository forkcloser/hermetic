// Package verifytest holds a real signed release for tests: one file of
// packcloser/curl v8.23.0.5, built from its tag and signed by a release lane that
// lives in another repository, with the evidence published for it and sigstore's
// public trust root as it was when they were taken. And what GitHub states of
// another release, one it holds immutable: uutils/coreutils 0.12.0, with the
// trust root of GitHub's own sigstore.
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

const (
	// Released is what GitHub states of the release of [ReleasedRepository]
	// tagged [ReleasedTag]: a sigstore bundle that lists every file of it.
	Released = "coreutils-0.12.0.release.json"
	// GitHubTrustRoot is the trusted_root.json of GitHub's own sigstore.
	GitHubTrustRoot = "github_trusted_root.json"

	// ReleasedFile is the digest of one file [Released] lists,
	// coreutils-0.12.0-aarch64-apple-darwin.tar.gz.
	ReleasedFile = "sha256:7caea447564405b3eb50cce2a89d314df07d1b7a67090dc4cc7c82eba7014052"
	// ReleasedRepository is the repository the release is of.
	ReleasedRepository = "uutils/coreutils"
	// ReleasedRepositoryID is GitHub's number for [ReleasedRepository].
	ReleasedRepositoryID = 11847500
	// ReleasedOwnerID is GitHub's number for the owner of [ReleasedRepository].
	ReleasedOwnerID = 5148717
	// ReleasedTag is the release's tag.
	ReleasedTag = "0.12.0"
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
