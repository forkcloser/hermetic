package project_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/project"
	"github.com/forkcloser/hermetic/internal/textfile"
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

	// Outside any repository the search goes up to the file system's root, past
	// this test's own tree: what it finds there, a project the temporary
	// directory is inside, is not this test's to say. Nothing is found below.
	found, err := project.Find(files.directory("nowhere", "at", "all"), "")
	if !errors.Is(err, project.ErrNone) && (err != nil || strings.HasPrefix(found.Dir, files.root)) {
		t.Errorf("outside any repository, with no manifest: Find = %q, %v; want ErrNone, or a project above %s",
			found.Dir, err, files.root)
	}
}

// The global manifest of a root is in the root's own directory, with its lock
// beside it and no directory of its own, and is bound to that directory: a
// repository the directory happens to be in is not its.
func TestTheGlobalManifestIsInTheDirectoryItself(t *testing.T) {
	t.Parallel()

	files := newTree(t)
	files.directory("repo", ".git")
	config := files.directory("repo", "config")

	if found, err := project.Global(config); !errors.Is(err, project.ErrNoGlobal) {
		t.Errorf("Global, with no manifest = %q, %v; want ErrNoGlobal", found.Dir, err)
	}

	if found, err := project.Global(files.path("nowhere")); !errors.Is(err, project.ErrNoGlobal) {
		t.Errorf("Global, with no directory = %q, %v; want ErrNoGlobal", found.Dir, err)
	}

	// A project's manifest there is not the global one.
	files.manifest("repo", "config")

	if found, err := project.Global(config); !errors.Is(err, project.ErrNoGlobal) {
		t.Errorf("Global, with a project's manifest alone = %q, %v; want ErrNoGlobal", found.Dir, err)
	}

	files.write(minimal+"\n[[include]]\npath = \"more/tools.toml\"\n", "repo", "config", manifest.File)
	files.write(minimal, "repo", "config", "more", "tools.toml")

	found, err := project.Global(config)
	if err != nil {
		t.Fatal(err)
	}

	if !found.Global || found.Dir != config || found.Repository != config {
		t.Errorf("Global = %+v; want the directory, bound to itself", found)
	}

	if found.ManifestPath() != filepath.Join(config, manifest.File) ||
		found.LockPath() != filepath.Join(config, lockfile.File) {
		t.Errorf("the global manifest and its lock are %s and %s; want them in %s",
			found.ManifestPath(), found.LockPath(), config)
	}

	if len(found.Units) != 2 || found.Units[0].ManifestPath != filepath.Join(config, "more", "tools.toml") {
		t.Errorf("the units of a global manifest that includes one: %+v", found.Units)
	}

	// The directory's own project is still found as any is.
	if theirs, err := project.Find(config, ""); err != nil || theirs.Global ||
		theirs.Repository != files.path("repo", ".git") {
		t.Errorf("Find, where a global manifest is too = %+v, %v", theirs, err)
	}
}

func TestAWorktreeIsBoundToItsRepository(t *testing.T) {
	t.Parallel()

	files := newTree(t)
	files.directory("repo", ".git", "worktrees", "feature")
	files.write("../..\n", "repo", ".git", "worktrees", "feature", "commondir")
	files.write(files.path("elsewhere", "feature", ".git")+"\n", "repo", ".git", "worktrees", "feature", "gitdir")
	files.manifest("repo")

	files.manifest("elsewhere", "feature")
	files.write("gitdir: "+files.path("repo", ".git", "worktrees", "feature")+"\n", "elsewhere", "feature", ".git")

	files.directory("repo", ".git", "modules", "sub")
	files.write("[core]\n\tbare = false\n\tworktree = ../../../sub\n[remote \"origin\"]\n\turl = x\n",
		"repo", ".git", "modules", "sub", "config")
	files.manifest("repo", "sub")
	files.write("gitdir: ../.git/modules/sub\n", "repo", "sub", ".git")

	files.manifest("loose")

	// A second project of the repository, where each of its working trees has
	// it.
	files.manifest("repo", "docs", "site")
	files.manifest("elsewhere", "feature", "docs", "site")

	type bound struct{ repository, within string }

	for dir, want := range map[string]bound{
		files.path("repo"):                                 {files.path("repo", ".git"), "."},
		files.path("elsewhere", "feature"):                 {files.path("repo", ".git"), "."},
		files.path("repo", "docs", "site"):                 {files.path("repo", ".git"), "docs/site"},
		files.path("elsewhere", "feature", "docs", "site"): {files.path("repo", ".git"), "docs/site"},
		files.path("repo", "sub"):                          {files.path("repo", ".git", "modules", "sub"), "."},
		files.path("loose"):                                {files.path("loose"), "."},
	} {
		found, err := project.Find(dir, "")
		if err != nil || found.Repository != want.repository || found.Within != want.within {
			t.Errorf("Find(%s): bound to %q, at %q, %v; want %q, at %q",
				dir, found.Repository, found.Within, err, want.repository, want.within)
		}
	}
}

