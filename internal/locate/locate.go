// Package locate finds the project a directory is in and the repository that
// project is bound to, by looking at directories and at git's own pointer
// files. It reads no manifest: the
// launcher finds a project the same way the command line does.
package locate

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/forkcloser/hermetic/internal/textfile"
)

// ErrNone is the error for a directory that is in no project.
var ErrNone = errors.New("no project here")

const (
	gitName = ".git"
	// Directory is the directory of a project that holds its manifest.
	Directory = ".hermetic"
	// File is the manifest's name in it.
	File = "hermetic.toml"
)

// ManifestPath is where the manifest of a project in dir is.
func ManifestPath(dir string) string {
	return filepath.Join(dir, Directory, File)
}

// Nearest is the closest directory at or above start that holds a manifest,
// looking no further up than the repository start is in. None is [ErrNone].
func Nearest(start string) (string, error) {
	for dir := start; ; dir = filepath.Dir(dir) {
		if exists(ManifestPath(dir)) {
			return dir, nil
		}

		if exists(filepath.Join(dir, gitName)) || filepath.Dir(dir) == dir {
			return "", fmt.Errorf("%w: no %s at or above %s in its repository",
				ErrNone, filepath.Join(Directory, File), start)
		}
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)

	return err == nil
}

// Repository is the directory a project in dir is bound to: the git directory of
// the repository dir is in, the one its worktrees share, or dir itself outside any
// repository. The location of that directory is the one thing a cloned repository
// cannot choose for itself.
func Repository(dir string) (string, error) {
	repository, _, err := Bound(dir)

	return repository, err
}

// Bound is what a project in dir is bound to: the directory [Repository]
// returns, and where dir is within the working tree it is in, as a path under
// the tree's top with "/" between its parts, "." for the top itself and for a
// directory outside any repository. Every working tree of a repository has a
// project at the same place, and two projects of one repository are at two.
func Bound(dir string) (repository, within string, err error) {
	for above := dir; ; above = filepath.Dir(above) {
		git := filepath.Join(above, gitName)

		info, looked := os.Lstat(git)
		if looked == nil {
			switch {
			case info.IsDir():
				repository, err = physical(git)
			case leadsToDirectory(git):
				repository, err = linkedGitDirectory(git, git)
			default:
				repository, err = namedGitDirectory(git)
			}

			if err != nil {
				return "", "", err
			}

			under, err := filepath.Rel(above, dir)
			if err != nil {
				return "", "", fmt.Errorf("%s in %s: %w", dir, above, err)
			}

			return repository, filepath.ToSlash(under), nil
		}

		if filepath.Dir(above) == above {
			return dir, ".", nil
		}
	}
}

// leadsToDirectory reports whether a ".git" that is no directory itself is a
// link to one.
func leadsToDirectory(git string) bool {
	info, err := os.Stat(git)
	if err != nil {
		return false
	}

	return info.IsDir()
}

// namedGitDirectory is the git directory a ".git" file names, when it is the
// tree's to be bound to ([linkedGitDirectory]).
func namedGitDirectory(file string) (string, error) {
	own, err := pointer(file, "gitdir: ")
	if err != nil {
		return "", err
	}

	return linkedGitDirectory(file, own)
}

// linkedGitDirectory is the git directory a ".git" that is not one leads to: a
// file names the worktree's own directory, which names the one shared with the
// repository it was added to; a submodule's has no such second step, and is its
// own. A link to a directory leads to one as a file names one.
//
// Either is in the working tree, where whoever wrote the tree wrote it: an
// unpacked archive can name any repository of the machine. The directory is
// taken only when it points back at the ".git" that leads to it, and it may be
// the tree's own too: the one it says it shares is taken only when it is
// among that one's worktrees, where nobody writes but git on this machine.
//
// A git directory that names no working tree at all (git writes none for
// --separate-git-dir) binds the tree to its own directory, as one outside
// any repository is: nothing allowed elsewhere is reached that way.
//
// The git directory is the directory itself, whatever name led to it: what it
// holds names other places from where it is. Read by a link's name, its
// "../../../sub" would be taken from where the link is, which the tree chose.
func linkedGitDirectory(file, own string) (string, error) {
	own, err := physical(own)
	if err != nil {
		return "", err
	}

	err = namedBack(file, own)
	if errors.Is(err, errUnnamed) {
		return physical(filepath.Dir(file))
	}

	if err != nil {
		return "", err
	}

	shared, err := pointer(filepath.Join(own, "commondir"), "")
	if errors.Is(err, fs.ErrNotExist) {
		return own, nil
	}

	if err != nil {
		return "", err
	}

	if !same(filepath.Dir(own), filepath.Join(shared, "worktrees")) {
		return own, nil
	}

	return physical(shared)
}

