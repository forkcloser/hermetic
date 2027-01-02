package cli_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/forkcloser/hermetic/internal/cli"
	"github.com/forkcloser/hermetic/internal/manifest"
	"github.com/forkcloser/hermetic/internal/platform"
	"github.com/forkcloser/hermetic/internal/root"
	"github.com/forkcloser/hermetic/internal/tooltest"
)

// installed is a directory holding hermetic and the launcher that ships beside
// it, as an installation does: hermetic is this test binary, the launcher is
// built.
func installed(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()

	build := exec.CommandContext(t.Context(), "go", "build", "-o", filepath.Join(dir, "hermetic-launch"+tooltest.Exe()),
		"github.com/forkcloser/hermetic/cmd/hermetic-launch")

	var output bytes.Buffer

	build.Stdout, build.Stderr = &output, &output

	if err := tooltest.Run(build); err != nil {
		t.Fatalf("build the launcher: %v\n%s", err, output.String())
	}

	return itself(t, dir)
}

// itself puts this test binary in dir under hermetic's name, and returns where.
//
// It is linked where the two directories are on one file system, and copied
// where they are not.
func itself(t *testing.T, dir string) string {
	t.Helper()

	placed := filepath.Join(dir, "hermetic"+tooltest.Exe())
	if os.Link(os.Args[0], placed) == nil {
		return placed
	}

	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}

	tooltest.Write(t, placed, self)

	return placed
}

// basePath is what follows a caller's own directories on its PATH: where Unix
// keeps a shell, and nothing on Windows, whose tools here need none.
func basePath() string {
	if runtime.GOOS == "windows" {
		return ""
	}

	return string(os.PathListSeparator) + "/usr/bin:/bin"
}

// run runs a file as its own process in a directory, as a shell does a typed
// name.
func run(t *testing.T, dir string, environ []string, file string, args ...string) outcome {
	t.Helper()

	var stdout, stderr bytes.Buffer

	command := exec.CommandContext(t.Context(), file, args...)
	command.Dir = dir
	command.Env = environ
	command.Stdout, command.Stderr = &stdout, &stderr

	return left(t, command, tooltest.Run(command), &stdout, &stderr)
}

