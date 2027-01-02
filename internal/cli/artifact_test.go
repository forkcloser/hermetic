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
		"CORPUS=" + corpus + "/corpus\t", "WORDS=" + words + "\t",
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

// releasedArtifactRig is [releasedRig], with a file of each release the project
// uses and never runs, and one that has no version.
func releasedArtifactRig(t *testing.T) rig {
	t.Helper()

	rigged := releasedRig(t)

	for _, version := range []string{"1.0.0", "1.1.0", "1.2.0"} {
		rigged.publisher.Set("/"+greetRepository+"/releases/download/v"+version+"/notes.txt",
			[]byte("notes of "+version+"\n"))
	}

	rigged.publisher.Set("/words/words.txt", []byte("one two\n"))

	rigged.write(rigged.read(rigged.manifestPath()) + `
[artifacts.notes]
source = "` + rigged.publisher.URL + `/` + greetRepository + `/releases/download/{tag}/notes.txt"
version = "1.0.0"   # the notes read
tag = "v{version}"
opt-out.authenticity = "a test's file, signed by nobody"

[artifacts.words]
source = "` + rigged.publisher.URL + `/words/words.txt"
opt-out.authenticity = "a test's file, signed by nobody"
`)
	rigged.must("lock")

	return rigged
}

// A package with no version is the file at its address. When its publisher
// serves another there, the refusal names a command that takes it: the package
// alone, which has no version to be named with.
func TestAReplacedFileWithNoVersionIsTakenByItsName(t *testing.T) {
	t.Parallel()

	rigged := artifactRig(t)
	rigged.publisher.Set(
		"/words/more.tar.gz",
		releasetest.TarGz(t, releasetest.File{Name: "more.txt", Body: "one two"}),
	)

	const entry = "[artifacts.more]\n"

	rigged.write(rigged.read(rigged.manifestPath()) + entry + `source = "` + rigged.publisher.URL +
		`/words/more.tar.gz"` + "\nopt-out.authenticity = \"a test's file, signed by nobody\"\n")
	rigged.must("lock")

	// Described otherwise, the package is resolved again.
	rigged.publisher.Set("/words/more.tar.gz", releasetest.TarGz(t, releasetest.File{Name: "more.txt", Body: "three"}))
	rigged.write(strings.Replace(rigged.read(rigged.manifestPath()), entry, entry+"extract = true\n", 1))

	const taking = "hermetic update --allow-replaced more"

	refused := rigged.hermetic(rigged.environ(), "lock")
	if refused.status != cli.ExitUnverified || !strings.HasSuffix(refused.stderr, taking+"\n") ||
		strings.Contains(refused.stderr, "version") {
		t.Fatalf("lock of a replaced file: %+v; want exit %d, naming %q and no version", refused,
			cli.ExitUnverified, taking)
	}

	// It has no version to move to, and none to be named with.
	for _, line := range [][]string{{"update", "more"}, {"update", "--allow-replaced", "more@1"}} {
		if left := rigged.hermetic(rigged.environ(), line...); left.status != cli.ExitFailure ||
			!strings.Contains(left.stderr, "more has no version") || !strings.Contains(left.stderr, taking) {
			t.Errorf("%v: %+v; want it refused, naming %q", line, left, taking)
		}
	}

	if took := rigged.hermetic(rigged.environ(), "update", "--allow-replaced", "more"); took.status != 0 {
		t.Fatalf("%s: %+v", taking, took)
	}

	where := strings.TrimSpace(rigged.must("path", "more"))
	if read := rigged.read(filepath.Join(where, "more.txt")); read != "three" {
		t.Errorf("path more, after the file was taken: %s holds %q", where, read)
	}

	rigged.must("verify")

	// Replaced again, with its entry as it was: nothing but the command says
	// the file is to be resolved again.
	rigged.publisher.Set("/words/more.tar.gz", releasetest.TarGz(t, releasetest.File{Name: "more.txt", Body: "five"}))

	if changed := rigged.hermetic(rigged.environ(), "verify"); changed.status != cli.ExitUnverified {
		t.Errorf("verify of a file replaced since: %+v; want exit %d", changed, cli.ExitUnverified)
	}

	if took := rigged.hermetic(rigged.environ(), "update", "--allow-replaced", "more"); took.status != 0 {
		t.Fatalf("%s, its entry unchanged: %+v", taking, took)
	}

	where = strings.TrimSpace(rigged.must("path", "more"))
	if read := rigged.read(filepath.Join(where, "more.txt")); read != "five" {
		t.Errorf("path more, after the file was taken again: %s holds %q", where, read)
	}

	rigged.must("verify")
}