// errUnnamed is a git directory that names no working tree.
var errUnnamed = errors.New("the git directory names no working tree")

// namedBack fails unless the git directory a ".git" leads to says that ".git",
// or its directory, is its own: a worktree's git directory has a "gitdir" file
// that names the ".git" file, and any other, a submodule's included, a
// core.worktree that names the directory the file is in.
func namedBack(file, own string) error {
	refused := func(why string) error {
		return fmt.Errorf("%w: %s names the git directory %s, %s: it is not taken as that repository's",
			ErrNone, file, own, why)
	}

	back, err := pointer(filepath.Join(own, "gitdir"), "")

	switch {
	case err == nil:
		if !sameName(back, file) {
			return refused("which names " + back + " as its working tree's")
		}

		return nil
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}

	tree, err := worktree(own)
	if err != nil {
		return err
	}

	if tree == "" {
		return errUnnamed
	}

	if !same(tree, filepath.Dir(file)) {
		return refused("whose working tree is " + tree)
	}

	return nil
}

// sameName reports whether two paths are one name in one directory. It is not
// [same]: a ".git" that is a link leads to the git directory itself, as every
// other link to that directory does, and only one of them is where the git
// directory says its working tree's is.
func sameName(one, other string) bool {
	return filepath.Base(one) == filepath.Base(other) && same(filepath.Dir(one), filepath.Dir(other))
}

// same reports whether two paths are one file, both of them there.
func same(one, other string) bool {
	first, firstErr := physical(one)
	second, secondErr := physical(other)

	return firstErr == nil && secondErr == nil && first == second
}

// worktree is core.worktree of the configuration of a git directory, taken
// from that directory when relative, and empty when the configuration has
// none. It reads what git writes there, and no more of git's syntax: a value
// written another way names no working tree this package knows.
func worktree(gitDirectory string) (string, error) {
	file := filepath.Join(gitDirectory, "config")

	content, err := textfile.Read(file)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", file, err)
	}

	section, tree := "", ""

	for line := range strings.SplitSeq(string(content), "\n") {
		line = strings.TrimSpace(line)

		if strings.HasPrefix(line, "[") {
			section = strings.ToLower(line)

			continue
		}

		key, value, assigned := strings.Cut(line, "=")
		if section != "[core]" || !assigned || strings.ToLower(strings.TrimSpace(key)) != "worktree" {
			continue
		}

		tree = strings.TrimSpace(value)

		if unquoted, quoteErr := strconv.Unquote(tree); quoteErr == nil {
			tree = unquoted
		}
	}

	if tree != "" && !filepath.IsAbs(tree) {
		tree = filepath.Join(gitDirectory, tree)
	}

	return tree, nil
}

// pointer reads a file that holds a path after a prefix, and returns that path,
// taken from the file's directory when it is relative.
func pointer(file, prefix string) (string, error) {
	content, err := textfile.Read(file)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", file, err)
	}

	target, found := strings.CutPrefix(strings.TrimSpace(string(content)), prefix)
	if !found || target == "" {
		return "", fmt.Errorf("%w: %s is not a git pointer file", ErrNone, file)
	}

	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(file), target)
	}

	return target, nil
}

func physical(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", path, err)
	}

	return resolved, nil
}