// A ".git" file is the working tree's, written by whoever wrote the tree: one
// that names a repository of the machine binds nothing to it unless that
// repository's git directory names the tree back.
func TestAGitFileIsTakenOnlyWhenNamedBack(t *testing.T) {
	t.Parallel()

	files := newTree(t)
	files.directory("repo", ".git", "worktrees", "feature")
	files.write("../..\n", "repo", ".git", "worktrees", "feature", "commondir")
	files.write(files.path("elsewhere", "feature", ".git")+"\n", "repo", ".git", "worktrees", "feature", "gitdir")
	files.write("[core]\n\tbare = false\n", "repo", ".git", "config")
	files.directory("repo", ".git", "modules", "sub")
	files.write("[core]\n\tworktree = ../../../sub\n", "repo", ".git", "modules", "sub", "config")
	files.manifest("repo")
	files.manifest("elsewhere", "feature")
	files.write("gitdir: "+files.path("repo", ".git", "worktrees", "feature")+"\n", "elsewhere", "feature", ".git")

	// A git directory the tree brings itself names what its author likes:
	// what it says it shares is not taken from it.
	for _, back := range []string{"gitdir", "config"} {
		files.manifest("brought", back)
		files.write("gitdir: .fake\n", "brought", back, ".git")
		files.write(files.path("repo", ".git")+"\n", "brought", back, ".fake", "commondir")
	}

	files.write("../.git\n", "brought", "gitdir", ".fake", "gitdir")
	files.write("[core]\n\tworktree = ..\n", "brought", "config", ".fake", "config")

	for title, tree := range map[string][]string{
		"the repository's git directory":       {files.path("repo", ".git")},
		"a worktree's git directory":           {files.path("repo", ".git", "worktrees", "feature")},
		"a submodule's git directory":          {files.path("repo", ".git", "modules", "sub")},
		"a git directory that is not there":    {files.path("repo", ".git", "worktrees", "gone")},
		"a directory that is no git directory": {files.path("repo")},
		"its own, said to be a worktree's":     {"", "brought", "gitdir"},
		"its own, said to share another's":     {"", "brought", "config"},
	} {
		at := tree[1:]
		if tree[0] != "" {
			at = []string{"unpacked", title}

			files.manifest(at...)
			files.write("gitdir: "+tree[0]+"\n", append(slices.Clone(at), ".git")...)
		}

		found, err := project.Find(files.path(at...), "")
		if err == nil && !strings.HasPrefix(found.Repository, files.path(at...)) {
			t.Errorf("a .git file naming %s: bound to %q; want it refused, or bound to its own directory",
				title, found.Repository)
		}
	}

	// A git directory kept apart names no working tree: the tree is a
	// project, bound to its own directory.
	files.directory("apart.git")
	files.write("[core]\n\tbare = false\n", "apart.git", "config")
	files.manifest("apart")
	files.write("gitdir: "+files.path("apart.git")+"\n", "apart", ".git")

	if found, err := project.Find(files.path("apart"), ""); err != nil || found.Repository != files.path("apart") {
		t.Errorf("a git directory kept apart: bound to %q, %v; want its own directory", found.Repository, err)
	}

	// The worktree the git directory names is still its own.
	found, err := project.Find(files.path("elsewhere", "feature"), "")
	if err != nil || found.Repository != files.path("repo", ".git") {
		t.Errorf("the worktree: bound to %q, %v", found.Repository, err)
	}
}

