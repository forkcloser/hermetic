package cli_test

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/tooltest"
)

// astray makes the link of a name one the root's launcher is not behind: on
// Windows a file of other bytes, as a launcher since replaced leaves its
// links, and elsewhere a link that leads somewhere else.
func astray(t *testing.T, link string) {
	t.Helper()

	if runtime.GOOS == "windows" {
		tooltest.Write(t, link, tooltest.Program(t, "#!/bin/sh\necho astray\n"))

		return
	}

	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(filepath.Join(t.TempDir(), "gone"), link); err != nil {
		t.Fatal(err)
	}
}

// doctorSaid is what doctor --json writes.
type doctorSaid struct {
	Schema int         `json:"schema"`
	Checks []checkSaid `json:"checks"`
}

// checkSaid is one thing doctor looked at.
type checkSaid struct {
	What   string `json:"what"`
	Wrong  string `json:"wrong"`
	Repair string `json:"repair"`
}

// healthy fails the test unless doctor finds nothing wrong.
func healthy(t *testing.T, rigged rig, environ []string) {
	t.Helper()

	found := rigged.hermetic(environ, "doctor")
	if found.status != 0 {
		t.Fatalf("doctor: %+v", found)
	}

	for line := range strings.Lines(found.stdout) {
		if !strings.HasPrefix(line, "ok\t") {
			t.Errorf("doctor, with nothing wrong, said %q", line)
		}
	}
}

// doctor says what is wrong with what a typed name depends on, and what
// repairs it; setup is that repair for the launcher and the links.
func TestDoctorSaysWhatSetupRepairs(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	links := filepath.Join(rigged.home, "bin")
	link := filepath.Join(links, "greet"+tooltest.Exe())
	launcher := filepath.Join(rigged.home, "libexec", "hermetic-launch"+tooltest.Exe())
	onPath := rigged.environ("PATH=" + links)

	// A root nothing was linked in has no launcher.
	fresh := rigged.hermetic(onPath, "doctor")
	if fresh.status != cli.ExitFailure || !strings.Contains(fresh.stdout, "wrong\tthe launcher, "+launcher) ||
		!strings.Contains(fresh.stdout, "to repair: hermetic setup") {
		t.Errorf("doctor, in a root with no launcher: %+v", fresh)
	}

	rigged.must("lock")
	healthy(t, rigged, onPath)

	off := rigged.hermetic(rigged.environ("PATH="+rigged.project), "doctor")
	if off.status != cli.ExitFailure || !strings.Contains(off.stdout, "wrong\tthe links directory, "+links) {
		t.Errorf("doctor, with the links directory off PATH: %+v", off)
	}

	astray(t, link)

	if err := os.Remove(launcher); err != nil {
		t.Fatal(err)
	}

	broken := rigged.hermetic(onPath, "doctor", "--json")
	if broken.status != cli.ExitFailure {
		t.Errorf("doctor, with a link astray and no launcher: %+v", broken)
	}

	var report doctorSaid

	if err := json.Unmarshal([]byte(broken.stdout), &report); err != nil {
		t.Fatalf("doctor --json: %v\n%s", err, broken.stdout)
	}

	wrong := map[string]string{}

	for _, each := range report.Checks {
		if each.Wrong != "" {
			wrong[each.What] = each.Repair
		}
	}

	want := []string{"the launcher, " + launcher, "the link greet"}

	// A link is a file of its own on Windows, held to the launcher's: with no
	// launcher, none of them is it.
	if runtime.GOOS == "windows" {
		want = append(want, "the link cmd")
	}

	for _, what := range want {
		if wrong[what] != "hermetic setup" {
			t.Errorf("doctor --json does not find wrong %q, repaired by setup: %v", what, wrong)
		}
	}

	if len(wrong) != len(want) {
		t.Errorf("doctor --json found wrong %v; want %v and nothing else", wrong, want)
	}

	if repaired := rigged.hermetic(onPath, "setup"); repaired != (outcome{0, links + "\n", ""}) {
		t.Errorf("setup: %+v", repaired)
	}

	healthy(t, rigged, onPath)

	if off := rigged.hermetic(rigged.environ("PATH="+rigged.project), "setup"); off.status != 0 ||
		!strings.Contains(off.stderr, "not on PATH") {
		t.Errorf("setup, with the links directory off PATH: %+v", off)
	}
}

