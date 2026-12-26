package cli_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/forkcloser/hermetic/internal/root"
	"github.com/forkcloser/hermetic/internal/store/storetest"
	"github.com/forkcloser/hermetic/internal/tooltest"
)

// asideLimit is how long a name may take to come back. One that is handed
// over without end never does.
const asideLimit = time.Minute

// places is roots that link one name, salute, and directories that hold a
// command of that name, each under a letter a PATH of a test is written in.
//
//	M, N  the links of two roots whose global manifests run the name
//	S     the links of a root that links the name for a project, and stands
//	      aside outside it
//	0     a root that runs nothing, which has no links
//	E     a directory with a command of the name, which says elsewhere
//	X     a directory with a symbolic link to M's link of the name, where the
//	      system lets this process make one
type places struct {
	t *testing.T
	// links is a letter's directory, and homes its root.
	links, homes map[string]string
	// dir is where the name is typed: in no project.
	dir string
}

func newPlaces(t *testing.T) places {
	t.Helper()

	global := func() rig {
		rigged := newRig(t)
		saluting(t, rigged)
		rigged.must("lock", "--global")

		return rigged
	}

	// A project that provides the name, allowed: its root links it.
	project := newRig(t)
	project.write(strings.ReplaceAll(project.manifestText(), "provides = { greet =", "provides = { salute ="))
	project.must("lock")
	project.must("allow")

	empty := t.TempDir()
	storetest.Writable(t, empty)

	elsewhere := t.TempDir()
	tooltest.Write(t, filepath.Join(elsewhere, "salute"+tooltest.Exe()),
		tooltest.Program(t, "#!/bin/sh\necho elsewhere\n"))

	m, n := global(), global()

	held := places{
		t: t,
		links: map[string]string{
			"M": filepath.Join(m.home, "bin"),
			"N": filepath.Join(n.home, "bin"),
			"S": filepath.Join(project.home, "bin"),
			"E": elsewhere,
		},
		homes: map[string]string{"M": m.home, "N": n.home, "S": project.home, "0": empty},
		dir:   outside(t),
	}

	for _, each := range []string{"M", "N", "S"} {
		if _, err := os.Stat(held.file(each)); err != nil {
			t.Fatalf("the root %s does not link the name: %v", each, err)
		}
	}

	// Windows makes a symbolic link for who has the privilege to.
	farm := t.TempDir()
	if os.Symlink(held.file("M"), filepath.Join(farm, "salute"+tooltest.Exe())) == nil {
		held.links["X"] = farm
	}

	return held
}

// file is the name's file in the directory of a letter.
func (p places) file(letter string) string {
	return filepath.Join(p.links[letter], "salute"+tooltest.Exe())
}

// typed is what came back of the name, typed through the directory of a
// letter by a caller that names the root of another, with a PATH written in
// letters, and whether every letter is a place this system gives.
func (p places) typed(through, home, path string, extra ...string) (outcome, bool) {
	p.t.Helper()

	var entries []string

	for letter := range strings.SplitSeq(path, ":") {
		entry, given := p.links[letter]
		if !given {
			return outcome{}, false
		}

		entries = append(entries, entry)
	}

	ctx, cancel := context.WithTimeout(p.t.Context(), asideLimit)
	defer cancel()

	var stdout, stderr bytes.Buffer

	command := exec.CommandContext(ctx, p.file(through))
	command.Dir = p.dir
	command.Env = append([]string{
		asHermetic + "=1",
		root.HomeVariable + "=" + p.homes[home],
		"HOME=" + p.homes[home],
		"PATH=" + strings.Join(entries, string(os.PathListSeparator)) + basePath(),
	}, extra...)
	command.Stdout, command.Stderr = &stdout, &stderr
	command.WaitDelay = time.Second

	err := tooltest.Run(command)

	if ctx.Err() != nil {
		// The others would not either: one is enough to say so.
		p.t.Fatalf("the name typed through %s, PATH %s, by a caller that names %s, did not come back in %s",
			through, path, home, asideLimit)
	}

	return left(p.t, command, err, &stdout, &stderr), true
}

