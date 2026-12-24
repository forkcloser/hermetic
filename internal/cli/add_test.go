package cli_test

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/lockfile"
	"github.com/forkcloser/hermetic/internal/machine/machinetest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/releasetest"
	"github.com/forkcloser/hermetic/internal/store/storetest"
	"github.com/forkcloser/hermetic/internal/tooltest"
)

// other is a platform that is not the host's.
func other(t *testing.T, host platform.Platform) platform.Platform {
	t.Helper()

	name := "linux/amd64"
	if host.String() == name {
		name = "darwin/arm64"
	}

	target, err := platform.Parse(name)
	if err != nil {
		t.Fatal(err)
	}

	return target
}

// exe is what the name of a program's file ends with on target.
func exe(target platform.Platform) string {
	if target.OS() == "windows" {
		return ".exe"
	}

	return ""
}

// program is a file target runs, that does what script does: one the host
// runs, when target is the host.
func program(t *testing.T, target platform.Platform, script string) string {
	t.Helper()

	if target.OS() == "windows" {
		return string(tooltest.Program(t, script))
	}

	return script
}

// placed is how a manifest writes exe, when the host makes one of its
// platforms Windows.
func placed() string {
	if runtime.GOOS == "windows" {
		return "{exe}"
	}

	return ""
}

// releasing makes the GitHub a rig plays hold a repository whose releases are
// each an archive of the program named after it, for the host and for another
// platform, with no evidence: a version, and the day of March it came out.
func releasing(t *testing.T, publisher *releasetest.Server, repository string, id int64, days map[string]int) {
	t.Helper()

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	elsewhere := other(t, host)
	spelt := map[string]string{
		"darwin":  "macOS",
		"linux":   "linux",
		"windows": "windows",
		"amd64":   "x86_64",
		"arm64":   "arm64",
	}
	_, name, _ := strings.Cut(repository, "/")
	file := func(version string, target platform.Platform) string {
		return name + "_" + version + "_" + spelt[target.OS()] + "_" + spelt[target.Arch()] + ".tar.gz"
	}

	publisher.Describe(t, repository, id, 77)

	var releases []releasetest.Release

	for version, day := range days {
		releases = append(releases, releasetest.Release{
			Tag: "v" + version, Published: march(day),
			Files: []string{file(version, host), file(version, elsewhere), "checksums.txt", name + ".deb"},
		})

		for _, target := range []platform.Platform{host, elsewhere} {
			publisher.Set("/"+repository+"/releases/download/v"+version+"/"+file(version, target),
				releasetest.TarGz(
					t,
					releasetest.File{
						Name:       name + "-" + version + "/bin/" + name + exe(target),
						Body:       program(t, target, "#!/bin/sh\necho "+name+" "+version+"\n"),
						Executable: true,
					},
					releasetest.File{
						Name:       name + "-" + version + "/libexec/helper" + exe(target),
						Body:       program(t, target, "#!/bin/sh\n"),
						Executable: true,
					},
					releasetest.File{Name: name + "-" + version + "/README", Body: "read me"},
				))
		}
	}

	publisher.Publish(t, repository, releases...)
}

// unaddedRig is a project with no tool, and a GitHub the rig plays where
// acme/greet released 1.0.0 and 1.1.0 long ago and 1.2.0 yesterday, each as an
// archive for the host and for another platform, with no evidence.
func unaddedRig(t *testing.T) (rig, string) {
	t.Helper()

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	elsewhere := other(t, host)

	publisher := releasetest.Serve(t, nil)
	releasing(t, publisher, greetRepository, 4242, map[string]int{"1.0.0": 1, "1.1.0": 10, "1.2.0": 19})

	projectDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	home := t.TempDir()
	storetest.Writable(t, home)

	rigged := rig{
		t: t, publisher: publisher, project: projectDir, home: home,
		now: func() time.Time { return march(20) },
	}

	written := `schema = 1
platforms = ["` + host.String() + `", "` + elsewhere.String() + `"]   # where we work
`
	rigged.write(written)

	return rigged, written
}

