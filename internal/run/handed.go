package run

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// HandedVariable names what a process that stands aside for a name tells the
// command it starts in its place: the files the name was handed over to, so
// that a command that is a launcher again does not hand it back to one of
// them. It is no setting, and its name is not one of hermetic's settings': a
// hermetic that does not know it reads past it.
const HandedVariable = "_HERMETIC_HANDED"

// handing is what [HandedVariable] holds.
type handing struct {
	// By is the process that wrote it.
	By int `json:"by"`
	// Taken is whether a launcher took it for its own word. What is written
	// for the command a name is handed over to is not: a launcher that knows
	// nothing of it passes it on as it is, and hermetic, asked by that one,
	// must not take it, since nobody saw whether a program ran since.
	Taken bool `json:"taken,omitempty"`
	// Files is what the name was handed over to, in turn. A path is bytes,
	// and not always text: they are written as bytes are.
	Files [][]byte `json:"files"`
}

// Started is the environment of a launcher whose own file is self. What it was
// told stands when the process that told it handed over to this one
// ([handed]) and the last file it handed the name over to is this launcher's
// own, by whatever link: then that file is what runs here, and nothing ran
// between the two. Otherwise the last file is a command that is no launcher,
// which typed the name itself, and the name begins from nothing: the
// environment is returned without a word of it.
//
// What a launcher is started as says nothing of this: a command that starts
// the name in its own place gives it the argv[0] it likes, its own often. A
// launcher that cannot say its own file has the empty name for it, which
// reads as the directory the process is in: it takes nothing.
func Started(self string, environ []string) []string {
	said, written := read(environ)
	if self == "" || !written || said.Taken || !handed(said.By) || len(said.Files) == 0 ||
		!same(string(said.Files[len(said.Files)-1]), self) {
		return unmarked(environ)
	}

	return marked(environ, handing{By: os.Getpid(), Taken: true, Files: said.Files})
}

// Asked is the environment of hermetic asked by a launcher to run a name: what
// the launcher took for its own word ([Started]) stands when it is the
// launcher that handed over to this process.
func Asked(environ []string) []string {
	said, written := read(environ)
	if !written || !said.Taken || !handed(said.By) {
		return unmarked(environ)
	}

	return marked(environ, handing{By: os.Getpid(), Taken: true, Files: said.Files})
}

// Passing is the environment in which a process that stands aside starts file
// in the place of a name: it says that the name was handed over to it, after
// the files this process was told of.
func Passing(file string, environ []string) []string {
	files := [][]byte{}
	for _, each := range tried(environ) {
		files = append(files, []byte(each))
	}

	return marked(environ, handing{By: os.Getpid(), Files: append(files, []byte(filepath.Clean(file)))})
}

// unmarked is an environment that says nothing of what a name was handed over
// to.
func unmarked(environ []string) []string {
	if !slices.ContainsFunc(environ, isMark) {
		return environ
	}

	return slices.DeleteFunc(slices.Clone(environ), isMark)
}

// tried is the files the name of this process was handed over to: what the
// environment says, when this process took it for its own word ([Started],
// [Asked]).
func tried(environ []string) []string {
	said, written := read(environ)
	if !written || !said.Taken || said.By != os.Getpid() {
		return nil
	}

	files := make([]string, 0, len(said.Files))
	for _, each := range said.Files {
		files = append(files, string(each))
	}

	return files
}

// read is what an environment says, when it says it once and in hermetic's
// form. Said twice it is not hermetic's doing, and which of the two a process
// reads is not the same for all. A process has a number above zero: what a
// system answers for one it cannot name is not one.
func read(environ []string) (handing, bool) {
	var (
		said  handing
		value string
		times int
	)

	for _, entry := range environ {
		if isMark(entry) {
			_, value, _ = strings.Cut(entry, "=")
			times++
		}
	}

	if times != 1 || json.Unmarshal([]byte(value), &said) != nil || said.By <= 0 {
		return handing{}, false
	}

	return said, true
}

// marked is an environment that says one thing, once.
func marked(environ []string, said handing) []string {
	value, err := json.Marshal(said)
	if err != nil {
		// No value of this type is without a form.
		return unmarked(environ)
	}

	kept := slices.DeleteFunc(slices.Clone(environ), isMark)

	return append(kept, HandedVariable+"="+string(value))
}

// isMark reports whether an entry of an environment is [HandedVariable]'s.
func isMark(entry string) bool {
	name, _, _ := strings.Cut(entry, "=")

	return name == HandedVariable || (runtime.GOOS == windows && strings.EqualFold(name, HandedVariable))
}