// A ".git" that is a link to a directory is the working tree's as a ".git"
// file is, and is held to the same: the git directory it leads to is the
// tree's repository only when it names the tree back.
func TestAGitLinkToADirectoryIsTakenAsAGitFileIs(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("a link is not everyone's to make on Windows")
	}

	files := newTree(t)

	linked := func(target string, tree ...string) {
		files.manifest(tree...)

		if err := os.Symlink(target, files.path(append(slices.Clone(tree), ".git")...)); err != nil {
			t.Fatal(err)
		}
	}

	// A git directory kept beside the trees, which names none: each tree is a
	// project, bound to its own directory.
	files.directory("kept", "one.git")
	files.write("[core]\n\tbare = false\n", "kept", "one.git", "config")
	linked(filepath.Join("..", "kept", "one.git"), "one")

	// One that names the tree as its own.
	files.directory("kept", "two.git")
	files.write("[core]\n\tworktree = "+files.path("two")+"\n", "kept", "two.git", "config")
	linked(files.path("kept", "two.git"), "two")

	for tree, want := range map[string]string{
		"one": files.path("one"),
		"two": files.path("kept", "two.git"),
	} {
		found, err := project.Find(files.path(tree, "docs"), "")
		if err != nil || found.Repository != want || found.Dir != files.path(tree) {
			t.Errorf("Find, under %s: the project %q, bound to %q, %v; want %q", tree, found.Dir, found.Repository,
				err, want)
		}
	}

	// A repository of the machine, and a worktree of it, which name other
	// trees than the one that links to them.
	files.directory("repo", ".git", "worktrees", "feature")
	files.write("[core]\n\tbare = false\n", "repo", ".git", "config")
	files.write("../..\n", "repo", ".git", "worktrees", "feature", "commondir")
	files.write(files.path("elsewhere", "feature", ".git")+"\n", "repo", ".git", "worktrees", "feature", "gitdir")
	files.manifest("repo")
	files.directory("kept", "theirs.git")
	files.write("[core]\n\tworktree = "+files.path("repo")+"\n", "kept", "theirs.git", "config")

	for title, target := range map[string]string{
		"the repository's git directory":       files.path("repo", ".git"),
		"a worktree's git directory":           files.path("repo", ".git", "worktrees", "feature"),
		"a git directory that names another":   files.path("kept", "theirs.git"),
		"a directory that is no git directory": files.path("repo"),
		"a link to the repository's, relative": filepath.Join("..", "..", "repo", ".git"),
	} {
		linked(target, "unpacked", title)

		found, err := project.Find(files.path("unpacked", title), "")
		if err == nil && found.Repository != files.path("unpacked", title) {
			t.Errorf("a .git link to %s: bound to %q; want it refused, or bound to its own directory",
				title, found.Repository)
		}
	}
}