func (r rig) manifestText() string {
	r.t.Helper()

	content, err := os.ReadFile(filepath.Join(r.project, ".hermetic", "hermetic.toml"))
	if err != nil {
		r.t.Fatal(err)
	}

	return string(content)
}

func TestAddRefusesWhatNobodyDecided(t *testing.T) {
	t.Parallel()

	rigged, written := unaddedRig(t)

	refused := rigged.hermetic(rigged.environ(), "add", greetRepository)
	if refused.status != cli.ExitFailure || !strings.Contains(refused.stderr, `--opt-out authenticity="<why>"`) {
		t.Errorf("add of an unsigned tool: %+v", refused)
	}

	// A file nothing vouches for, and nobody accepted, is not unpacked.
	trees, err := filepath.Glob(filepath.Join(rigged.home, "store", "trees", "*", "*", "*"))
	if err != nil || len(trees) != 0 {
		t.Errorf("add of an unsigned tool left trees in the store: %v, %v", trees, err)
	}

	for name, args := range map[string][]string{
		"an opt-out with no reason": {"add", greetRepository, "--opt-out", "authenticity"},
		"an opt-out of nothing":     {"add", greetRepository, "--opt-out", "checksums=none"},
		"what is no repository":     {"add", "greet"},
		"two repositories":          {"add", greetRepository, "acme/other"},
		"no repository":             {"add"},
	} {
		if got := rigged.hermetic(rigged.environ(), args...); got.status != cli.ExitUsage {
			t.Errorf("%s: %+v", name, got)
		}
	}

	if got := rigged.hermetic(
		rigged.environ(),
		"add",
		"acme/absent",
		"--opt-out",
		"authenticity=none",
	); got.status == 0 {
		t.Errorf("add of a repository GitHub does not have: %+v", got)
	}

	if got := rigged.hermetic(
		rigged.environ(),
		"add",
		greetRepository+"@9.9.9",
		"--opt-out",
		"authenticity=none",
	); got.status == 0 ||
		!strings.Contains(got.stderr, "9.9.9") {
		t.Errorf("add of a version never released: %+v", got)
	}

	if now := rigged.manifestText(); now != written {
		t.Errorf("a refused add changed the manifest:\n%s", now)
	}
}

// A tool whose program is one the project runs from the host would leave a
// project that runs nothing: it is refused before anything is written.
func TestAddRefusesANameTheProjectHasAlready(t *testing.T) {
	t.Parallel()

	rigged, written := unaddedRig(t)

	shell := hostShell()
	program, _, _ := strings.Cut(strings.TrimPrefix(shell, "\n[system."+runtime.GOOS+"]\n"), " =")
	written += strings.Replace(shell, "\n"+program+" =", "\ngreet =", 1)
	rigged.write(written)

	refused := rigged.hermetic(rigged.environ(), "add", "--opt-out", "authenticity=a test's tool", greetRepository)
	if refused.status == 0 || !strings.Contains(refused.stderr, "system."+runtime.GOOS+".greet") ||
		!strings.Contains(refused.stderr, "nothing is written") {
		t.Errorf("add of a tool whose program is the host's: %+v", refused)
	}

	if now := rigged.manifestText(); now != written {
		t.Errorf("a refused add changed the manifest:\n%s", now)
	}
}

