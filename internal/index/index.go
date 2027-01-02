// Package index is what a launcher reads to run a name without hermetic: for one
// name in one working tree, the rules of its sealed environment, and the files
// those rules were computed from. hermetic writes an entry after it has decided
// from content; a launcher replays it while those files hold what they held.
//
// A launcher runs for every typed name, and links this package: what it imports,
// the launcher pays for on every call.
package index

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	xos "go.farcloser.world/xos"

	"github.com/forkcloser/hermetic/internal/location"
	"github.com/forkcloser/hermetic/internal/seal"
	"github.com/forkcloser/hermetic/internal/textfile"
)

// Version is the format this package reads and writes. An entry or a pointer of
// another is not read.
const Version = 1

// ErrUnusable is the error for a file of this package that cannot be relied on.
var ErrUnusable = errors.New("not usable")

// Input is one file an entry was computed from, as it was then: what it held,
// for a file whose content decides ([Content]), and how it looked, for one
// whose presence does ([Look]).
type Input struct {
	// Path is the file, absolute.
	Path string `json:"path"`
	// Present is whether the file existed. One that did not must still not.
	Present bool `json:"present"`
	// Digest is the SHA-256 of what the file held, in hexadecimal.
	Digest string `json:"digest,omitempty"`
	// Unread is whether the file was there and could not be read. Nothing
	// says what such a file holds: an entry is never fresh with one.
	Unread bool `json:"unread,omitempty"`
	// Size, Modified (nanoseconds since the epoch) and Mode are what the system
	// said of a file whose content was not asked for.
	Size     int64  `json:"size,omitempty"`
	Modified int64  `json:"modified,omitempty"`
	Mode     uint32 `json:"mode,omitempty"`
}

// Content is the file at path by what it holds now: a manifest, a lock, an
// approval, a configuration, which hermetic decides from.
//
// By its content and not by its size and times: a version written over another
// is as long, and what copies or restores a tree gives a file the times it had,
// so a file that looks as it did may hold something else.
func Content(path string) Input {
	content, err := textfile.Read(path)

	return Held(path, content, err)
}

// Held is [Content] for a file that was read already: what reading it gave.
// An entry names the bytes its decisions were taken from, and no other read
// of the file, which may have changed and changed back meanwhile.
func Held(path string, content []byte, err error) Input {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Input{Path: path}
	case err != nil:
		return Input{Path: path, Present: true, Unread: true}
	}

	digest := sha256.Sum256(content)

	return Input{Path: path, Present: true, Digest: hex.EncodeToString(digest[:])}
}

// same reports whether the file is now as the input says.
func (i Input) same() bool {
	switch {
	case i.Unread:
		return false
	case i.Digest != "":
		return Content(i.Path) == i
	}

	// One that was absent is absent for both.
	return Look(i.Path) == i
}

// Look is the file at path as it looks now, whatever it holds: a program of
// the host, which is there or is not.
func Look(path string) Input {
	info, err := os.Stat(path)
	if err != nil {
		return Input{Path: path}
	}

	return Input{
		Path: path, Present: true,
		Size: info.Size(), Modified: info.ModTime().UnixNano(), Mode: uint32(info.Mode()),
	}
}

// Entry is what one name does in one working tree.
type Entry struct {
	Version int `json:"version"`
	// Inputs is the files the entry was computed from.
	Inputs []Input `json:"inputs"`
	// Through is whether the name is not the project's to run here: it is not
	// allowed, or the project does not provide it. The name then stands for
	// what it does where there is no project: the global manifest's tool, and
	// whatever comes next on PATH when that manifest's own entry is one too.
	Through bool `json:"through,omitempty"`
	// Says is what a name that stands aside says on standard error each time
	// it does, and empty for one that says nothing: a project not allowed
	// says so, a name the project does not provide does not.
	Says string `json:"says,omitempty"`
	// Rules is the sealed environment the name runs in. Whether hermetic runs
	// offline is not among them: the caller's environment says it at each run.
	Rules seal.Rules `json:"rules"`
	// Locations is the directories the project names for its tools to write
	// to: each is made before the name runs, since a clean of the working tree
	// takes one away and changes no file the entry was computed from.
	Locations []location.Location `json:"locations,omitempty"`
	// Unsealed is whether the name's tool runs in the caller's own environment
	// with what the rules set on top, and not in the sealed one.
	Unsealed bool `json:"unsealed,omitempty"`
	// Name is the name the entry is for: as the project writes it for one the
	// project provides, which its tool is started under, since a caller may
	// have spelled it in another case, and as it was called for any other.
	Name string `json:"name"`
}