// A git directory names other places from where it is: its working tree
// ("../../../sub"), the directory it shares ("../.."). Led to by a link, it is
// read from where it is and not from where the link is, which whoever wrote
// the tree chose: a tree is not bound to a repository by putting a link where
// those paths, taken from it, come back to the tree.
func TestAGitDirectoryLedToByALinkIsReadFromWhereItIs(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("a link is not everyone's to make on Windows")
	}

	files := newTree(t)

	link := func(target string, at ...string) {
		t.Helper()

		if err := os.MkdirAll(filepath.Dir(files.path(at...)), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.Symlink(target, files.path(at...)); err != nil {
			t.Fatal(err)
		}
	}

	// A repository as git makes it, with a submodule and a worktree, each of
	// which names its places by relative paths.
	files.manifest("repo")
	files.write("[core]\n\tbare = false\n", "repo", ".git", "config")
	files.write("[core]\n\tworktree = ../../../sub\n", "repo", ".git", "modules", "sub", "config")
	files.manifest("repo", "sub")
	files.write("../..\n", "repo", ".git", "worktrees", "w", "commondir")
	files.write(files.path("w", ".git")+"\n", "repo", ".git", "worktrees", "w", "gitdir")
	files.manifest("w")

	submodule, worktree := files.path("repo", ".git", "modules", "sub"), files.path("repo", ".git", "worktrees", "w")

	// Their own trees, with a link where git writes a file.
	link(submodule, "repo", "sub", ".git")
	link(worktree, "w", ".git")

	for tree, want := range map[string]string{
		files.path("repo", "sub"): submodule,
		files.path("w"):           files.path("repo", ".git"),
	} {
		found, err := project.Find(tree, "")
		if err != nil || found.Repository != want || found.Within != "." {
			t.Errorf("Find(%s): bound to %q, at %q, %v; want %q", tree, found.Repository, found.Within, err, want)
		}
	}

	// Another tree, linked to the submodule's git directory, with a link
	// placed where "../../../sub", taken from the tree's ".git", is the tree.
	files.manifest("a", "x", "t")
	link(submodule, "a", "x", "t", ".git")
	link(filepath.Join("x", "t"), "a", "sub")

	// The same through a ".git" file that names a link of the tree.
	files.manifest("b", "x", "t")
	link(submodule, "b", "x", "t", "lnk")
	files.write("gitdir: lnk\n", "b", "x", "t", ".git")
	link(filepath.Join("x", "t"), "b", "sub")

	// A second tree linked to the worktree's git directory, which names the
	// first: both links lead to that one directory.
	files.manifest("second")
	link(worktree, "second", ".git")

	// A tree whose ".git" is a link to the worktree's own ".git" file, were it
	// one: what the git directory names is where that file is.
	files.write(files.path("v", ".git")+"\n", "repo", ".git", "worktrees", "v", "gitdir")
	files.write("../..\n", "repo", ".git", "worktrees", "v", "commondir")
	files.manifest("v")
	files.write("gitdir: "+files.path("repo", ".git", "worktrees", "v")+"\n", "v", ".git")
	files.manifest("third")
	link(files.path("v", ".git"), "third", ".git")

	for _, tree := range []string{
		files.path("a", "x", "t"), files.path("b", "x", "t"), files.path("second"), files.path("third"),
	} {
		found, err := project.Find(tree, "")
		if err == nil && found.Repository != tree {
			t.Errorf("Find(%s): bound to %q; want it refused, or bound to its own directory", tree, found.Repository)
		}
	}

	// The refusal names the working tree the git directory has, from where
	// the git directory is.
	if _, err := project.Find(files.path("a", "x", "t"), ""); err == nil ||
		!strings.Contains(err.Error(), files.path("repo", "sub")) {
		t.Errorf("Find from a tree linked to the submodule's git directory = %v; want %s named as its working tree",
			err, files.path("repo", "sub"))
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

func TestAFileOfAProjectIsReadOnlyAsAFile(t *testing.T) {
	t.Parallel()

	// What a repository commits as a link leads where its author likes. The
	// device these lead to ends at once: one with no end, read as a file, is
	// read until no memory is left, and that before the project is allowed.
	link := func(t *testing.T, files tree, parts ...string) {
		t.Helper()

		if runtime.GOOS == "windows" {
			t.Skip("a link is not everyone's to make on Windows")
		}

		path := files.path(parts...)

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.Symlink(os.DevNull, path); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("the manifest", func(t *testing.T) {
		t.Parallel()

		files := newTree(t)
		link(t, files, "project", manifest.Directory, manifest.File)

		if _, err := project.Find(files.path("project"), ""); !errors.Is(err, textfile.ErrNotFile) {
			t.Errorf("Find = %v; want ErrNotFile", err)
		}
	})

	t.Run("the lock", func(t *testing.T) {
		t.Parallel()

		files := newTree(t)
		files.manifest("project")
		link(t, files, "project", manifest.Directory, lockfile.File)

		found, err := project.Find(files.path("project"), "")
		if err != nil {
			t.Fatal(err)
		}

		if _, err := found.Lock(); !errors.Is(err, textfile.ErrNotFile) {
			t.Errorf("Lock = %v; want ErrNotFile", err)
		}
	})

	t.Run("the pointer to a git directory", func(t *testing.T) {
		t.Parallel()

		files := newTree(t)
		files.manifest("project")
		link(t, files, "project", ".git")

		if _, err := project.Find(files.path("project"), ""); !errors.Is(err, textfile.ErrNotFile) {
			t.Errorf("Find = %v; want ErrNotFile", err)
		}
	})

	// The files of the git directory a ".git" file names: the one that names
	// the tree back, the one that says which directory it shares, and its
	// configuration, read when no file names the tree back.
	t.Run("what names a worktree back", func(t *testing.T) {
		t.Parallel()

		files := newTree(t)
		files.manifest("project")
		files.write("gitdir: named\n", "project", ".git")
		link(t, files, "project", "named", "gitdir")

		if _, err := project.Find(files.path("project"), ""); !errors.Is(err, textfile.ErrNotFile) {
			t.Errorf("Find = %v; want ErrNotFile", err)
		}
	})

	t.Run("what names the directory a worktree shares", func(t *testing.T) {
		t.Parallel()

		files := newTree(t)
		files.manifest("project")
		files.write("gitdir: named\n", "project", ".git")
		files.write(files.path("project", ".git")+"\n", "project", "named", "gitdir")
		link(t, files, "project", "named", "commondir")

		if _, err := project.Find(files.path("project"), ""); !errors.Is(err, textfile.ErrNotFile) {
			t.Errorf("Find = %v; want ErrNotFile", err)
		}
	})

	t.Run("the configuration of a git directory", func(t *testing.T) {
		t.Parallel()

		files := newTree(t)
		files.manifest("project")
		files.write("gitdir: named\n", "project", ".git")
		link(t, files, "project", "named", "config")

		if _, err := project.Find(files.path("project"), ""); !errors.Is(err, textfile.ErrNotFile) {
			t.Errorf("Find = %v; want ErrNotFile", err)
		}
	})

	t.Run("a manifest too long to be one", func(t *testing.T) {
		t.Parallel()

		files := newTree(t)
		files.write(minimal+strings.Repeat("# no manifest is this long\n", textfile.Most/27), "project",
			manifest.Directory, manifest.File)

		if _, err := project.Find(files.path("project"), ""); !errors.Is(err, textfile.ErrTooLong) {
			t.Errorf("Find = %v; want ErrTooLong", err)
		}
	})
}