func TestATypedNameRunsSealedOnceTheProjectIsAllowed(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	hermetic := installed(t)
	links := filepath.Join(rigged.home, "bin")
	typed := filepath.Join(links, "greet"+tooltest.Exe())

	// What the name means when hermetic stands aside.
	elsewhere := outside(t)
	tooltest.Write(t, filepath.Join(elsewhere, "greet"+tooltest.Exe()),
		tooltest.Program(t, "#!/bin/sh\necho elsewhere\n"))

	within := filepath.Join(rigged.project, "deep", "inside")
	if err := os.MkdirAll(within, 0o755); err != nil {
		t.Fatal(err)
	}

	path := "PATH=" + links + string(os.PathListSeparator) + elsewhere + basePath()
	caller := rigged.environ("TOKEN=secret", "SECRET=not asked for", path)
	asked := append([]string{asHermetic + "=1"}, caller...)

	allowed := run(t, rigged.project, asked, hermetic, "allow")
	if allowed.status != 0 {
		t.Fatalf("allow: %+v", allowed)
	}

	for _, shown := range []string{
		"tool greet v1.0.0", "runs as greet", "gives up authenticity: a test's tool, signed by nobody",
		"sets MODE=plain", "passes the caller's TOKEN", "adds to PATH {project}/scripts", "allowed: " + rigged.project,
	} {
		if !strings.Contains(allowed.stdout, shown) {
			t.Errorf("allow did not show %q:\n%s", shown, allowed.stdout)
		}
	}

	sealed := outcome{0, "MODE=plain WHERE=" + rigged.project + " GOFLAGS=unset TOKEN=secret SECRET=unset\n", ""}

	// The first call has nothing to replay, and asks hermetic.
	if first := run(t, within, asked, typed); first != sealed {
		t.Errorf("the name, typed first: %+v; want %+v", first, sealed)
	}

	// The next has: with nothing to make this binary be hermetic, a call that
	// reached it would run the tests instead.
	if next := run(t, within, caller, typed); next != sealed {
		t.Errorf("the name, typed again: %+v; want %+v", next, sealed)
	}

	if failed := run(
		t,
		within,
		append([]string{"STATUS=7"}, caller...),
		typed,
	); failed.status != 7 ||
		failed.stderr != "" {
		t.Errorf("the name, exiting 7: %+v", failed)
	}

	// Outside any project the name is whatever comes next.
	if outside := run(t, elsewhere, caller, typed); outside != (outcome{0, "elsewhere\n", ""}) {
		t.Errorf("the name, typed outside the project: %+v", outside)
	}

	// A manifest that decides something else was not allowed.
	rigged.manifest(`version = "v1.0.0"` + "\n" + `outside-links = ["a/change/nobody/allowed"]`)
	rigged.must("lock")

	changed := run(t, within, asked, typed)
	if changed.status != 0 || changed.stdout != "elsewhere\n" || !strings.Contains(changed.stderr, "hermetic allow") {
		t.Errorf("the name, after the manifest changed: %+v", changed)
	}

	// The launcher stands aside by itself from then on, and says the same at
	// each call: with nothing to make this binary be hermetic, a call that
	// reached it would run the tests instead.
	if again := run(t, within, caller, typed); again != (outcome{0, "elsewhere\n", changed.stderr}) {
		t.Errorf("the name, typed again after the manifest changed: %+v; want it said again: %q", again, changed.stderr)
	}

	if again := run(t, rigged.project, asked, hermetic, "allow"); again.status != 0 {
		t.Fatalf("allow again: %+v", again)
	}

	if back := run(t, within, asked, typed); back != sealed {
		t.Errorf("the name, allowed again: %+v; want %+v", back, sealed)
	}

	if taken := run(t, rigged.project, asked, hermetic, "disallow"); taken.status != 0 {
		t.Fatalf("disallow: %+v", taken)
	}

	gone := run(t, within, asked, typed)
	if gone.status != 0 || gone.stdout != "elsewhere\n" || !strings.Contains(gone.stderr, "nobody allowed it yet") {
		t.Errorf("the name, once disallowed: %+v", gone)
	}

	// With nothing next, the name is not found, as a shell says it.
	alone := rigged.environ("PATH=" + links)

	missing := run(t, elsewhere, alone, typed)
	if missing.status != cli.ExitNotFound || missing.stderr != "hermetic: command not found: greet\n" {
		t.Errorf("the name, with nothing next: %+v", missing)
	}
}

// The launcher answers a typed name alone once hermetic prepared it, so it
// holds hermetic's variables to hermetic's rules itself: a call is not refused
// the first time and run the next.
func TestATypedNameHoldsHermeticsVariablesToTheirRules(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)
	rigged.must("lock")

	hermetic := installed(t)
	links := filepath.Join(rigged.home, "bin")
	typed := filepath.Join(links, "greet"+tooltest.Exe())

	caller := rigged.environ("TOKEN=secret", "PATH="+links+basePath())
	asked := append([]string{asHermetic + "=1"}, caller...)

	if allowed := run(t, rigged.project, asked, hermetic, "allow"); allowed.status != 0 {
		t.Fatalf("allow: %+v", allowed)
	}

	sealed := outcome{0, "MODE=plain WHERE=" + rigged.project + " GOFLAGS=unset TOKEN=secret SECRET=unset\n", ""}

	if first := run(t, rigged.project, asked, typed); first != sealed {
		t.Fatalf("the name, typed first: %+v; want %+v", first, sealed)
	}

	// From here nothing makes this binary be hermetic: a call that reached it
	// would run the tests instead.
	above, base := filepath.Split(rigged.project)

	for _, refused := range []struct {
		set, dir, says string
	}{
		{"HERMETIC_OFLINE=1", rigged.project, "HERMETIC_OFLINE"},
		{root.OfflineVariable + "=yes", rigged.project, "neither 1 nor 0"},
		{root.ProjectVariable + "=" + base, above, "not an absolute path"},
		{root.ProjectVariable + "=", rigged.project, "not an absolute path"},
		{root.HomeVariable + "=home", rigged.project, "not an absolute path"},
	} {
		got := run(t, refused.dir, append(slices.Clone(caller), refused.set), typed)
		if got.status != cli.ExitFailure || got.stdout != "" || !strings.Contains(got.stderr, refused.says) ||
			!strings.HasPrefix(got.stderr, "hermetic: ") {
			t.Errorf("the name, typed with %s: %+v; want it refused, saying %q", refused.set, got, refused.says)
		}
	}

	// The root is the same one however its path is spelt.
	spelt := root.HomeVariable + "=" + rigged.home + string(filepath.Separator) + "." + string(filepath.Separator)
	if same := run(t, rigged.project, append(slices.Clone(caller), spelt), typed); same != sealed {
		t.Errorf("the name, typed with %s: %+v; want %+v", spelt, same, sealed)
	}

	if offline := run(
		t,
		rigged.project,
		append(slices.Clone(caller), root.OfflineVariable+"=0"),
		typed,
	); offline != sealed {
		t.Errorf("the name, typed with the network left on: %+v; want %+v", offline, sealed)
	}
}