// hermetic's own name is nobody's to provide: a package whose program is named
// so would be written, locked, and leave a project in which nothing runs.
func TestAddRefusesHermeticsOwnName(t *testing.T) {
	t.Parallel()

	rigged, written := unaddedRig(t)
	releasing(t, rigged.publisher, "acme/hermetic", 4343, map[string]int{"1.0.0": 1})

	refused := rigged.hermetic(rigged.environ(), "add", "--opt-out", "authenticity=a test's tool", "acme/hermetic")
	if refused.status == 0 || !strings.Contains(refused.stderr, "the name is hermetic's own") {
		t.Errorf("add of a tool whose program is named hermetic: %+v", refused)
	}

	if now := rigged.manifestText(); now != written {
		t.Errorf("a refused add changed the manifest:\n%s", now)
	}

	if _, err := os.Lstat(
		filepath.Join(rigged.project, ".hermetic", "hermetic.lock"),
	); !errors.Is(
		err,
		fs.ErrNotExist,
	) {
		t.Errorf("a refused add left a lock: %v", err)
	}
}

func TestAddDescribesAndLocks(t *testing.T) {
	t.Parallel()

	rigged, written := unaddedRig(t)

	added := rigged.hermetic(rigged.environ(), "add", "--opt-out", "authenticity=a test's tool, signed by nobody",
		greetRepository)
	if added.status != 0 {
		t.Fatalf("add: %+v", added)
	}

	// The latest past the cooldown, with what a reviewer is trusting.
	for _, said := range []string{
		"greet 1.1.0, published 10 days ago", "acme/greet (GitHub's repository 4242, owner 77)",
		"provides  greet\n", "gives up  authenticity: a test's tool, signed by nobody",
	} {
		if !strings.Contains(added.stdout, said) {
			t.Errorf("add does not say %q:\n%s", said, added.stdout)
		}
	}

	if !strings.Contains(added.stderr, "greet 1.2.0 was published 24 hours ago, inside the cooldown of 3 days") {
		t.Errorf("add does not say what waits:\n%s", added.stderr)
	}

	now := rigged.manifestText()
	if !strings.HasPrefix(now, written) {
		t.Errorf("add changed what the manifest held:\n%s", now)
	}

	for _, line := range []string{
		"[tools.greet]", `version = "1.1.0"`, `tag = "v{version}"`, `unpack = "tar.gz"`,
		`/acme/greet/releases/download/{tag}/greet_{version}_{os}_{arch}.tar.gz"`,
		`provides = { greet = "greet-{version}/bin/greet` + placed() + `" }`,
		`opt-out.authenticity = "a test's tool, signed by nobody"`,
	} {
		if !strings.Contains(now, line) {
			t.Errorf("the manifest has no %s:\n%s", line, now)
		}
	}

	// It runs, and from the lock add wrote.
	if ran := rigged.child(rigged.environ(), "exec", "--", "greet"); ran.status != 0 || ran.stdout != "greet 1.1.0\n" {
		t.Errorf("exec greet: %+v", ran)
	}

	again := rigged.hermetic(rigged.environ(), "add", greetRepository, "--opt-out", "authenticity=none")
	if again.status != cli.ExitUsage || !strings.Contains(again.stderr, "--name") {
		t.Errorf("add of a name the project has: %+v", again)
	}

	// Under another name its program is still the first's: nothing is written.
	twice := rigged.hermetic(rigged.environ(), "add", greetRepository+"@1.0.0", "--name", "old",
		"--opt-out", "authenticity=none")
	if twice.status == 0 || !strings.Contains(twice.stderr, "greet is provided by greet and by old") ||
		rigged.manifestText() != now {
		t.Errorf("add of a tool whose program another provides: %+v", twice)
	}

	rigged.must("remove", "greet")

	// A version named is taken inside the cooldown, and said to be.
	named := rigged.hermetic(rigged.environ(), "add", greetRepository+"@1.2.0", "--name", "greet-next",
		"--opt-out", "authenticity=none")
	if named.status != 0 ||
		!strings.Contains(named.stderr, "greet-next 1.2.0 is inside the cooldown of 3 days; taken") {
		t.Errorf("add of a version named: %+v", named)
	}
}