// A name is handed from one root's link to another's, and to a link made to
// one of them, until a command that is no launcher: a links directory that
// PATH holds again further on does not get the name back, whichever root the
// caller names, and the name is not found when PATH holds launchers alone.
func TestANameHandedFromLinkToLinkReachesTheNextCommand(t *testing.T) {
	t.Parallel()

	held := newPlaces(t)

	for _, shape := range []struct {
		through, home, path string
		want                outcome
	}{
		{through: "M", home: "0", path: "M:N:E", want: outcome{0, "elsewhere\n", ""}},
		{through: "M", home: "0", path: "M:N:M:E", want: outcome{0, "elsewhere\n", ""}},
		{through: "M", home: "0", path: "M:N:M:N:E", want: outcome{0, "elsewhere\n", ""}},
		{through: "N", home: "0", path: "M:N:M:E", want: outcome{0, "elsewhere\n", ""}},
		{through: "M", home: "S", path: "M:S:M:E", want: outcome{0, "elsewhere\n", ""}},
		{through: "S", home: "S", path: "S:M:S:E", want: outcome{0, "elsewhere\n", ""}},
		{through: "X", home: "0", path: "X:E", want: outcome{0, "elsewhere\n", ""}},
		{through: "M", home: "0", path: "M:X:E", want: outcome{0, "elsewhere\n", ""}},
		{through: "S", home: "S", path: "S:X:S:E", want: outcome{0, "elsewhere\n", ""}},
		// Launchers alone.
		{through: "M", home: "0", path: "M:N:M", want: outcome{127, "", "hermetic: command not found: salute\n"}},
		{through: "M", home: "0", path: "M:X", want: outcome{127, "", "hermetic: command not found: salute\n"}},
		{through: "S", home: "S", path: "S:M:S", want: outcome{127, "", "hermetic: command not found: salute\n"}},
	} {
		// Asked of hermetic the first time; where the root of the link typed is
		// the one the caller names, the launcher answers the next by itself.
		for _, call := range []string{"the first call", "the next"} {
			came, given := held.typed(shape.through, shape.home, shape.path)
			if given && came != shape.want {
				t.Errorf("the name typed through %s, PATH %s, by a caller that names %s, %s: %+v; want %+v",
					shape.through, shape.path, shape.home, call, came, shape.want)
			}
		}
	}
}

// The command a name stands aside for may type the name again: it finds
// itself, as it does where hermetic is not. What the name was handed over to
// counts from one launcher to the next and no further.
func TestTheNextCommandThatTypesTheNameAgainFindsItself(t *testing.T) {
	t.Parallel()

	held := newPlaces(t)

	// As a command of its own.
	child := t.TempDir()
	tooltest.Write(t, filepath.Join(child, "salute"+tooltest.Exe()), tooltest.Program(t,
		"#!/bin/sh\n[ -n \"$AGAIN\" ] || AGAIN=1 salute\necho \"elsewhere${AGAIN:-, the first}\"\n"))

	held.links["C"] = child

	shapes := []struct{ through, home, path, want string }{
		{"M", "0", "M:C", "elsewhere1\nelsewhere, the first\n"},
		{"S", "S", "S:C", "elsewhere1\nelsewhere, the first\n"},
		{"M", "0", "M:N:M:C", "elsewhere1\nelsewhere, the first\n"},
		{"X", "0", "X:C", "elsewhere1\nelsewhere, the first\n"},
	}

	// In its own place, which a process takes on Unix alone.
	if runtime.GOOS != "windows" {
		same := t.TempDir()
		tooltest.Write(t, filepath.Join(same, "salute"), []byte(
			"#!/bin/sh\nif [ -z \"$AGAIN\" ]; then export AGAIN=1; exec salute; fi\necho elsewhere, again\n",
		))

		held.links["P"] = same

		// The same from the directory the name is typed in, which PATH holds as
		// a dot: the file handed over to is then the name and nothing more.
		tooltest.Write(t, filepath.Join(held.dir, "salute"), []byte(
			"#!/bin/sh\nif [ -z \"$AGAIN\" ]; then export AGAIN=1; exec salute; fi\necho here, again\n",
		))

		held.links["D"] = "."

		shapes = append(shapes, []struct{ through, home, path, want string }{
			{"M", "0", "M:P", "elsewhere, again\n"},
			{"S", "S", "S:P", "elsewhere, again\n"},
			{"M", "0", "M:N:M:P", "elsewhere, again\n"},
			{"X", "0", "X:P", "elsewhere, again\n"},
			{"M", "0", "M:D", "here, again\n"},
			{"S", "S", "S:D", "here, again\n"},
			{"M", "0", "M:N:M:D", "here, again\n"},
		}...)

		// And under the argv[0] it was itself given, its own file's path, as a
		// program does that hands its arguments on as they are: what the
		// launcher is started as is then the last file handed over to.
		if _, err := os.Stat("/bin/bash"); err == nil {
			given := t.TempDir()
			tooltest.Write(t, filepath.Join(given, "salute"), []byte("#!/bin/bash\n"+
				"if [ -z \"$AGAIN\" ]; then export AGAIN=1; exec -a \"$0\" salute; fi\necho elsewhere, as given\n"))

			held.links["G"] = given

			shapes = append(shapes, []struct{ through, home, path, want string }{
				{"M", "0", "M:G", "elsewhere, as given\n"},
				{"S", "S", "S:G", "elsewhere, as given\n"},
				{"M", "0", "M:N:M:G", "elsewhere, as given\n"},
				{"X", "0", "X:G", "elsewhere, as given\n"},
			}...)
		}
	}

	for _, shape := range shapes {
		for _, call := range []string{"the first call", "the next"} {
			came, given := held.typed(shape.through, shape.home, shape.path, "AGAIN=")
			if given && came != (outcome{0, shape.want, ""}) {
				t.Errorf("the name typed through %s, PATH %s, by a caller that names %s, %s: %+v; want %q",
					shape.through, shape.path, shape.home, call, came, shape.want)
			}
		}
	}
}