// A tool's table for a platform is decided by the manifest as its entry is:
// allow shows it. A name the table gives the tool there is the project's, and
// so is the entry's name the table takes away: where the host's file has no
// program for it, it is a command not found, never the next one on PATH.
func TestAllowShowsWhatAPlatformsTableSaysAndItsNamesAreTheProjects(t *testing.T) {
	t.Parallel()

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	rigged := newRig(t)

	file := "hail-" + host.OS() + "-" + host.Arch() + tooltest.Exe()
	source := rigged.publisher.URL + "/greet/{version}/hail-{os}-{arch}{exe}"

	rigged.publisher.Set("/greet/v1.0.0/"+file, greeting(t))
	rigged.write(rigged.manifestText() + `
[tools.greet.platform."` + host.String() + `"]
source = "` + source + `"
provides = { hail = "hail-{os}-{arch}{exe}" }
`)
	rigged.must("lock")

	hermetic := installed(t)
	links := filepath.Join(rigged.home, "bin")

	elsewhere := outside(t)
	tooltest.Write(t, filepath.Join(elsewhere, "greet"+tooltest.Exe()),
		tooltest.Program(t, "#!/bin/sh\necho elsewhere\n"))

	caller := rigged.environ("TOKEN=secret", "PATH="+links+string(os.PathListSeparator)+elsewhere+basePath())
	asked := append([]string{asHermetic + "=1"}, caller...)

	allowed := run(t, rigged.project, asked, hermetic, "allow")
	if allowed.status != 0 {
		t.Fatalf("allow: %+v", allowed)
	}

	for _, shown := range []string{
		"    from " + rigged.publisher.URL + "/greet/{version}/greet-{os}-{arch}{exe}\n",
		"    runs as greet\n",
		"    on " + host.String() + ", from " + source + "\n",
		"    on " + host.String() + ", runs as hail\n",
	} {
		if !strings.Contains(allowed.stdout, shown) {
			t.Errorf("allow did not show %q:\n%s", shown, allowed.stdout)
		}
	}

	sealed := outcome{0, "MODE=plain WHERE=" + rigged.project + " GOFLAGS=unset TOKEN=secret SECRET=unset\n", ""}

	if typed := run(t, rigged.project, asked, filepath.Join(links, "hail"+tooltest.Exe())); typed != sealed {
		t.Errorf("the name the table gives, typed: %+v; want %+v", typed, sealed)
	}

	missing := outcome{cli.ExitNotFound, "", "hermetic: command not found: greet\n"}

	if typed := run(t, rigged.project, asked, filepath.Join(links, "greet"+tooltest.Exe())); typed != missing {
		t.Errorf("the name the table takes away, typed: %+v; want %+v", typed, missing)
	}
}