// A file a release names in a way no pattern of placeholders writes is found
// among the release's files, and the lock records the name found.
func TestAFileIsFoundAmongAReleasesFiles(t *testing.T) {
	t.Parallel()

	rigged, _ := unaddedRig(t)

	rigged.must("add", greetRepository, "--opt-out", "authenticity=none")

	computed := rigged.manifestText()
	if !strings.Contains(computed, "/greet_{version}_{os}_{arch}.tar.gz") {
		t.Fatalf("the manifest names no file as expected:\n%s", computed)
	}

	// A * is any run of characters: one, several of them, or none.
	for _, pattern := range []string{"/greet_{version}*_{os}_{arch}", "/*t_*.0_{os}_{arch}", "/greet_*_{os}_{arch}"} {
		rigged.write(strings.Replace(computed, "/greet_{version}_{os}_{arch}", pattern, 1))
		rigged.must("lock")

		lock, err := os.ReadFile(filepath.Join(rigged.project, ".hermetic", "hermetic.lock"))
		if err != nil {
			t.Fatal(err)
		}

		if !strings.Contains(string(lock), "/greet_1.1.0_") || strings.Contains(string(lock), "*") {
			t.Errorf("the lock does not record the file %s finds:\n%s", pattern, lock)
		}
	}

	if ran := rigged.child(rigged.environ(), "exec", "--", "greet"); ran.status != 0 || ran.stdout != "greet 1.1.0\n" {
		t.Errorf("exec greet: %+v", ran)
	}

	for title, test := range map[string]struct{ pattern, said string }{
		"no file answers":      {"/nothing_*_{os}_{arch}", "no file of the release v1.1.0"},
		"several files answer": {"/greet_*", "2 files of the release v1.1.0"},
		// Beside a *, every other character is itself.
		"a question mark":          {"/greet_?.1.0_*_{arch}", "no file of the release v1.1.0"},
		"a class between brackets": {"/greet_[0-9].1.0_*_{arch}", "no file of the release v1.1.0"},
		// What starts a name does not end it too: no run is counted twice.
		"a name shorter than what is around the *": {
			"/greet_{version}_{os}_{arch}.tar*", "no file of the release v1.1.0",
		},
	} {
		rigged.write(strings.Replace(computed, "/greet_{version}_{os}_{arch}", test.pattern, 1))

		if refused := rigged.hermetic(rigged.environ(), "lock"); refused.status == 0 ||
			!strings.Contains(refused.stderr, test.said) {
			t.Errorf("%s: %+v; want %q", title, refused, test.said)
		}
	}
}

func TestRemove(t *testing.T) {
	t.Parallel()

	rigged, written := unaddedRig(t)

	rigged.must("add", greetRepository, "--opt-out", "authenticity=none")

	// A second tool of the same release's files, as an owner writes one by
	// hand, under a name of its own.
	entry := rigged.manifestText()[len(written):]

	second := strings.NewReplacer("[tools.greet]", "[tools.old]", `version = "1.1.0"`, `version = "1.0.0"`,
		"provides = { greet =", "provides = { salute =").Replace(entry)
	if !strings.Contains(second, "salute =") {
		t.Fatalf("the entry add wrote does not provide greet as this test expects:\n%s", entry)
	}

	rigged.write(rigged.manifestText() + second)
	rigged.must("lock")

	if got := rigged.hermetic(rigged.environ(), "remove", "absent"); got.status != cli.ExitUnknown {
		t.Errorf("remove of a tool the project has not: %+v", got)
	}

	rigged.must("remove", "greet")

	content, err := os.ReadFile(filepath.Join(rigged.project, ".hermetic", "hermetic.lock"))
	if err != nil {
		t.Fatal(err)
	}

	lock, err := lockfile.Parse(content)
	if err != nil {
		t.Fatal(err)
	}

	if _, kept := lock.Tools["old"]; !kept || len(lock.Tools) != 1 {
		t.Errorf("the lock holds %d tools after remove; want old alone", len(lock.Tools))
	}

	// The project is not stale, and the name is gone from its environment.
	if ran := rigged.child(rigged.environ(), "exec", "--", "salute"); ran.status != 0 || ran.stdout != "greet 1.0.0\n" {
		t.Errorf("exec salute, which old provides: %+v", ran)
	}

	if ran := rigged.child(rigged.environ(), "exec", "--", "greet"); ran.status == 0 {
		t.Errorf("exec greet, which nothing provides any more: %+v", ran)
	}

	rigged.must("remove", "old")

	if now := rigged.manifestText(); strings.TrimRight(now, "\n") != strings.TrimRight(written, "\n") {
		t.Errorf("with every tool removed, the manifest is not what it was:\n%s", now)
	}
}

