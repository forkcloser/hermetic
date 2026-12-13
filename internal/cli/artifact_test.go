package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/releasetest"
)

// artifacts is what a manifest says of two files the project uses and never
// runs: an archive, unpacked, and a file kept as it is.
func (r rig) artifacts() string {
	return `
[artifacts.corpus]
source = "` + r.publisher.URL + `/corpus/{tag}/corpus-{version}.tar.gz"
version = "2026.10"
tag = "r{version}"
extract = true
opt-out.authenticity = "a test's file, signed by nobody"

[artifacts.words]
source = "` + r.publisher.URL + `/words/words.txt"
opt-out.authenticity = "a test's file, signed by nobody"
`
}

func artifactRig(t *testing.T) rig {
	t.Helper()

	rigged := newRig(t)
	rigged.publisher.Set("/corpus/r2026.10/corpus-2026.10.tar.gz", releasetest.TarGz(t,
		releasetest.File{Name: "corpus/a.txt", Body: "first"},
		releasetest.File{Name: "corpus/run", Body: "#!/bin/sh\n", Executable: true}))
	rigged.publisher.Set("/words/words.txt", []byte("one two\n"))

	written, err := os.ReadFile(filepath.Join(rigged.project, ".hermetic", "hermetic.toml"))
	if err != nil {
		t.Fatal(err)
	}

	rigged.write(strings.Replace(string(written), `WHERE = "{project}"`,
		`WHERE = "{project}", CORPUS = "{path:corpus}/corpus", WORDS = "{path:words}", GREET = "{path:greet}"`, 1) +
		rigged.artifacts())

	return rigged
}

func TestArtifactsAreFetchedAndTheProjectIsToldWhere(t *testing.T) {
	t.Parallel()

	rigged := artifactRig(t)

	if stale := rigged.hermetic(rigged.environ(), "install"); stale.status != cli.ExitStale {
		t.Errorf("install before lock: %+v", stale)
	}

	rigged.must("lock")

	listed := rigged.must("list")
	for _, line := range []string{
		"corpus\t2026.10\tgives up authenticity\tvouched for by its digest alone\tartifact\n",
		"words\t\tgives up authenticity\tvouched for by its digest alone\tartifact\n",
	} {
		if !strings.Contains(listed, line) {
			t.Errorf("list has no %q:\n%s", line, listed)
		}
	}

	corpus := strings.TrimSpace(rigged.must("path", "corpus"))

	if read, err := os.ReadFile(filepath.Join(corpus, "corpus", "a.txt")); err != nil || string(read) != "first" {
		t.Errorf("path corpus is %s, where corpus/a.txt holds %q, %v", corpus, read, err)
	}

	words := strings.TrimSpace(rigged.must("path", "words"))

	if read, err := os.ReadFile(words); err != nil || string(read) != "one two\n" {
		t.Errorf("path words is %s, which holds %q, %v", words, read, err)
	}

	// The project's variables say where each is, a tool's directory included.
	explained := rigged.must("exec", "--explain")
	for _, line := range []string{
		"CORPUS=" + filepath.Join(corpus, "corpus") + "\t", "WORDS=" + words + "\t",
		"GREET=" + strings.TrimSpace(rigged.must("path", "greet")) + "\t",
	} {
		if !strings.Contains(explained, line) {
			t.Errorf("exec --explain has no %q:\n%s", line, explained)
		}
	}

	// Nothing an artifact holds is a name of the environment.
	if ran := rigged.child(rigged.environ(), "exec", "--", "run"); ran.status != cli.ExitNotFound {
		t.Errorf("exec of a program inside an artifact: %+v", ran)
	}

	if got := rigged.hermetic(rigged.environ(), "path", "absent"); got.status != cli.ExitUnknown {
		t.Errorf("path of what the project has not: %+v", got)
	}
}

func TestAnArtifactThatChangesIsStale(t *testing.T) {
	t.Parallel()

	rigged := artifactRig(t)
	rigged.must("lock")

	written, err := os.ReadFile(filepath.Join(rigged.project, ".hermetic", "hermetic.toml"))
	if err != nil {
		t.Fatal(err)
	}

	rigged.write(strings.Replace(string(written), "/words/words.txt", "/words/other.txt", 1))

	if stale := rigged.hermetic(rigged.environ(), "install"); stale.status != cli.ExitStale ||
		!strings.Contains(stale.stderr, "words changed in the manifest") {
		t.Errorf("install with an artifact changed: %+v", stale)
	}

	// A variable that names an artifact the manifest has not is an error of the
	// manifest; without it, the lock holds what the manifest dropped.
	without := strings.Replace(string(written), rigged.artifacts(), "", 1)
	rigged.write(without)

	if invalid := rigged.hermetic(rigged.environ(), "install"); invalid.status != cli.ExitFailure ||
		!strings.Contains(invalid.stderr, "{path:corpus} names no tool and no artifact") {
		t.Errorf("install with a variable that names an artifact dropped: %+v", invalid)
	}

	rigged.write(strings.Replace(without,
		`, CORPUS = "{path:corpus}/corpus", WORDS = "{path:words}", GREET = "{path:greet}"`, "", 1))

	if stale := rigged.hermetic(rigged.environ(), "install"); stale.status != cli.ExitStale ||
		!strings.Contains(stale.stderr, "corpus is in the lock and no longer in the manifest") {
		t.Errorf("install with the artifacts dropped: %+v", stale)
	}

	rigged.must("lock")
	rigged.must("install")
}