// An approval is one project's. Two projects of one repository are allowed
// each on its own, and what is allowed or forgotten of one changes nothing of
// the other.
func TestTwoProjectsOfARepositoryAreAllowedEachOnItsOwn(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	// The rig's project is the top of a repository, and a second project of
	// that repository decides something else.
	second := filepath.Join(rigged.project, "docs")

	if err := errors.Join(
		os.Mkdir(filepath.Join(rigged.project, ".git"), 0o755),
		os.MkdirAll(filepath.Join(second, manifest.Directory), 0o755),
		os.WriteFile(
			filepath.Join(second, manifest.Directory, manifest.File),
			[]byte(strings.Replace(rigged.manifestText(), `MODE = "plain"`, `MODE = "docs"`, 1)),
			0o644,
		),
	); err != nil {
		t.Fatal(err)
	}

	hermetic := installed(t)
	links := filepath.Join(rigged.home, "bin")
	typed := filepath.Join(links, "greet"+tooltest.Exe())

	elsewhere := outside(t)
	tooltest.Write(t, filepath.Join(elsewhere, "greet"+tooltest.Exe()),
		tooltest.Program(t, "#!/bin/sh\necho elsewhere\n"))

	caller := rigged.environ("PATH=" + links + string(os.PathListSeparator) + elsewhere + basePath())
	asked := append([]string{asHermetic + "=1"}, caller...)

	inSecond := rigged
	inSecond.project = second

	rigged.must("lock")
	inSecond.must("lock")

	for _, dir := range []string{rigged.project, second} {
		if ran := run(t, dir, asked, hermetic, "allow"); ran.status != 0 {
			t.Fatalf("allow in %s: %+v", dir, ran)
		}
	}

	sealed := func(mode, where string) outcome {
		return outcome{0, "MODE=" + mode + " WHERE=" + where + " GOFLAGS=unset TOKEN=unset SECRET=unset\n", ""}
	}

	if first := run(t, rigged.project, asked, typed); first != sealed("plain", rigged.project) {
		t.Errorf("the name in the first project, the second allowed after it: %+v", first)
	}

	if other := run(t, second, asked, typed); other != sealed("docs", second) {
		t.Errorf("the name in the second project: %+v", other)
	}

	if taken := run(t, second, asked, hermetic, "disallow"); taken.status != 0 {
		t.Fatalf("disallow in the second project: %+v", taken)
	}

	if first := run(t, rigged.project, asked, typed); first != sealed("plain", rigged.project) {
		t.Errorf("the name in the first project, the second disallowed: %+v", first)
	}

	gone := run(t, second, asked, typed)
	if gone.status != 0 || gone.stdout != "elsewhere\n" || !strings.Contains(gone.stderr, "nobody allowed it yet") {
		t.Errorf("the name in the second project, once disallowed: %+v", gone)
	}
}

func TestANameIsLinkedBeforeTheProjectIsAllowed(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	links := filepath.Join(rigged.home, "bin")
	typed := filepath.Join(links, "greet"+tooltest.Exe())

	elsewhere := outside(t)
	tooltest.Write(t, filepath.Join(elsewhere, "greet"+tooltest.Exe()),
		tooltest.Program(t, "#!/bin/sh\necho elsewhere\n"))

	path := "PATH=" + links + string(os.PathListSeparator) + elsewhere + basePath()
	caller := rigged.environ(path)
	asked := append([]string{asHermetic + "=1"}, caller...)

	if _, err := os.Lstat(typed); err == nil {
		t.Fatal("the name is linked before any command worked on the project")
	}

	// A command that works on the project links its names: nobody allowed
	// anything yet.
	rigged.must("lock")

	if _, err := os.Lstat(typed); err != nil {
		t.Fatalf("lock did not link the name: %v", err)
	}

	// The link grants nothing: the name is what comes next, and hermetic says
	// why, where before it had no part in the call.
	stood := run(t, rigged.project, asked, typed)
	if stood.status != 0 || stood.stdout != "elsewhere\n" || !strings.Contains(stood.stderr, "nobody allowed it yet") {
		t.Errorf("the name, linked and not allowed: %+v", stood)
	}

	if again := run(t, rigged.project, caller, typed); again != stood {
		t.Errorf("the name, typed again: %+v; want the same said again: %+v", again, stood)
	}

	rigged.must("allow")

	if sealed := run(
		t,
		rigged.project,
		asked,
		typed,
	); sealed.status != 0 ||
		!strings.HasPrefix(sealed.stdout, "MODE=plain") {
		t.Errorf("the name, once allowed: %+v", sealed)
	}
}

func TestAllowKeepsTheApprovalWhenItCannotLink(t *testing.T) {
	t.Parallel()

	rigged := newRig(t)

	// A hermetic installed alone, with no launcher beside it.
	alone := itself(t, t.TempDir())

	refused := run(t, rigged.project, append([]string{asHermetic + "=1"}, rigged.environ()...), alone, "allow")
	if refused.status != cli.ExitFailure || !strings.Contains(refused.stderr, "install the launcher") {
		t.Errorf("allow with no launcher to install: %+v", refused)
	}

	if !strings.Contains(refused.stdout, "allowed: "+rigged.project) {
		t.Errorf("allow did not say it allowed:\n%s", refused.stdout)
	}

	approvals, err := filepath.Glob(filepath.Join(rigged.home, "projects", "*", "approvals", "*.json"))
	if err != nil || len(approvals) != 1 {
		t.Errorf("approvals kept: %v, %v; want one", approvals, err)
	}
}