// A release whose file is the program itself names it after its platform; the
// tool is run by its own name.
func TestAddNamesAProgramThatIsTheFileAfterItsTool(t *testing.T) {
	t.Parallel()

	rigged, _ := unaddedRig(t)

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	const repository = "acme/tell"

	rigged.publisher.Describe(t, repository, 4343, 77)

	files := make([]string, 0, 2)

	for _, target := range []platform.Platform{host, other(t, host)} {
		file := "tell-" + target.OS() + "-" + target.Arch() + exe(target)
		files = append(files, file)

		rigged.publisher.Set("/"+repository+"/releases/download/v2.0.0/"+file,
			[]byte(program(t, target, "#!/bin/sh\necho told\n")))
	}

	rigged.publisher.Publish(t, repository, releasetest.Release{Tag: "v2.0.0", Published: march(1), Files: files})

	added := rigged.hermetic(rigged.environ(), "add", "--opt-out", "authenticity=a test's tool", repository)
	if added.status != 0 {
		t.Fatalf("add: %+v", added)
	}

	now := rigged.manifestText()
	if !strings.Contains(now, `provides = { tell = "tell-{os}-{arch}`+placed()+`" }`) ||
		strings.Contains(now, "[tools.tell.platform") {
		t.Errorf("the manifest does not name the program after its tool, once for every platform:\n%s", now)
	}

	if ran := rigged.child(rigged.environ(), "exec", "--", "tell"); ran.status != 0 || ran.stdout != "told\n" {
		t.Errorf("exec tell: %+v", ran)
	}
}

// A release with no file for one of the project's platforms is added without
// it when the owner says so, and why.
func TestAddTakesAToolThatIsNotForEveryPlatform(t *testing.T) {
	t.Parallel()

	rigged, _ := unaddedRig(t)

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	const repository = "acme/here"

	file, elsewhere := "here-"+host.OS()+"-"+host.Arch()+exe(host), other(t, host).String()

	rigged.publisher.Describe(t, repository, 4444, 77)
	rigged.publisher.Set(
		"/"+repository+"/releases/download/v3.0.0/"+file,
		[]byte(program(t, host, "#!/bin/sh\necho here\n")),
	)
	rigged.publisher.Publish(t, repository,
		releasetest.Release{Tag: "v3.0.0", Published: march(1), Files: []string{file}})

	add := func(more ...string) outcome {
		return rigged.hermetic(rigged.environ(),
			append([]string{"add", "--opt-out", "authenticity=a test's tool", repository}, more...)...)
	}

	if refused := add(); refused.status == 0 || !strings.Contains(refused.stderr, "none is for "+elsewhere) ||
		!strings.Contains(refused.stderr, "--exclude") {
		t.Errorf("add of a tool one platform has no file of: %+v", refused)
	}

	for said, excluded := range map[string][]string{
		"--exclude names a platform of the project": {"--exclude", "plan9/amd64=no build"},
		"--exclude says why":                        {"--exclude", elsewhere},
		"--exclude leaves none":                     {"--exclude", elsewhere + "=no build", "--exclude", host.String() + "=no build"},
	} {
		if not := add(excluded...); not.status != cli.ExitUsage || !strings.Contains(not.stderr, said) {
			t.Errorf("add %v: %+v; want %q", excluded, not, said)
		}
	}

	if added := add("--exclude", elsewhere+"=no build"); added.status != 0 {
		t.Fatalf("add: %+v", added)
	}

	if now := rigged.manifestText(); !strings.Contains(now, `exclude = { "`+elsewhere+`" = "no build" }`+"\n") {
		t.Errorf("the manifest does not say which platform the tool is not for:\n%s", now)
	}

	if ran := rigged.child(rigged.environ(), "exec", "--", "here"); ran.status != 0 || ran.stdout != "here\n" {
		t.Errorf("exec here: %+v", ran)
	}
}

