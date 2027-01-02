package cli_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/tooltest"
)

const baseline = "shared/tools.toml"

// includingRig is a project whose manifest has one tool, named own, and
// includes a baseline of two, greet and hello, each a script that says its
// name and its version.
type includingRig struct {
	rig

	host platform.Platform
}

func (r includingRig) tool(name, version string, more ...string) string {
	r.t.Helper()

	r.publisher.Set("/"+name+"/"+version+"/"+name+"-"+r.host.OS()+"-"+r.host.Arch()+tooltest.Exe(),
		tooltest.Program(r.t, "#!/bin/sh\necho "+name+" "+version+"\n"))

	return `
[tools.` + name + `]
source = "` + r.publisher.URL + `/` + name + `/{version}/` + name + `-{os}-{arch}{exe}"
version = "` + version + `"
unpack = "none"
provides = { ` + name + ` = "` + name + `-{os}-{arch}{exe}" }
opt-out.authenticity = "a test's tool, signed by nobody"
` + strings.Join(more, "\n") + "\n"
}

func (r includingRig) file(path, content string) {
	r.t.Helper()

	where := filepath.Join(r.project, filepath.FromSlash(path))

	if err := os.MkdirAll(filepath.Dir(where), 0o755); err != nil {
		r.t.Fatal(err)
	}

	if err := os.WriteFile(where, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r includingRig) text(path string) string {
	r.t.Helper()

	content, err := os.ReadFile(filepath.Join(r.project, filepath.FromSlash(path)))
	if err != nil {
		r.t.Fatal(err)
	}

	return string(content)
}

func (r includingRig) header() string {
	return `schema = 1
cooldown = { default = "0" }
platforms = ["` + r.host.String() + `"]
`
}

// own writes the project's manifest: what includes the baseline, then more.
func (r includingRig) own(include string, more ...string) {
	r.t.Helper()

	r.file(filepath.ToSlash(filepath.Join(manifest.Directory, manifest.File)),
		r.header()+include+r.tool("own", "v1.0.0")+strings.Join(more, "\n"))
}

func newIncludingRig(t *testing.T) includingRig {
	t.Helper()

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	rigged := includingRig{rig: newRig(t), host: host}
	rigged.file(baseline, rigged.header()+rigged.tool("greet", "v2.0.0")+rigged.tool("hello", "v3.0.0"))
	rigged.own("[[include]]\npath = \"" + baseline + "\"\n")

	return rigged
}

func (r includingRig) says(name, want string) {
	r.t.Helper()

	if ran := r.child(r.environ(), "exec", "--", name); ran.status != 0 || ran.stdout != want+"\n" {
		r.t.Errorf("exec %s: %+v; want %q", name, ran, want)
	}
}

func TestAProjectHasThePackagesOfWhatItIncludes(t *testing.T) {
	t.Parallel()

	rigged := newIncludingRig(t)
	rigged.must("lock")

	// Each manifest has its lock beside it, of its own packages.
	theirs, ours := rigged.text("shared/tools.lock"), rigged.text(".hermetic/hermetic.lock")
	if !strings.Contains(theirs, "[tools.greet]") || !strings.Contains(theirs, "[tools.hello]") ||
		strings.Contains(theirs, "[tools.own]") || !strings.Contains(ours, "[tools.own]") ||
		strings.Contains(ours, "[tools.greet]") {
		t.Errorf("the locks do not each hold their manifest's packages:\n%s\n%s", theirs, ours)
	}

	rigged.says("greet", "greet v2.0.0")
	rigged.says("hello", "hello v3.0.0")
	rigged.says("own", "own v1.0.0")

	if listed := rigged.must(
		"list",
	); !strings.Contains(listed, "greet\tv2.0.0") ||
		!strings.Contains(listed, "own\tv1.0.0") {
		t.Errorf("list:\n%s", listed)
	}

	// A package says which manifest it is written in, and the project's own
	// says nothing.
	for line := range strings.SplitSeq(rigged.must("list"), "\n") {
		if included := !strings.HasPrefix(line, "own\t") &&
			line != ""; included != strings.HasSuffix(
			line,
			"\tfrom "+baseline,
		) {
			t.Errorf("list says of where a package is from: %q", line)
		}
	}

	if shown := rigged.must("show", "greet"); !strings.Contains(shown, "from\t"+baseline) {
		t.Errorf("show of an included package does not say where it is from:\n%s", shown)
	}

	// A package of the include is updated and removed in the include.
	rigged.tool("greet", "v2.1.0")

	if updated := rigged.hermetic(rigged.environ(), "update", "greet@v2.1.0"); updated.status != 0 {
		t.Fatalf("update of an included package: %+v", updated)
	}

	if now := rigged.text(baseline); !strings.Contains(now, `version = "v2.1.0"`) {
		t.Errorf("the include does not have the version updated to:\n%s", now)
	}

	rigged.says("greet", "greet v2.1.0")

	if removed := rigged.hermetic(rigged.environ(), "remove", "hello"); removed.status != 0 {
		t.Fatalf("remove of an included package: %+v", removed)
	}

	if now := rigged.text(baseline); strings.Contains(now, "[tools.hello]") {
		t.Errorf("the include still has the package removed:\n%s", now)
	}

	// An include whose manifest moved on without its lock makes the project
	// stale, as its own would.
	rigged.file(baseline, strings.Replace(rigged.text(baseline), "v2.1.0", "v2.0.0", 1))

	if stale := rigged.child(rigged.environ(), "exec", "--", "own"); stale.status != cli.ExitStale ||
		!strings.Contains(stale.stderr, "tools.lock") {
		t.Errorf("exec with an include's lock stale: %+v", stale)
	}
}

func TestAnIncludeIsNarrowedAndOverridden(t *testing.T) {
	t.Parallel()

	rigged := newIncludingRig(t)

	// A name two packages have is nobody's, and says what decides.
	rigged.own("[[include]]\npath = \""+baseline+"\"\n", rigged.tool("greet", "v9.0.0"))

	if twice := rigged.hermetic(rigged.environ(), "lock"); twice.status == 0 ||
		!strings.Contains(twice.stderr, "greet is also in the manifest itself") ||
		!strings.Contains(twice.stderr, `overrides = "`+baseline+`"`) {
		t.Errorf("a package in the manifest and in its include: %+v", twice)
	}

	// The project's entry replaces the include's, and one it excludes is not
	// there.
	rigged.own("[[include]]\npath = \""+baseline+"\"\nexclude = [\"hello\"]\n",
		rigged.tool("greet", "v9.0.0", `overrides = "`+baseline+`"`))
	rigged.must("lock")
	rigged.says("greet", "greet v9.0.0")

	if ran := rigged.child(rigged.environ(), "exec", "--", "hello"); ran.status != cli.ExitNotFound {
		t.Errorf("exec of a package the include is excluded of: %+v", ran)
	}

	// A tool of another name that provides a name the include provides wins
	// it when its entry overrides the include.
	salute := strings.Replace(rigged.tool("salute", "v5.0.0", `overrides = "`+baseline+`"`),
		"provides = { salute =", "provides = { hello =", 1)
	rigged.own("[[include]]\npath = \""+baseline+"\"\n", salute)
	rigged.must("lock")
	rigged.says("hello", "salute v5.0.0")

	if which := rigged.must("which", "hello"); !strings.Contains(which, "salute") {
		t.Errorf("which hello = %s; want the tool that overrides", which)
	}

	for title, written := range map[string]string{
		"an include outside the project":         "[[include]]\npath = \"../tools.toml\"\n",
		"an include that is not there":           "[[include]]\npath = \"shared/none.toml\"\n",
		"an exclusion of what the include lacks": "[[include]]\npath = \"" + baseline + "\"\nexclude = [\"nothing\"]\n",
		"an include twice":                       "[[include]]\npath = \"" + baseline + "\"\n[[include]]\npath = \"" + baseline + "\"\n",
	} {
		rigged.own(written)

		if refused := rigged.hermetic(rigged.environ(), "lock"); refused.status == 0 {
			t.Errorf("%s: %+v", title, refused)
		}
	}

	// The environment an include sets is the project's.
	rigged.own("[[include]]\npath = \"" + baseline + "\"\n")
	rigged.file(baseline, rigged.header()+"path = [\"{project}/scripts\"]\nenv = { MODE = \"theirs\" }\n"+
		"pass-env = [\"TOKEN\"]\n"+rigged.tool("greet", "v2.0.0"))
	rigged.must("lock")

	explained := rigged.hermetic(rigged.environ("TOKEN=secret"), "exec", "--explain")
	for _, want := range []string{
		"MODE=theirs\tproject (env)\n",
		"TOKEN (value not shown)\tproject (pass-env)\n",
		filepath.Join(rigged.project, "scripts"),
	} {
		if explained.status != 0 || !strings.Contains(explained.stdout, want) {
			t.Errorf("an include that sets the environment: %+v; want %q", explained, want)
		}
	}

	// An include that includes what includes it is refused.
	rigged.file(baseline, rigged.header()+"[[include]]\npath = \"shared/more.toml\"\n"+rigged.tool("greet", "v2.0.0"))
	rigged.file("shared/more.toml", rigged.header()+"[[include]]\npath = \""+baseline+"\"\n")

	if refused := rigged.hermetic(rigged.environ(), "lock"); refused.status == 0 ||
		!strings.Contains(refused.stderr, "includes itself") {
		t.Errorf("an include that includes what includes it: %+v", refused)
	}

	// Nested, and not circular: the packages of both are the project's.
	rigged.file("shared/more.toml", rigged.header()+rigged.tool("hello", "v3.0.0"))
	rigged.must("lock")
	rigged.says("hello", "hello v3.0.0")
	rigged.says("greet", "greet v2.0.0")

	// A tool of an include that is for none of the project's platforms is not
	// the project's: it is not listed, and its name is free.
	other := "linux/amd64"
	if rigged.host.String() == other {
		other = "linux/arm64"
	}

	rigged.publisher.Set("/hello/v3.0.0/hello-"+strings.Replace(other, "/", "-", 1), []byte("#!/bin/sh\n"))
	rigged.file(baseline, strings.Replace(rigged.header(), `"]`, `", "`+other+`"]`, 1)+
		rigged.tool("greet", "v2.0.0", `exclude = { "`+other+`" = "not built for it" }`)+
		rigged.tool("hello", "v3.0.0", `exclude = { "`+rigged.host.String()+`" = "not built for it" }`))
	rigged.own("[[include]]\npath = \""+baseline+"\"\n", rigged.tool("hello", "v7.0.0"))
	rigged.must("lock")
	rigged.says("hello", "hello v7.0.0")
	rigged.says("greet", "greet v2.0.0")

	if listed := rigged.must("list"); strings.Contains(listed, "hello\tv3.0.0") {
		t.Errorf("list has a tool that is for none of the project's platforms:\n%s", listed)
	}
}

// An include the project has frozen is a file that is not its own to change:
// no command rewrites it or its lock, and each says whose its packages are.
func TestAFrozenIncludeIsLeftAsItIs(t *testing.T) {
	t.Parallel()

	rigged := newIncludingRig(t)
	rigged.must("lock")

	rigged.own("[[include]]\npath = \"" + baseline + "\"\nfrozen = true\n")
	rigged.must("lock")
	rigged.says("greet", "greet v2.0.0")

	theirs, lock := rigged.text(baseline), rigged.text("shared/tools.lock")
	rigged.tool("greet", "v2.1.0")

	for title, command := range map[string][]string{
		"update of its package": {"update", "greet@v2.1.0"},
		"remove of its package": {"remove", "hello"},
	} {
		refused := rigged.hermetic(rigged.environ(), command...)
		if refused.status == 0 || !strings.Contains(refused.stderr, baseline+", which the project includes frozen") {
			t.Errorf("%s: %+v", title, refused)
		}
	}

	// What is behind is still said, with whose it is to move.
	for line := range strings.SplitSeq(rigged.must("outdated"), "\n") {
		if theirs := strings.HasPrefix(line, "greet ") || strings.HasPrefix(line, "hello "); theirs !=
			strings.HasSuffix(line, "; of "+baseline+", frozen") {
			t.Errorf("outdated says of whose a package is: %q", line)
		}
	}

	// With nothing named, the project's own are updated and the include's left.
	if updated := rigged.hermetic(rigged.environ(), "update"); updated.status != 0 ||
		!strings.Contains(updated.stderr, baseline+" is frozen") {
		t.Errorf("update of the project: %+v", updated)
	}

	if rigged.text(baseline) != theirs || rigged.text("shared/tools.lock") != lock {
		t.Error("a frozen include, or its lock, was rewritten")
	}

	// Its lock comes with it: one that is not its manifest's is not made here.
	rigged.file(baseline, strings.Replace(theirs, "v2.0.0", "v2.1.0", 1))

	if refused := rigged.hermetic(rigged.environ(), "lock"); refused.status != cli.ExitStale ||
		!strings.Contains(refused.stderr, baseline+" is frozen") || rigged.text("shared/tools.lock") != lock {
		t.Errorf("lock with a frozen include's lock stale: %+v", refused)
	}
}

// A typed name is replayed from what was recorded only while every manifest
// and lock the project is read from holds what it held: an include that
// changes is asked about again, like the project's own manifest, whatever the
// length and the times of its file.
func TestATypedNameFollowsWhatTheProjectIncludes(t *testing.T) {
	t.Parallel()

	rigged := newIncludingRig(t)
	rigged.must("lock")

	hermetic := installed(t)
	links := filepath.Join(rigged.home, "bin")
	typed := filepath.Join(links, "greet"+tooltest.Exe())

	elsewhere := t.TempDir()
	tooltest.Write(t, filepath.Join(elsewhere, "greet"+tooltest.Exe()),
		tooltest.Program(t, "#!/bin/sh\necho elsewhere\n"))

	caller := rigged.environ("PATH=" + links + string(os.PathListSeparator) + elsewhere + basePath())
	asked := append([]string{asHermetic + "=1"}, caller...)

	if allowed := run(t, rigged.project, asked, hermetic, "allow"); allowed.status != 0 {
		t.Fatalf("allow: %+v", allowed)
	}

	for range 2 {
		if said := run(t, rigged.project, asked, typed); said != (outcome{0, "greet v2.0.0\n", ""}) {
			t.Fatalf("the name: %+v", said)
		}
	}

	// A pull changes the include and its lock, and leaves the project's own
	// two files as they were: locking here wrote them again, the same. What
	// pulls may keep the times of the files it writes (a copy that preserves
	// them, a tree restored from a cache), and a version written over another
	// is as long: every file that is as long as it was gets the time it had.
	own := []string{
		filepath.Join(rigged.project, manifest.Directory, manifest.File),
		filepath.Join(rigged.project, manifest.Directory, "hermetic.lock"),
	}
	theirs := []string{
		filepath.Join(rigged.project, filepath.FromSlash(baseline)),
		filepath.Join(rigged.project, "shared", "tools.lock"),
	}
	pulled := func(include string) (kept int) {
		t.Helper()

		files := slices.Concat(own, theirs)
		before := make([]os.FileInfo, len(files))

		for index, file := range files {
			info, err := os.Stat(file)
			if err != nil {
				t.Fatal(err)
			}

			before[index] = info
		}

		rigged.file(baseline, include)
		rigged.must("lock")

		for index, file := range files {
			after, err := os.Stat(file)

			switch {
			case err != nil:
				t.Fatal(err)
			case after.Size() != before[index].Size() && slices.Contains(own, file):
				t.Fatalf("%s changed with the include", file)
			case after.Size() != before[index].Size():
				continue
			}

			if err := os.Chtimes(file, before[index].ModTime(), before[index].ModTime()); err != nil {
				t.Fatal(err)
			}

			kept++
		}

		return kept
	}

	// A later version in the include.
	if kept := pulled(rigged.header() + rigged.tool("greet", "v2.1.0") + rigged.tool("hello", "v3.0.0")); kept != 4 {
		t.Fatalf("%d files look as they did after a version moved; want the four of them", kept)
	}

	for range 2 {
		if said := run(t, rigged.project, asked, typed); said != (outcome{0, "greet v2.1.0\n", ""}) {
			t.Errorf("the name, after the include moved to a later version: %+v; want greet v2.1.0", said)
		}
	}

	// Another source in the include is a decision nobody allowed. It serves
	// the file that is locked: another file at that version stops lock.
	rigged.publisher.Set("/moved/greet/v2.1.0/greet-"+rigged.host.OS()+"-"+rigged.host.Arch()+tooltest.Exe(),
		tooltest.Program(t, "#!/bin/sh\necho greet v2.1.0\n"))

	moved := strings.Replace(rigged.tool("greet", "v2.1.0"), "/greet/{version}/", "/moved/greet/{version}/", 1)
	pulled(rigged.header() + moved + rigged.tool("hello", "v3.0.0"))

	for range 2 {
		said := run(t, rigged.project, asked, typed)
		if said.status != 0 || said.stdout != "elsewhere\n" || !strings.Contains(said.stderr, "hermetic allow") {
			t.Errorf("the name, after the include's source changed: %+v; want what is next on PATH, and a word", said)
		}
	}
}

// What is recorded for a typed name names the bytes it was decided from: files
// that change while hermetic reads them, and then hold again what they held,
// do not leave a record that is fresh for one state of them and replays what
// was decided from another.
//
// Nothing here chooses the moment a file changes between two reads of it: an
// include and its lock go from one version to the other and back, as fast as
// they can be written, while the name is asked. A record of the wrong state is
// met in about one round in six where hermetic reads a file more than once.
func TestATypedNameReplaysWhatTheFilesItNamesDecide(t *testing.T) {
	t.Parallel()

	rigged := newIncludingRig(t)
	rigged.must("lock")

	hermetic := installed(t)
	links := filepath.Join(rigged.home, "bin")
	typed := filepath.Join(links, "greet"+tooltest.Exe())
	caller := rigged.environ("PATH=" + links + basePath())
	asked := append([]string{asHermetic + "=1"}, caller...)

	if allowed := run(t, rigged.project, asked, hermetic, "allow"); allowed.status != 0 {
		t.Fatalf("allow: %+v", allowed)
	}

	// The include and its lock, at each of two versions. The project's own
	// two files are the same for both.
	files := []string{
		filepath.Join(rigged.project, filepath.FromSlash(baseline)),
		filepath.Join(rigged.project, "shared", "tools.lock"),
	}
	held := func() [2][]byte {
		return [2][]byte{[]byte(rigged.read(files[0])), []byte(rigged.read(files[1]))}
	}

	states := map[string][2][]byte{"v2.0.0": held()}

	rigged.file(baseline, rigged.header()+rigged.tool("greet", "v2.1.0")+rigged.tool("hello", "v3.0.0"))
	rigged.must("lock")

	states["v2.1.0"] = held()

	// Each file is replaced whole, by a rename: it holds one version or the
	// other, and nothing in between.
	put := func(version string) error {
		for index, file := range files {
			aside := file + ".aside"

			if err := os.WriteFile(aside, states[version][index], 0o644); err != nil {
				return err
			}

			if err := os.Rename(aside, file); err != nil {
				return err
			}
		}

		return nil
	}

	for round := range 30 {
		var (
			changing sync.WaitGroup
			asking   = make(chan struct{})
		)

		changing.Go(func() {
			for {
				select {
				case <-asking:
					return
				default:
				}

				// A file that is open is not always replaced where this runs:
				// the next turn replaces it.
				_ = put("v2.1.0")
				_ = put("v2.0.0")
			}
		})

		// Whatever it answers: the files change under it.
		run(t, rigged.project, asked, typed)
		close(asking)
		changing.Wait()

		for _, version := range []string{"v2.0.0", "v2.1.0"} {
			if err := put(version); err != nil {
				t.Fatal(err)
			}

			if said := run(t, rigged.project, asked, typed); said != (outcome{0, "greet " + version + "\n", ""}) {
				t.Fatalf("round %d, the files at %s: the name says %+v", round, version, said)
			}
		}
	}
}