// setup links the names of the global manifest's tools, which a manifest put
// in place by hand has not: doctor says so before. A global manifest that
// cannot be read is said by both, and keeps setup from nothing else.
func TestSetupLinksTheNamesOfTheGlobalManifest(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	links := filepath.Join(rigged.home, "bin")
	onPath := rigged.environ("PATH=" + links)
	written, _ := globalFiles(rigged)

	content := saluting(t, rigged)

	// The project's name is linked, and the launcher installed.
	rigged.must("lock")

	unlinked := rigged.hermetic(onPath, "doctor")
	if unlinked.status != cli.ExitFailure ||
		!strings.Contains(unlinked.stdout, "not linked: salute; to repair: hermetic setup") {
		t.Errorf("doctor, with a name of the global manifest not linked: %+v", unlinked)
	}

	rigged.must("setup")

	if _, err := os.Lstat(filepath.Join(links, "salute"+tooltest.Exe())); err != nil {
		t.Fatalf("setup did not link the name of the global manifest's tool: %v", err)
	}

	healthy(t, rigged, onPath)

	astray(t, filepath.Join(links, "greet"+tooltest.Exe()))

	if err := os.WriteFile(written, []byte(content+"\nnot = a manifest\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// The manifest is named where it is, past any link and any short form of
	// a name on the way to it.
	resolved, err := filepath.EvalSymlinks(written)
	if err != nil {
		t.Fatal(err)
	}

	unread := rigged.hermetic(onPath, "setup")
	if unread.status != cli.ExitFailure || !strings.HasPrefix(unread.stderr, "error: "+resolved+": ") {
		t.Errorf("setup, with a global manifest that cannot be read: %+v; want it to name %s", unread, resolved)
	}

	said := rigged.hermetic(onPath, "doctor")
	if said.status != cli.ExitFailure || !strings.Contains(said.stdout, "wrong\tthe global manifest, "+written) {
		t.Errorf("doctor, with a global manifest that cannot be read: %+v", said)
	}

	if strings.Contains(said.stdout, "wrong\tthe link") {
		t.Errorf("setup, with a global manifest that cannot be read, left a link astray:\n%s", said.stdout)
	}
}

// The links directory is on PATH however an entry writes it: a shell finds a
// name through each of these, and doctor does not call such a PATH wrong.
func TestDoctorFindsTheLinksDirectoryHoweverPathWritesIt(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	links := filepath.Join(rigged.home, "bin")
	separator := string(filepath.Separator)

	written := map[string]string{
		"with a separator at its end": "PATH=" + links + separator,
		"through another directory":   "PATH=" + rigged.home + separator + "bin" + separator + ".." + separator + "bin",
		"after an entry that is empty": "PATH=" + rigged.project + string(os.PathListSeparator) +
			string(os.PathListSeparator) + links,
	}

	if runtime.GOOS == "windows" {
		written["in another case"] = "PATH=" + strings.ToUpper(links)
		written["under the name Windows gives the variable"] = "Path=" + links
	} else {
		through := filepath.Join(t.TempDir(), "links")
		if err := os.Symlink(links, through); err != nil {
			t.Fatal(err)
		}

		written["through a symbolic link"] = "PATH=" + through
	}

	for title, path := range written {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			healthy(t, rigged, rigged.environ(path))

			if said := rigged.hermetic(rigged.environ(path), "setup"); said.status != 0 || said.stderr != "" {
				t.Errorf("setup: %+v; want nothing said of PATH", said)
			}
		})
	}
}

