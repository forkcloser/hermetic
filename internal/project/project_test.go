package project_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/project"
)

const minimal = "schema = 1\nplatforms = [\"linux/amd64\"]\n"

// tree is a directory tree under test; its paths are physical, as the package
// returns them.
type tree struct {
	t    *testing.T
	root string
}

func newTree(t *testing.T) tree {
	t.Helper()

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	return tree{t: t, root: root}
}

func (tr tree) path(parts ...string) string {
	return filepath.Join(append([]string{tr.root}, parts...)...)
}

func (tr tree) write(content string, parts ...string) {
	tr.t.Helper()

	path := tr.path(parts...)

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		tr.t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		tr.t.Fatal(err)
	}
}

func (tr tree) directory(parts ...string) string {
	tr.t.Helper()

	if err := os.MkdirAll(tr.path(parts...), 0o755); err != nil {
		tr.t.Fatal(err)
	}

	return tr.path(parts...)
}

func (tr tree) manifest(parts ...string) {
	tr.t.Helper()
	tr.write(minimal, append(parts, manifest.Directory, manifest.File)...)
}

func TestFindTheNearestManifestInTheRepository(t *testing.T) {
	t.Parallel()

	files := newTree(t)
	files.directory("repo", ".git")
	files.manifest("repo")
	files.manifest("repo", "services", "api")
	deep := files.directory("repo", "services", "api", "internal", "db")
	beside := files.directory("repo", "docs")

	for start, want := range map[string]string{
		deep:                                  files.path("repo", "services", "api"),
		files.path("repo", "services", "api"): files.path("repo", "services", "api"),
		files.path("repo", "services"):        files.path("repo"),
		beside:                                files.path("repo"),
		files.path("repo"):                    files.path("repo"),
	} {
		found, err := project.Find(start, "")
		if err != nil || found.Dir != want {
			t.Errorf("Find(%s) = %q, %v; want %q", start, found.Dir, err, want)
		}

		if found.Repository != files.path("repo", ".git") {
			t.Errorf("Find(%s): bound to %q, want the repository's git directory", start, found.Repository)
		}
	}
}

func TestFindStopsAtTheRepository(t *testing.T) {
	t.Parallel()

	files := newTree(t)
	files.directory("outer", ".git")
	files.manifest("outer")

	// A clone nested in a repository, and a worktree of it, neither with a
	// manifest: the outer repository's is not theirs.
	nested := files.directory("outer", "vendor", "clone", "src")
	files.directory("outer", "vendor", "clone", ".git")

	worktree := files.directory("outer", ".worktrees", "feature", "src")
	files.write("gitdir: ../../.git/worktrees/feature\n", "outer", ".worktrees", "feature", ".git")

	for _, start := range []string{nested, worktree} {
		if found, err := project.Find(start, ""); !errors.Is(err, project.ErrNone) {
			t.Errorf("Find(%s) = %q, %v; want ErrNone", start, found.Dir, err)
		}
	}

	if found, err := project.Find(files.directory("nowhere", "at", "all"), ""); !errors.Is(err, project.ErrNone) {
		t.Errorf("outside any repository, with no manifest: Find = %q, %v; want ErrNone", found.Dir, err)
	}
}

func TestAWorktreeIsBoundToItsRepository(t *testing.T) {
	t.Parallel()

	files := newTree(t)
	files.directory("repo", ".git", "worktrees", "feature")
	files.write("../..\n", "repo", ".git", "worktrees", "feature", "commondir")
	files.manifest("repo")

	files.manifest("elsewhere", "feature")
	files.write("gitdir: "+files.path("repo", ".git", "worktrees", "feature")+"\n", "elsewhere", "feature", ".git")

	files.directory("repo", ".git", "modules", "sub")
	files.manifest("repo", "sub")
	files.write("gitdir: ../.git/modules/sub\n", "repo", "sub", ".git")

	files.manifest("loose")

	for dir, want := range map[string]string{
		files.path("repo"):                 files.path("repo", ".git"),
		files.path("elsewhere", "feature"): files.path("repo", ".git"),
		files.path("repo", "sub"):          files.path("repo", ".git", "modules", "sub"),
		files.path("loose"):                files.path("loose"),
	} {
		found, err := project.Find(dir, "")
		if err != nil || found.Repository != want {
			t.Errorf("Find(%s): bound to %q, %v; want %q", dir, found.Repository, err, want)
		}
	}
}

func TestFindTheProjectNamed(t *testing.T) {
	t.Parallel()

	files := newTree(t)
	files.manifest("named")
	files.manifest("here")

	found, err := project.Find(files.path("here"), files.path("named"))
	if err != nil || found.Dir != files.path("named") {
		t.Errorf("Find = %q, %v; want the project named", found.Dir, err)
	}

	if found, err := project.Find(files.path("here"), files.path("missing")); !errors.Is(err, project.ErrNone) {
		t.Errorf("a named directory that is not a project: Find = %q, %v; want ErrNone", found.Dir, err)
	}

	files.write("schema = 2\n", "newer", manifest.Directory, manifest.File)

	if _, err := project.Find(files.path("newer"), ""); !errors.Is(err, manifest.ErrNewer) {
		t.Errorf("a manifest of a newer schema: Find = %v, want ErrNewer", err)
	}
}

func TestLock(t *testing.T) {
	t.Parallel()

	files := newTree(t)
	files.manifest("project")

	found, err := project.Find(files.path("project"), "")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := found.Lock(); !errors.Is(err, project.ErrNotLocked) {
		t.Errorf("with no lock: Lock = %v, want ErrNotLocked", err)
	}

	files.write("schema = 1\n", "project", manifest.Directory, lockfile.File)

	if lock, err := found.Lock(); err != nil || len(lock.Tools) != 0 {
		t.Errorf("with an empty lock for an empty manifest: Lock = %v, %v", lock, err)
	}

	files.write("schema = 1\n\n[tools.gone]\nversion = \"v1\"\ndecision = \"sha256:"+
		"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\"\n", "project", manifest.Directory, lockfile.File)

	if _, err := found.Lock(); !errors.Is(err, lockfile.ErrStale) {
		t.Errorf("with a lock for another manifest: Lock = %v, want ErrStale", err)
	}

	files.write("not a lock", "project", manifest.Directory, lockfile.File)

	if _, err := found.Lock(); !errors.Is(err, lockfile.ErrInvalid) {
		t.Errorf("with a lock that is not one: Lock = %v, want ErrInvalid", err)
	}
}