// Called is the name a caller means by the one it called, among names: that
// name itself, and otherwise the one that differs from it by case alone.
//
// On every system, and not only where the volume is known to ignore case: a
// name reaches a launcher through a directory of links, and is recorded in
// another, and either may ignore case whatever the system is. A rule that
// followed one of them would let a name written in another case pass for one
// the project does not provide, and run what comes next on PATH.
func Called(names iter.Seq[string], called string) (string, bool) {
	folded, found := "", false

	for name := range names {
		if name == called {
			return name, true
		}

		if !found && strings.EqualFold(name, called) {
			folded, found = name, true
		}
	}

	return folded, found
}

// Fresh reports whether the entry is the one of a name, every file it was
// computed from is as it was, and the name is still where the rules say. It
// is a shortcut and no authority: what it replays was decided from content.
func (e Entry) Fresh(name string) bool {
	// A volume finds a file under names this package does not take for the
	// same ([Called]), by rules of its own: the entry read for a name may be
	// the one written for another, and what that one runs is not this one's.
	if !strings.EqualFold(e.Name, name) {
		return false
	}

	for _, input := range e.Inputs {
		if !input.same() {
			return false
		}
	}

	if e.Through {
		return true
	}

	// A name that is a link leads into the store, which a prune may have
	// emptied. On Windows a name is a file with an extension.
	names := []string{e.Name}
	if runtime.GOOS == "windows" {
		names = append(names, e.Name+".exe")
	}

	for _, link := range names {
		if _, err := os.Stat(filepath.Join(e.Rules.Tools, link)); err == nil {
			return true
		}
	}

	return false
}

// Encode is the entry as it is written.
func (e Entry) Encode() ([]byte, error) {
	written := e
	written.Version = Version

	return encode(written)
}

// Read reads the entry at path. One that is missing, of another version or not an
// entry is [ErrUnusable].
func Read(path string) (Entry, error) {
	var entry Entry

	if err := decode(path, &entry); err != nil {
		return Entry{}, err
	}

	if entry.Version != Version {
		return Entry{}, fmt.Errorf("%w: %s is of version %d", ErrUnusable, path, entry.Version)
	}

	return entry, nil
}

// Root is what a launcher knows of the root it belongs to: it is written beside
// the directory the launcher is in, so the launcher finds it from its own file
// and reads no variable to do so.
type Root struct {
	Version int `json:"version"`
	// Home is the root's one directory, and empty for a root at the platform's
	// locations. A launcher whose caller names another root is not that root's.
	Home string `json:"home,omitempty"`
	// State is the root's state directory, where entries are.
	State string `json:"state"`
	// Links is the directory of the links.
	Links string `json:"links"`
	// Hermetic is the hermetic that wrote this, which the launcher calls when it
	// has no fresh entry.
	Hermetic string `json:"hermetic"`
	// Global is where the root's global manifest is, or would be: a name no
	// project runs is that manifest's, when the file is there. Empty, the root
	// has none as far as the launcher goes.
	Global string `json:"global,omitempty"`
}

// RootFile is the name of the file a [Root] is written to, in the root's data
// directory.
const RootFile = "launch.json"

// Encode is the pointer as it is written.
func (r Root) Encode() ([]byte, error) {
	written := r
	written.Version = Version

	return encode(written)
}

// ReadRoot reads the pointer at path.
func ReadRoot(path string) (Root, error) {
	var root Root

	if err := decode(path, &root); err != nil {
		return Root{}, err
	}

	if root.Version != Version || root.State == "" || root.Links == "" || root.Hermetic == "" {
		return Root{}, fmt.Errorf("%w: %s", ErrUnusable, path)
	}

	return root, nil
}