// A tool that says it runs unsealed runs, by its typed name, in its caller's
// own environment with the manifest's variables on top, once the project is
// allowed to decide that. Under exec it is sealed like any other, and taking
// the word back is another decision to allow, with nothing to lock again.
func TestAToolThatSaysSoRunsUnsealedWhenTyped(t *testing.T) {
	t.Parallel()

	const (
		version = `version = "v1.0.0"`
		why     = "a test's tool, which serves whoever types it"
	)

	rigged := newRig(t)
	rigged.manifest(version + "\n" + `unsealed = "` + why + `"`)
	rigged.must("lock")

	links := filepath.Join(rigged.home, "bin")
	typed := filepath.Join(links, "greet"+tooltest.Exe())

	elsewhere := t.TempDir()
	tooltest.Write(
		t,
		filepath.Join(elsewhere, "greet"+tooltest.Exe()),
		tooltest.Program(t, "#!/bin/sh\necho elsewhere\n"),
	)

	path := "PATH=" + links + string(os.PathListSeparator) + elsewhere + basePath()
	caller := rigged.environ("TOKEN=secret", "SECRET=kept", "GOFLAGS=-mod=mod", "MODE=the caller's", path)
	asked := append([]string{asHermetic + "=1"}, caller...)

	if allowed := rigged.must("allow"); !strings.Contains(
		allowed,
		"runs in your own environment when typed, not sealed: "+why,
	) {
		t.Errorf("allow did not say the tool runs unsealed:\n%s", allowed)
	}

	if shown := rigged.must("show", "greet"); !strings.Contains(shown, "unsealed\t"+why) {
		t.Errorf("show did not say the tool runs unsealed:\n%s", shown)
	}

	open := outcome{0, "MODE=plain WHERE=" + rigged.project + " GOFLAGS=-mod=mod TOKEN=secret SECRET=kept\n", ""}

	// The first call has nothing to replay, and asks hermetic.
	if first := run(t, rigged.project, asked, typed); first != open {
		t.Errorf("the name, typed first: %+v; want %+v", first, open)
	}

	// The next has: with nothing to make this binary be hermetic, a call that
	// reached it would run the tests instead.
	if next := run(t, rigged.project, caller, typed); next != open {
		t.Errorf("the name, typed again: %+v; want %+v", next, open)
	}

	sealed := outcome{0, "MODE=plain WHERE=" + rigged.project + " GOFLAGS=unset TOKEN=secret SECRET=unset\n", ""}

	if under := rigged.child(caller, "exec", "--", "greet"); under != sealed {
		t.Errorf("the name, under exec: %+v; want %+v", under, sealed)
	}

	// Sealed again is another decision, and the same lock.
	rigged.manifest(version)
	rigged.must("install")

	back := run(t, rigged.project, asked, typed)
	if back.status != 0 || back.stdout != "elsewhere\n" || !strings.Contains(back.stderr, "hermetic allow") {
		t.Errorf("the name, once the manifest seals the tool again: %+v", back)
	}

	rigged.must("allow")

	if again := run(t, rigged.project, asked, typed); again != sealed {
		t.Errorf("the name, sealed again and allowed: %+v; want %+v", again, sealed)
	}
}