// A setup with nothing to repair replaces nothing: the launcher and each link
// stay the files they were, and a name is there at every moment of it. A link
// made again is a name missing meanwhile, for a shell as for doctor.
func TestSetupLeavesWhatIsRightInPlace(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	links := filepath.Join(rigged.home, "bin")
	link := filepath.Join(links, "greet"+tooltest.Exe())
	launcher := filepath.Join(rigged.home, "libexec", "hermetic-launch"+tooltest.Exe())
	was := map[string]os.FileInfo{}

	for _, file := range []string{link, launcher} {
		info, err := os.Lstat(file)
		if err != nil {
			t.Fatal(err)
		}

		was[file] = info
	}

	done := make(chan struct{})

	go func() {
		defer close(done)

		for range 20 {
			if said := rigged.hermetic(rigged.environ("PATH="+links), "setup"); said.status != 0 {
				t.Errorf("setup: %+v", said)

				return
			}
		}
	}()

	for running := true; running; {
		select {
		case <-done:
			running = false
		default:
		}

		if _, err := os.Stat(link); err != nil {
			t.Errorf("while setup ran, the link of a name: %v", err)

			break
		}
	}

	<-done

	for file, before := range was {
		after, err := os.Lstat(file)
		if err != nil || !os.SameFile(before, after) {
			t.Errorf("setup, with nothing to repair, replaced %s (%v)", file, err)
		}
	}
}

// A launcher that lost the mode of a program runs no name, whatever its bytes:
// doctor says so, and setup writes it again, though they are the ones shipped.
func TestSetupRepairsALauncherThatIsNoProgram(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("a file's mode does not say whether it runs on Windows")
	}

	rigged := newRig(t)
	rigged.must("lock")

	launcher := filepath.Join(rigged.home, "libexec", "hermetic-launch")
	onPath := rigged.environ("PATH=" + filepath.Join(rigged.home, "bin"))

	for _, mode := range []os.FileMode{0o600, 0o644} {
		if err := os.Chmod(launcher, mode); err != nil {
			t.Fatal(err)
		}

		found := rigged.hermetic(onPath, "doctor")
		if found.status != cli.ExitFailure ||
			!strings.Contains(found.stdout, "wrong\tthe launcher, "+launcher+": its mode is not 0700") ||
			!strings.Contains(found.stdout, "to repair: hermetic setup") {
			t.Errorf("doctor, with a launcher of mode %v: %+v", mode, found)
		}

		rigged.must("setup")
		healthy(t, rigged, onPath)
	}

	info, err := os.Stat(launcher)
	if err != nil {
		t.Fatal(err)
	}

	if info.Mode().Perm()&0o100 == 0 {
		t.Errorf("setup left a launcher that is no program: %v", info.Mode())
	}
}

// held is the name of every entry of a directory.
func held(t *testing.T, dir string) []string {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}

	return names
}

// Commands that replace the link of one name at once each make it: none fails
// for what another made aside, and none leaves there what it made.
func TestSetupsAtOnceEachMakeTheLink(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	links := filepath.Join(rigged.home, "bin")
	onPath := rigged.environ("PATH=" + links)
	before := held(t, links)

	for round := range 12 {
		astray(t, filepath.Join(links, "greet"+tooltest.Exe()))

		var setting sync.WaitGroup

		// Each its own process, as two shells are: the name aside is a process's.
		for range 6 {
			setting.Go(func() {
				if ran := rigged.child(onPath, "setup"); ran.status != 0 {
					t.Errorf("round %d, setup with others at once: %+v", round, ran)
				}
			})
		}

		setting.Wait()

		if now := held(t, links); !slices.Equal(now, before) {
			t.Fatalf("round %d: the links directory holds %v; want %v", round, now, before)
		}

		healthy(t, rigged, onPath)
	}
}

// aside is the name a process of that number makes the link of greet aside
// under.
func aside(pid int) string {
	name := "greet" + tooltest.Exe() + "." + strconv.Itoa(pid) + "." + rand.Text() + ".new"
	if runtime.GOOS == "windows" {
		return name
	}

	return "." + name
}

