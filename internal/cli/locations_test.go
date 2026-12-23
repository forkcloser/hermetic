package cli_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/tooltest"
)

// locationsSaid is what locations --json writes.
type locationsSaid struct {
	Schema    int            `json:"schema"`
	Locations []locationSaid `json:"locations"`
}

type locationSaid struct {
	Name      string `json:"name"`
	Written   string `json:"written"`
	Directory string `json:"directory"`
}

// locating makes the project of a rig name three locations, one under each
// root, and point the variable its tool prints at the first.
func locating(t *testing.T, rigged rig) {
	t.Helper()

	written := filepath.Join(rigged.project, manifest.Directory, manifest.File)

	content, err := os.ReadFile(written)
	if err != nil {
		t.Fatal(err)
	}

	located := strings.Replace(string(content), `WHERE = "{project}"`, `WHERE = "{location:work}"`, 1)
	if located == string(content) {
		t.Fatal("the manifest of the rig does not set WHERE as this test expects")
	}

	located += "\n[locations]\nwork = \"{project}/.build/work\"\nkept = \"{state}/kept\"\nevery = \"{shared}/every\"\n"

	if err = os.WriteFile(written, []byte(located), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A location is a directory hermetic makes before a tool of the project runs,
// under exec and by a typed name alike, and that a variable names; locations
// says where each is, and makes none.
func TestALocationIsMadeBeforeAToolRuns(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	locating(t, rigged)
	rigged.must("lock")

	var said locationsSaid

	if err := json.Unmarshal([]byte(rigged.must("locations", "--json")), &said); err != nil {
		t.Fatal(err)
	}

	if len(said.Locations) != 3 {
		t.Fatalf("locations --json = %+v; want three", said)
	}

	// Sorted by name: every, kept, work.
	every, kept, work := said.Locations[0], said.Locations[1], said.Locations[2]

	if work.Name != "work" || work.Written != "{project}/.build/work" ||
		work.Directory != filepath.Join(rigged.project, ".build", "work") {
		t.Errorf("the location under the project = %+v", work)
	}

	if kept.Name != "kept" || filepath.Base(kept.Directory) != "kept" ||
		filepath.Base(filepath.Dir(kept.Directory)) != "state" || !strings.HasPrefix(kept.Directory, rigged.home) {
		t.Errorf("the location under the repository's state = %+v; want it in the root, %s", kept, rigged.home)
	}

	if every.Name != "every" || every.Directory != filepath.Join(rigged.home, "shared", "every") {
		t.Errorf("the location every project shares = %+v", every)
	}

	if listed := rigged.must("locations"); listed != "every\t"+every.Directory+"\nkept\t"+kept.Directory+
		"\nwork\t"+work.Directory+"\n" {
		t.Errorf("locations = %q", listed)
	}

	all := []string{every.Directory, kept.Directory, work.Directory}

	for _, dir := range all {
		if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("locations, or exec --explain, made %s: %v", dir, err)
		}
	}

	rigged.must("exec", "--explain")

	for _, dir := range all {
		if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("exec --explain made %s: %v", dir, err)
		}
	}

	sealed := outcome{0, "MODE=plain WHERE=" + work.Directory + " GOFLAGS=unset TOKEN=unset SECRET=unset\n", ""}

	if ran := rigged.child(rigged.environ(), "exec", "--", "greet"); ran != sealed {
		t.Errorf("greet, under exec: %+v; want %+v", ran, sealed)
	}

	for _, dir := range all {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			t.Errorf("exec did not make %s: %v", dir, err)
		}
	}

	if allowed := rigged.must("allow"); !strings.Contains(
		allowed,
		"has its tools write to {project}/.build/work (work)",
	) {
		t.Errorf("allow did not show where the tools write:\n%s", allowed)
	}

	links := filepath.Join(rigged.home, "bin")
	typed := filepath.Join(links, "greet"+tooltest.Exe())
	caller := rigged.environ("PATH=" + links + basePath())
	asked := append([]string{asHermetic + "=1"}, caller...)

	if first := run(t, rigged.project, asked, typed); first != sealed {
		t.Errorf("the name, typed first: %+v; want %+v", first, sealed)
	}

	// A clean of the working tree takes the directory, and changes nothing the
	// launcher replays from: it makes the directory again itself.
	if err := os.RemoveAll(filepath.Join(rigged.project, ".build")); err != nil {
		t.Fatal(err)
	}

	if next := run(t, rigged.project, caller, typed); next != sealed {
		t.Errorf("the name, typed again: %+v; want %+v", next, sealed)
	}

	if info, err := os.Stat(work.Directory); err != nil || !info.IsDir() {
		t.Errorf("the launcher did not make %s again: %v", work.Directory, err)
	}
}

// A location is made beneath its root. A working tree can carry a symbolic
// link, and a location past one that leads out of the tree would be made
// wherever the link says: hermetic refuses it, and so does the launcher when
// the link comes after what it replays was written. A link that stays in the
// tree is followed.
func TestALocationPastALinkOutOfItsRootIsNotMade(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	locating(t, rigged)
	rigged.write(strings.Replace(rigged.manifestText(), "{project}/.build/work", "{project}/out/made/deep", 1))
	rigged.must("lock")
	rigged.must("allow")

	out := filepath.Join(rigged.project, "out")
	outside := t.TempDir()
	within := filepath.Join(rigged.project, "real")

	if err := os.Mkdir(within, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink("real", out); err != nil {
		t.Skipf("no symbolic link can be made here: %v", err)
	}

	links := filepath.Join(rigged.home, "bin")
	typed := filepath.Join(links, "greet"+tooltest.Exe())
	caller := rigged.environ("PATH=" + links + basePath())
	asked := append([]string{asHermetic + "=1"}, caller...)

	sealed := outcome{
		0, "MODE=plain WHERE=" + filepath.Join(out, "made", "deep") + " GOFLAGS=unset TOKEN=unset SECRET=unset\n", "",
	}

	// Through a link that stays in the tree, and written for the launcher.
	if first := run(t, rigged.project, asked, typed); first != sealed {
		t.Fatalf("the name, typed with a link that stays in the tree: %+v; want %+v", first, sealed)
	}

	if info, err := os.Stat(filepath.Join(within, "made", "deep")); err != nil || !info.IsDir() {
		t.Errorf("the location was not made through the link: %v", err)
	}

	// The link now leads out of the tree, and no file the launcher replays
	// from has changed.
	if err := errors.Join(os.Remove(out), os.Symlink(outside, out)); err != nil {
		t.Fatal(err)
	}

	refusals := map[string]outcome{
		"the launcher, replaying": run(t, rigged.project, caller, typed),
		"exec":                    rigged.child(rigged.environ(), "exec", "--", "greet"),
		"env":                     rigged.hermetic(rigged.environ(), "env", "--json"),
		"launch":                  rigged.child(caller, "launch", "greet", "--"),
	}

	for what, refused := range refusals {
		if refused.status == 0 || refused.stdout != "" || !strings.Contains(refused.stderr, "location") {
			t.Errorf("%s, with a link that leads out of the tree: %+v; want the location refused", what, refused)
		}
	}

	if left, err := os.ReadDir(outside); err != nil || len(left) != 0 {
		t.Errorf("where the link leads holds %v, %v; want nothing made there", left, err)
	}

	// locations says where each is and makes none, whatever is in the way.
	if listed := rigged.hermetic(rigged.environ(), "locations"); listed.status != 0 ||
		!strings.Contains(listed.stdout, "work\t"+filepath.Join(out, "made", "deep")+"\n") {
		t.Errorf("locations: %+v", listed)
	}
}