// The word is the tool's that runs: a name another tool of the manifest
// provides too, for another platform or under an entry that overrides its
// include, is not unsealed by that other tool's word.
func TestANameIsUnsealedByTheWordOfTheToolThatRunsItAlone(t *testing.T) {
	t.Parallel()

	host, err := platform.Host()
	if err != nil {
		t.Fatal(err)
	}

	other := "linux/arm64"
	if host.String() == other {
		other = "linux/amd64"
	}

	// A tool that provides greet too, in a file that is every platform's, and
	// says it runs unsealed.
	hail := func(more string) string {
		file := elsewhereScript

		return `
[tools.hail]
source = "{publisher}/greet/{version}/` + file + `"
version = "v1.0.0"
unpack = "none"
provides = { greet = "` + file + `" }
opt-out.authenticity = "a test's tool, signed by nobody"
unsealed = "it serves whoever types it"
` + more
	}

	for title, written := range map[string]func(rig){
		"a tool for another platform alone": func(rigged rig) {
			rigged.manifest(`version = "v1.0.0"` + "\n" + `exclude = { "` + other + `" = "no build" }`)

			own := strings.Replace(rigged.manifestText(), `platforms = ["`, `platforms = ["`+other+`", "`, 1)
			rigged.write(own + strings.ReplaceAll(
				hail(`exclude = { "`+host.String()+`" = "another platform's" }`+"\n"), "{publisher}", rigged.publisher.URL,
			))
		},
		"a tool of an include the project's own overrides": func(rigged rig) {
			rigged.manifest(`version = "v1.0.0"` + "\n" + `overrides = "shared/tools.toml"`)

			own := rigged.manifestText()
			header, _, _ := strings.Cut(own, "path = [")

			shared := filepath.Join(rigged.project, "shared", "tools.toml")
			if err := errors.Join(
				os.MkdirAll(filepath.Dir(shared), 0o755),
				os.WriteFile(shared, []byte(header+strings.ReplaceAll(hail(""), "{publisher}", rigged.publisher.URL)), 0o644),
			); err != nil {
				t.Fatal(err)
			}

			rigged.write(strings.Replace(own, "\n[tools.greet]", "\n[[include]]\npath = \"shared/tools.toml\"\n\n[tools.greet]", 1))
		},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			rigged := newRig(t)
			rigged.publisher.Set("/greet/v1.0.0/"+elsewhereScript, []byte("#!/bin/sh\necho elsewhere\n"))
			written(rigged)
			rigged.must("lock")
			rigged.must("allow")

			caller := rigged.environ("TOKEN=secret", "SECRET=kept", "GOFLAGS=-mod=mod")
			sealed := outcome{
				0,
				"MODE=plain WHERE=" + rigged.project + " GOFLAGS=unset TOKEN=secret SECRET=unset\n",
				"",
			}

			// Each call writes what a launcher replays anew: were the word taken
			// from whichever tool provides the name, some of these would differ.
			for range 16 {
				if typed := rigged.child(caller, "launch", "greet", "--"); typed != sealed {
					t.Fatalf("the name, typed: %+v; want %+v", typed, sealed)
				}
			}
		})
	}
}

// What allow shows is what is approved, one line a decision. A manifest whose
// text would make up a line of it is shown in no part, and approved by nobody.
func TestAllowRefusesAManifestWhoseTextMakesUpALine(t *testing.T) {
	t.Parallel()

	for title, forged := range map[string][2]string{
		"in a tool's reason": {
			`"a test's tool, signed by nobody"`, `"none\n    vouched for by its publisher"`,
		},
		"in a variable's value": {`MODE = "plain"`, `MODE = "plain\nadds to PATH /elsewhere"`},
		// Refused by the reader before the text is looked at, with the key
		// in what it says.
		"in a key hermetic does not read": {
			"schema = 1\n", "schema = 1\n\"x\\nallowed: /elsewhere, for every working tree of somebody\" = 1\n",
		},
		"in a key that moves a terminal": {"schema = 1\n", "schema = 1\n\"x\\u001B[2K\\u001B[1A\" = 1\n"},
	} {
		t.Run(title, func(t *testing.T) {
			t.Parallel()

			rigged := newRig(t)

			written := rigged.manifestText()
			if !strings.Contains(written, forged[0]) {
				t.Fatalf("the rig's manifest has no %s", forged[0])
			}

			rigged.write(strings.Replace(written, forged[0], forged[1], 1))

			refused := rigged.hermetic(rigged.environ(), "allow")
			if refused.status != cli.ExitFailure || refused.stdout != "" ||
				!strings.HasPrefix(refused.stderr, "error: ") || !strings.Contains(refused.stderr, "invalid manifest") {
				t.Errorf("allow: %+v; want the manifest refused, with nothing shown", refused)
			}

			// One line, and nothing in it that a terminal obeys.
			if said := strings.TrimSuffix(refused.stderr, "\n"); strings.ContainsFunc(said, func(char rune) bool {
				return !unicode.IsGraphic(char)
			}) {
				t.Errorf("allow wrote a character that draws nothing: %q", refused.stderr)
			}

			approvals, err := filepath.Glob(filepath.Join(rigged.home, "projects", "*", "approvals", "*.json"))
			if err != nil || len(approvals) != 0 {
				t.Errorf("approvals kept: %v, %v; want none", approvals, err)
			}
		})
	}
}