// A release whose file for a platform holds a program of another architecture
// is added once emulation is given up for that platform, and for it alone.
func TestAddTakesAProgramOfAnotherArchitectureWhereEmulationIsGivenUp(t *testing.T) {
	t.Parallel()

	const repository = "acme/probe"

	rigged, _ := unaddedRig(t)
	rigged.publisher.Describe(t, repository, 4343, 77)
	rigged.publisher.Publish(t, repository, releasetest.Release{
		Tag: "v1.0.0", Published: march(1),
		Files: []string{"probe-1.0.0-linux-aarch64.tar.gz", "probe-1.0.0-linux-x86_64.tar.gz"},
	})

	// The publisher builds for one architecture, and names a file for each.
	for _, name := range []string{"probe-1.0.0-linux-aarch64.tar.gz", "probe-1.0.0-linux-x86_64.tar.gz"} {
		rigged.publisher.Set("/"+repository+"/releases/download/v1.0.0/"+name, releasetest.TarGz(t,
			releasetest.File{
				Name: "bin/probe", Body: string(machinetest.Program(t, "linux", "amd64")), Executable: true,
			}))
	}

	written := "schema = 1\nplatforms = [\"linux/amd64\", \"linux/arm64\"]\n"
	rigged.write(written)

	refused := rigged.hermetic(rigged.environ(), "add", repository, "--opt-out", unsigned)
	if refused.status != cli.ExitFailure || !strings.Contains(refused.stderr,
		`probe, at "bin/probe", is a program built for linux/amd64, and linux/arm64 runs one built for linux/arm64`) ||
		!strings.Contains(refused.stderr, `--opt-out emulation@linux/arm64="<why>"`) {
		t.Fatalf("add: %+v", refused)
	}

	if now := rigged.manifestText(); now != written {
		t.Errorf("a refused add changed the manifest:\n%s", now)
	}

	rigged.must("add", repository, "--opt-out", unsigned, "--opt-out", "emulation@linux/arm64=no arm64 build")

	now := rigged.manifestText()
	if !strings.Contains(now, "[tools.probe.platform.\"linux/arm64\"]\nopt-out.emulation = \"no arm64 build\"\n") ||
		strings.Contains(now, `platform."linux/amd64"`) {
		t.Errorf("the manifest gives emulation up for linux/arm64 alone:\n%s", now)
	}

	if locked := rigged.read(filepath.Join(rigged.project, ".hermetic", "hermetic.lock")); !strings.Contains(
		locked, "probe-1.0.0-linux-aarch64.tar.gz",
	) {
		t.Errorf("linux/arm64 is not locked to its own file:\n%s", locked)
	}
}