// unfinished leaves in the links directory what a process of that number,
// stopped while it linked greet, would have: the link it made aside.
func unfinished(t *testing.T, links, launcher string, pid int) string {
	t.Helper()

	file := filepath.Join(links, aside(pid))

	link := os.Symlink
	if runtime.GOOS == "windows" {
		link = os.Link
	}

	if err := link(launcher, file); err != nil {
		t.Fatal(err)
	}

	return file
}

// ended is the number of a process that ran and is gone.
func ended(t *testing.T) int {
	t.Helper()

	ran := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^$")
	if err := ran.Run(); err != nil {
		t.Fatal(err)
	}

	return ran.ProcessState.Pid()
}

// A link made aside by a command that was stopped before it became its name
// is no name: doctor says what it is, setup removes it, and neither takes it
// for a link to make again. One of a process still there is a link being made,
// and is left alone.
func TestALinkLeftUnfinishedIsSaidAndRemoved(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	links := filepath.Join(rigged.home, "bin")
	onPath := rigged.environ("PATH=" + links)
	launcher := filepath.Join(rigged.home, "libexec", "hermetic-launch"+tooltest.Exe())

	counted := ""

	for line := range strings.Lines(rigged.hermetic(onPath, "doctor").stdout) {
		if strings.HasPrefix(line, "ok\tthe links, ") {
			counted = line
		}
	}

	if counted == "" {
		t.Fatal("doctor counts no links")
	}

	// A process that ran and is gone, and this one, which is there.
	left := unfinished(t, links, launcher, ended(t))
	making := unfinished(t, links, launcher, os.Getpid())
	before := held(t, links)

	found := rigged.hermetic(onPath, "doctor")
	if found.status != cli.ExitFailure || !strings.Contains(found.stdout, "wrong\tthe unfinished link "+left+": ") ||
		!strings.Contains(found.stdout, "to repair: hermetic setup") || !strings.Contains(found.stdout, counted) ||
		strings.Contains(found.stdout, making) {
		t.Errorf("doctor, with a link left unfinished: %+v", found)
	}

	if now := held(t, links); !slices.Equal(now, before) {
		t.Errorf("doctor changed the links directory: %v, from %v", now, before)
	}

	rigged.must("setup")

	if _, err := os.Lstat(left); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("setup left the unfinished link of a process that is gone: %v", err)
	}

	if _, err := os.Lstat(making); err != nil {
		t.Errorf("setup removed the link a process still there is making: %v", err)
	}

	if now, want := held(t, links), slices.DeleteFunc(before, func(name string) bool {
		return name == filepath.Base(left)
	}); !slices.Equal(now, want) {
		t.Errorf("after setup the links directory holds %v; want %v", now, want)
	}

	healthy(t, rigged, onPath)
}

// entries is every file and directory under a directory.
func entries(t *testing.T, dir string) []string {
	t.Helper()

	var found []string

	if err := filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		found = append(found, path)

		return err
	}); err != nil {
		t.Fatal(err)
	}

	return found
}

// doctor repairs nothing, and makes nothing either: a root nothing was done in
// is as it was once doctor looked at it, with no store made, and a place of
// the store that something else is at is said.
func TestDoctorMakesNothingInTheRoot(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	before := entries(t, rigged.home)

	var report doctorSaid

	looked := rigged.hermetic(rigged.environ(), "doctor", "--json")
	if err := json.Unmarshal([]byte(looked.stdout), &report); err != nil {
		t.Fatalf("doctor --json: %v\n%+v", err, looked)
	}

	if after := entries(t, rigged.home); !slices.Equal(before, after) {
		t.Errorf("doctor left the root with %v; it had %v", after, before)
	}

	store := ""

	for _, each := range report.Checks {
		if at, found := strings.CutPrefix(each.What, "the store, "); found {
			store = at

			if each.Wrong != "" {
				t.Errorf("doctor, of a store not made yet: %+v", each)
			}
		}
	}

	if store == "" {
		t.Fatalf("doctor looked at no store: %+v", report)
	}

	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}

	tooltest.Write(t, filepath.Join(store, "trees"), []byte("not a directory"))

	if taken := rigged.hermetic(rigged.environ(), "doctor"); taken.status != cli.ExitFailure ||
		!strings.Contains(taken.stdout, "wrong\tthe store, "+store) {
		t.Errorf("doctor, with a file where the store keeps its trees: %+v", taken)
	}
}