// Tools is what a tools directory holds, written beside it: for each name, the
// file it runs, and for each package, what the lock records of its file. A
// launcher linked there reads it to run a name from where its file is, and
// hermetic to fetch a package the store does not hold yet.
type Tools struct {
	Version int `json:"version"`
	// Hermetic is the hermetic a launcher asks for a package the store does not
	// hold. Empty, nothing is asked.
	Hermetic string `json:"hermetic,omitempty"`
	// Launcher is the digest of the launcher the directory's names are made
	// of, when any may be: another launcher is another directory.
	Launcher string `json:"launcher,omitempty"`
	// Names is each name of the directory.
	Names map[string]Name `json:"names"`
	// Packages is each package a name is of.
	Packages map[string]Package `json:"packages,omitempty"`
	// GivesUp is, for each host the project settles for less with, the
	// protection of the exchange given up, as the manifest names it.
	GivesUp map[string]string `json:"givesUp,omitempty"`
}

// Name is what one name of a tools directory runs.
type Name struct {
	// File is the file, absolute: in the store for a tool's name.
	File string `json:"file"`
	// Package is the package the file is of, and Path the file's path in its
	// tree; hermetic's own name has neither.
	Package string `json:"package,omitempty"`
	Path    string `json:"path,omitempty"`
}

// Package is a package as its lock records it for this host: enough to fetch
// its file again and hold it to the same digest, with no lock to read.
type Package struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	Digest  string `json:"digest"`
	Size    int64  `json:"size"`
	Unpack  string `json:"unpack"`
	// OutsideLinks is the links of the file the lock accepts as they are: the
	// file is unpacked from this record alone, and is not the tree without them.
	OutsideLinks []string `json:"outsideLinks,omitempty"`
}

// ToolsFile is the name of the file a [Tools] is written to, in the directory
// above the one that holds the names.
const ToolsFile = "tools.json"

// Encode is the record as it is written: the same record always gives the same
// bytes.
func (t Tools) Encode() ([]byte, error) {
	written := t
	written.Version = Version

	return encode(written)
}

// ReadTools reads the record at path.
func ReadTools(path string) (Tools, error) {
	var tools Tools

	if err := decode(path, &tools); err != nil {
		return Tools{}, err
	}

	if tools.Version != Version {
		return Tools{}, fmt.Errorf("%w: %s is of version %d", ErrUnusable, path, tools.Version)
	}

	return tools, nil
}

func encode(value any) ([]byte, error) {
	content, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode: %w", err)
	}

	return append(content, '\n'), nil
}

func decode(path string, into any) error {
	content, err := xos.ReadFile(path) // #nosec G304 -- a file hermetic wrote in its own root.
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnusable, err)
	}

	if err := json.Unmarshal(content, into); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrUnusable, path, err)
	}

	return nil
}

// Repository is the directory holding what is recorded for a repository: state is
// the root's state directory, repository the directory its projects' approvals
// are bound to.
func Repository(state, repository string) string {
	return filepath.Join(state, "projects", key(repository))
}

// Approval is the file recording what was allowed of one project of a
// repository: within is where the project is in its working tree, the same in
// every one of them.
func Approval(state, repository, within string) string {
	return filepath.Join(Repository(state, repository), "approvals", key(within)+".json")
}

// Checkout is the directory holding what was prepared for one working tree of a
// repository: checkout is the project's directory.
func Checkout(state, repository, checkout string) string {
	return filepath.Join(Repository(state, repository), "checkouts", key(checkout))
}

// Path is where the entry of a name is, for a working tree. The name is one a
// file can have: no separator, and not a directory's own name.
func Path(state, repository, checkout, name string) (string, error) {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
		return "", fmt.Errorf("%w: %q is not a name", ErrUnusable, name)
	}

	return filepath.Join(Checkout(state, repository, checkout), "index", name), nil
}

// key is the name a path is kept under: a digest of it, so that no path
// decides a name.
func key(path string) string {
	sum := sha256.Sum256([]byte(path))

	return hex.EncodeToString(sum[:])
}