// A file whose name says a system and no architecture is a platform's where
// the release's other names show that it leaves one out, and add says that it
// guessed. What says whether the program in it is the platform's is the
// program: add refuses the one built for another, and writes nothing.
func TestAddTakesAFileThatNamesNoArchitecture(t *testing.T) {
	t.Parallel()

	const (
		repository = "acme/probe"
		script     = "#!/bin/sh\necho probed\n"
	)

	for title, test := range map[string]struct {
		platforms string
		files     map[string]string
		// source is the entry's, after the release's address, and guessed what
		// add says of the file no name gave; refused, what a refusal says.
		source, guessed, refused string
	}{
		"a universal program of macOS": {
			platforms: `"darwin/arm64", "linux/amd64"`,
			files: map[string]string{
				"probe-1.0.0-macos-universal.tar.gz": string(machinetest.Program(t, "darwin", "amd64", "arm64")),
				"probe-1.0.0-linux-x86_64.tar.gz":    string(machinetest.Program(t, "linux", "amd64")),
			},
			source:  "{tag}/probe-{version}-{os}-universal.tar.gz",
			guessed: "probe-1.0.0-macos-universal.tar.gz is for darwin/arm64: its name says no architecture",
		},
		"the file that leaves out the architecture another says": {
			platforms: `"linux/amd64", "linux/arm64"`,
			files: map[string]string{
				"probe-1.0.0-linux.tar.gz":         string(machinetest.Program(t, "linux", "amd64")),
				"probe-1.0.0-linux-aarch64.tar.gz": string(machinetest.Program(t, "linux", "arm64")),
			},
			source:  "{tag}/probe-{version}-{os}.tar.gz",
			guessed: "probe-1.0.0-linux.tar.gz is for linux/amd64: its name says no architecture",
		},
		"a program of the architecture another file says": {
			platforms: `"linux/amd64", "linux/arm64"`,
			files: map[string]string{
				"probe-1.0.0-linux.tar.gz":         string(machinetest.Program(t, "linux", "arm64")),
				"probe-1.0.0-linux-aarch64.tar.gz": string(machinetest.Program(t, "linux", "arm64")),
			},
			refused: `probe, at "bin/probe", is a program built for linux/arm64, and linux/amd64 runs one built for ` +
				`linux/amd64`,
		},
		"a script under a word that may say an architecture": {
			platforms: `"linux/amd64", "linux/arm64"`,
			files: map[string]string{
				"probe-1.0.0-x86_64-unknown-linux-gnu.tar.gz":    string(machinetest.Program(t, "linux", "amd64")),
				"probe-1.0.0-riscv64gc-unknown-linux-gnu.tar.gz": script,
			},
			refused: "none is for linux/arm64 among ",
		},
		"a script alone, under a name that says no architecture": {
			platforms: `"linux/amd64", "linux/arm64"`,
			files:     map[string]string{"probe-1.0.0-linux.tar.gz": script},
			refused:   "none is for linux/amd64 among ",
		},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			rigged, _ := unaddedRig(t)
			rigged.publisher.Describe(t, repository, 4343, 77)
			rigged.publisher.Publish(t, repository, releasetest.Release{
				Tag: "v1.0.0", Published: march(1), Files: slices.Sorted(maps.Keys(test.files)),
			})

			for name, program := range test.files {
				rigged.publisher.Set("/"+repository+"/releases/download/v1.0.0/"+name, releasetest.TarGz(t,
					releasetest.File{Name: "bin/probe", Body: program, Executable: true}))
			}

			written := "schema = 1\nplatforms = [" + test.platforms + "]\n"
			rigged.write(written)

			added := rigged.hermetic(rigged.environ(), "add", repository, "--opt-out", unsigned)

			if test.refused != "" {
				if added.status != cli.ExitFailure || !strings.Contains(added.stderr, test.refused) {
					t.Errorf("add: %+v", added)
				}

				if now := rigged.manifestText(); now != written {
					t.Errorf("a refused add changed the manifest:\n%s", now)
				}

				return
			}

			if added.status != 0 || !strings.Contains(added.stdout, "  guessed   "+test.guessed+"\n") {
				t.Fatalf("add: %+v", added)
			}

			release := rigged.publisher.URL + "/" + repository + "/releases/download/"
			if now := rigged.manifestText(); !strings.Contains(now, `source = "`+release+test.source+`"`+"\n") {
				t.Errorf("the manifest has no source %s%s:\n%s", release, test.source, now)
			}
		})
	}
}