// doctor writes a line a check, whatever an error it reports says: a global
// manifest with two faults is one line, as the check it is.
func TestDoctorWritesALineACheck(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	written, _ := globalFiles(rigged)
	content := saluting(t, rigged)

	faulty := strings.Replace(
		content,
		`env = { MODE = "global" }`,
		"env = { \"1 bad\" = \"global\" }\npath = [\"/elsewhere\"]",
		1,
	)
	if faulty == content {
		t.Fatalf("the global manifest sets no variable to replace:\n%s", content)
	}

	if err := os.WriteFile(written, []byte(faulty), 0o644); err != nil {
		t.Fatal(err)
	}

	asData := rigged.hermetic(rigged.environ("PATH="+filepath.Join(rigged.home, "bin")), "doctor", "--json")

	var report doctorSaid

	if err := json.Unmarshal([]byte(asData.stdout), &report); err != nil {
		t.Fatalf("doctor --json: %v\n%s", err, asData.stdout)
	}

	said := rigged.hermetic(rigged.environ("PATH="+filepath.Join(rigged.home, "bin")), "doctor")
	lines := strings.Split(strings.TrimSuffix(said.stdout, "\n"), "\n")

	if said.status != cli.ExitFailure || len(lines) != len(report.Checks) {
		t.Fatalf("doctor wrote %d lines of %d checks:\n%s", len(lines), len(report.Checks), said.stdout)
	}

	for _, line := range lines {
		if !strings.HasPrefix(line, "ok\t") && !strings.HasPrefix(line, "wrong\t") {
			t.Errorf("doctor wrote a line that is no check: %q", line)
		}
	}

	if !strings.Contains(said.stdout, `"1 bad" is not a variable's name\n`) ||
		!strings.Contains(said.stdout, `"/elsewhere"`) {
		t.Errorf("doctor does not say both faults of the global manifest on its line:\n%s", said.stdout)
	}
}

// What has the name of a link made aside and is none is somebody's: setup
// removes none of it and does not fail on it, and doctor finds nothing wrong
// with it.
func TestWhatIsNamedAsALinkAsideAndIsNoneIsLeftAlone(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	links := filepath.Join(rigged.home, "bin")
	onPath := rigged.environ("PATH=" + links)
	gone := ended(t)

	empty := filepath.Join(links, aside(gone))
	full := filepath.Join(links, aside(gone))

	for _, dir := range []string{empty, full} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	theirs := []string{empty, full, filepath.Join(full, "kept")}

	// Where a link is a file, nothing says a file so named apart from one.
	if runtime.GOOS != "windows" {
		theirs = append(theirs, filepath.Join(links, aside(gone)))
	}

	for _, file := range theirs[2:] {
		if err := os.WriteFile(file, []byte("theirs"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if found := rigged.hermetic(onPath, "doctor"); found.status != 0 || strings.Contains(found.stdout, "unfinished") {
		t.Errorf("doctor, with what is named as a link aside and is none: %+v", found)
	}

	if ran := rigged.hermetic(onPath, "setup"); ran.status != 0 {
		t.Errorf("setup, with what is named as a link aside and is none: %+v", ran)
	}

	for _, file := range theirs {
		if _, err := os.Lstat(file); err != nil {
			t.Errorf("setup removed what it did not make: %v", err)
		}
	}
}