func TestAnArtifactIsUpdatedAsAToolIs(t *testing.T) {
	t.Parallel()

	rigged := releasedArtifactRig(t)
	before := rigged.read(rigged.manifestPath())

	outdated := rigged.must("outdated")
	if !strings.Contains(outdated, "notes 1.0.0 → 1.1.0, published") || strings.Contains(outdated, "words") {
		t.Errorf("outdated: %q", outdated)
	}

	ran := rigged.hermetic(rigged.environ(), "update")
	if ran.status != 0 || ran.stdout != "greet 1.0.0 → 1.1.0\nnotes 1.0.0 → 1.1.0\n" {
		t.Fatalf("update: status %d, stdout %q, stderr %q", ran.status, ran.stdout, ran.stderr)
	}

	// The versions' bytes, and no other: the comments are still there.
	if got, want := rigged.read(rigged.manifestPath()), strings.ReplaceAll(before, `"1.0.0"`, `"1.1.0"`); got != want {
		t.Errorf("the manifest:\n%s\nwant:\n%s", got, want)
	}

	// The version named, inside the cooldown: taken, and said to be young.
	ran = rigged.hermetic(rigged.environ(), "update", "notes@1.2.0")
	if ran.status != 0 || ran.stdout != "notes 1.1.0 → 1.2.0\n" ||
		!strings.Contains(ran.stderr, "inside the cooldown") {
		t.Fatalf("update notes@1.2.0: status %d, stdout %q, stderr %q", ran.status, ran.stdout, ran.stderr)
	}

	shown := rigged.must("show", "notes")
	for _, line := range []string{
		"notes 1.2.0\n", "every platform\n",
		"  url\t" + rigged.publisher.URL + "/" + greetRepository + "/releases/download/v1.2.0/notes.txt\n",
		"gives up\tauthenticity: a test's file, signed by nobody\n",
	} {
		if !strings.Contains(shown, line) {
			t.Errorf("show does not say %q:\n%s", line, shown)
		}
	}

	if where := rigged.must("path", "notes"); rigged.read(strings.TrimSpace(where)) != "notes of 1.2.0\n" {
		t.Errorf("path: %q", where)
	}

	// One file, with no version, is nothing an update moves.
	if ran = rigged.hermetic(rigged.environ(), "update", "words"); ran.status != cli.ExitFailure ||
		!strings.Contains(ran.stderr, "words has no version") {
		t.Errorf("update words: %+v", ran)
	}

	if ran = rigged.hermetic(rigged.environ(), "update", "nothing"); ran.status != cli.ExitUnknown {
		t.Errorf("update nothing: %+v", ran)
	}
}

func TestAnArtifactIsRemovedAsAToolIs(t *testing.T) {
	t.Parallel()

	rigged := releasedArtifactRig(t)

	rigged.must("remove", "notes")

	if written := rigged.read(rigged.manifestPath()); strings.Contains(written, "notes") ||
		!strings.Contains(written, "[artifacts.words]") || !strings.Contains(written, "[tools.greet]") {
		t.Errorf("the manifest:\n%s", written)
	}

	if listed := rigged.must("list"); strings.Contains(listed, "notes") || !strings.Contains(listed, "words") {
		t.Errorf("list: %q", listed)
	}

	if gone := rigged.hermetic(rigged.environ(), "show", "notes"); gone.status != cli.ExitUnknown ||
		!strings.Contains(gone.stderr, "greet, words") {
		t.Errorf("show notes: %+v", gone)
	}
}
