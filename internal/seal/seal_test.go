package seal_test

import (
	"slices"
	"testing"

	"github.com/forkcloser/hermetic/internal/seal"
)

// find returns the variable called name, and whether there is one.
func find(variables []seal.Variable, name string) (seal.Variable, bool) {
	for _, variable := range variables {
		if variable.Name == name {
			return variable, true
		}
	}

	return seal.Variable{}, false
}

func rules() seal.Rules {
	return seal.Rules{
		Tools:   "/root/tools",
		Pass:    []string{"GITHUB_TOKEN"},
		Set:     map[string]string{"TMPDIR": "/project/.build/tmp"},
		Home:    "/root",
		Project: "/project",
	}
}

func TestOnlyNamedVariablesPass(t *testing.T) {
	t.Parallel()

	caller := []string{
		"HOME=/home/me",
		"USER=me",
		"LANG=en_US.UTF-8",
		"LC_ALL=C",
		"LC=not LC_: no underscore",
		"TERM=xterm",
		"https_proxy=http://proxy:3128",
		"GITHUB_TOKEN=secret",
		"GH_TOKEN=another",
		"GOFLAGS=-mod=mod",
		"NODE_OPTIONS=--require=./hook.js",
		"LD_PRELOAD=/tmp/evil.so",
		"PATH=/opt/homebrew/bin:/usr/bin",
		"TMPDIR=/var/folders/x",
		"SSH_AUTH_SOCK=/tmp/agent",
		"=odd",
		"NOVALUE",
	}

	sealed := seal.Environment(rules(), caller, "linux")

	want := []seal.Variable{
		{"HERMETIC_HOME", "/root", seal.LayerHermetic},
		{"HERMETIC_PROJECT", "/project", seal.LayerHermetic},
		{"GITHUB_TOKEN", "secret", seal.LayerPass},
		{"HOME", "/home/me", seal.LayerOS},
		{"LANG", "en_US.UTF-8", seal.LayerOS},
		{"LC_ALL", "C", seal.LayerOS},
		{"PATH", "/root/tools", seal.LayerHermetic},
		{"TERM", "xterm", seal.LayerOS},
		{"TMPDIR", "/project/.build/tmp", seal.LayerEnv},
		{"USER", "me", seal.LayerOS},
		{"https_proxy", "http://proxy:3128", seal.LayerOS},
	}

	slices.SortFunc(want, func(a, b seal.Variable) int {
		switch {
		case a.Name < b.Name:
			return -1
		case a.Name > b.Name:
			return 1
		default:
			return 0
		}
	})

	if !slices.Equal(sealed, want) {
		t.Errorf("sealed environment:\n got %v\nwant %v", sealed, want)
	}
}

func TestLaterLayersWin(t *testing.T) {
	t.Parallel()

	layered := rules()
	layered.Pass = []string{"HOME", "TMPDIR", "PATH", "HERMETIC_HOME"}
	layered.Set = map[string]string{"TMPDIR": "/set", "PATH": "/project/bin", "HERMETIC_PROJECT": "/elsewhere"}

	sealed := seal.Environment(layered, []string{
		"HOME=/home/me", "TMPDIR=/caller", "PATH=/caller/bin", "HERMETIC_HOME=/caller/root",
	}, "linux")

	for name, want := range map[string]seal.Variable{
		"HOME":             {"HOME", "/home/me", seal.LayerPass},
		"TMPDIR":           {"TMPDIR", "/set", seal.LayerEnv},
		"PATH":             {"PATH", "/root/tools", seal.LayerHermetic},
		"HERMETIC_HOME":    {"HERMETIC_HOME", "/root", seal.LayerHermetic},
		"HERMETIC_PROJECT": {"HERMETIC_PROJECT", "/project", seal.LayerHermetic},
	} {
		if got, _ := find(sealed, name); got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
}

// Rules that name no project, the global manifest's, leave the variable that
// names one out, whatever an earlier layer says of it.
func TestRulesWithNoProjectNameNone(t *testing.T) {
	t.Parallel()

	global := rules()
	global.Project = ""
	global.Host = []string{"HERMETIC_*"}
	global.Pass = []string{"HERMETIC_PROJECT"}
	global.Set = map[string]string{"HERMETIC_PROJECT": "/elsewhere"}

	sealed := seal.Environment(global, []string{"HERMETIC_PROJECT=/caller"}, "linux")

	if got, found := find(sealed, "HERMETIC_PROJECT"); found {
		t.Errorf("HERMETIC_PROJECT = %v; want it not set", got)
	}
}

// A tool that runs unsealed gets its caller's environment, whole, with what
// the rules set on top: each name once, as the system compares names.
func TestUnsealedIsTheCallersEnvironmentWithWhatIsSetOnTop(t *testing.T) {
	t.Parallel()

	open := rules()
	open.Set = map[string]string{"MODE": "plain", "ADDED": "yes"}

	caller := []string{"HOME=/home/me", "MODE=callers", "PATH=/caller/bin", "HERMETIC_PROJECT=/caller", "SECRET=kept"}

	want := []string{
		"HOME=/home/me", "PATH=/caller/bin", "HERMETIC_PROJECT=/caller", "SECRET=kept", "ADDED=yes", "MODE=plain",
	}
	if got := seal.Unsealed(open, caller, "linux"); !slices.Equal(got, want) {
		t.Errorf("Unsealed = %v, want %v", got, want)
	}

	// Windows takes two names that differ by case for one.
	want = []string{"=C:=C:\\work", "Path=C:\\caller", "ADDED=yes", "MODE=plain"}
	if got := seal.Unsealed(
		open,
		[]string{"=C:=C:\\work", "Mode=callers", "Path=C:\\caller"},
		"windows",
	); !slices.Equal(
		got,
		want,
	) {
		t.Errorf("Unsealed on Windows = %v, want %v", got, want)
	}

	if got := seal.Unsealed(open, []string{"Mode=callers"}, "linux"); !slices.Contains(got, "Mode=callers") {
		t.Errorf("Unsealed on Linux = %v; want Mode kept, which is another name than MODE there", got)
	}
}

// What a caller unsets to make its environment the sealed one is every
// variable of its own the sealed one does not hold, by the system's rule for
// names.
func TestDroppedIsWhatTheSealedEnvironmentDoesNotHold(t *testing.T) {
	t.Parallel()

	sealed := []seal.Variable{{Name: "PATH"}, {Name: "HOME"}, {Name: "MODE"}}
	caller := []string{"Path=/bin", "HOME=/home/me", "SECRET=x", "GOFLAGS=y", "SECRET=again", "=C:=C:\\work", "noise"}

	if got, want := seal.Dropped(
		sealed,
		caller,
		"linux",
	), []string{
		"GOFLAGS",
		"Path",
		"SECRET",
	}; !slices.Equal(
		got,
		want,
	) {
		t.Errorf("Dropped on Linux = %v, want %v", got, want)
	}

	if got, want := seal.Dropped(sealed, caller, "windows"), []string{"GOFLAGS", "SECRET"}; !slices.Equal(got, want) {
		t.Errorf("Dropped on Windows = %v, want %v", got, want)
	}
}

func TestOffline(t *testing.T) {
	t.Parallel()

	if _, found := find(seal.Environment(rules(), []string{"HERMETIC_OFFLINE=1"}, "linux"), "HERMETIC_OFFLINE"); found {
		t.Error("the caller's HERMETIC_OFFLINE passed without the rule")
	}

	offline := rules()
	offline.Offline = true

	if got, _ := find(
		seal.Environment(offline, nil, "linux"),
		"HERMETIC_OFFLINE",
	); got.Value != "1" ||
		got.Layer != seal.LayerHermetic {
		t.Errorf("HERMETIC_OFFLINE = %v", got)
	}
}

func TestWindows(t *testing.T) {
	t.Parallel()

	windows := rules()
	windows.Tools = `C:\root\tools`
	windows.Pass = []string{"github_token"}

	sealed := seal.Environment(windows, []string{
		`SystemRoot=C:\Windows`,
		`Path=C:\Program Files\Git\bin`,
		`UserProfile=C:\Users\me`,
		"GITHUB_TOKEN=secret",
		`GOFLAGS=-mod=mod`,
		`=C:=C:\src`,
	}, "windows")

	for name, want := range map[string]seal.Variable{
		"SystemRoot":   {"SystemRoot", `C:\Windows`, seal.LayerOS},
		"UserProfile":  {"UserProfile", `C:\Users\me`, seal.LayerOS},
		"GITHUB_TOKEN": {"GITHUB_TOKEN", "secret", seal.LayerPass},
		"PATH":         {"PATH", `C:\root\tools`, seal.LayerHermetic},
	} {
		if got, _ := find(sealed, name); got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}

	for _, absent := range []string{"Path", "GOFLAGS", "=C:", ""} {
		if got, found := find(sealed, absent); found {
			t.Errorf("%q passed: %v", absent, got)
		}
	}
}

func TestWindowsWithoutASystemDirectory(t *testing.T) {
	t.Parallel()

	got, _ := find(seal.Environment(rules(), nil, "windows"), "PATH")
	if got.Value != "/root/tools" {
		t.Errorf("PATH = %q, want the tools alone", got.Value)
	}
}

func TestARootThatIsNotOneDirectoryIsFoundByThePlatformsVariables(t *testing.T) {
	t.Parallel()

	unnamed := rules()
	unnamed.Home = ""

	caller := []string{"HOME=/home/me", "XDG_STATE_HOME=/state", "HERMETIC_HOME=/caller/root"}
	sealed := seal.Environment(unnamed, caller, "linux")

	if got, found := find(sealed, "HERMETIC_HOME"); found {
		t.Errorf("HERMETIC_HOME = %q, want it absent", got.Value)
	}

	if got, _ := find(sealed, "XDG_STATE_HOME"); got.Value != "/state" || got.Layer != seal.LayerOS {
		t.Errorf("XDG_STATE_HOME = %+v, want /state from the os layer", got)
	}
}

func TestStrings(t *testing.T) {
	t.Parallel()

	environ := seal.Strings(seal.Environment(rules(), []string{"HOME=/home/me"}, "linux"))

	want := []string{
		"HERMETIC_HOME=/root",
		"HERMETIC_PROJECT=/project",
		"HOME=/home/me",
		"PATH=/root/tools",
		"TMPDIR=/project/.build/tmp",
	}

	if !slices.Equal(environ, want) {
		t.Errorf("Strings:\n got %q\nwant %q", environ, want)
	}
}

func TestThePathIsTheProjectsToolsAndItsDirectories(t *testing.T) {
	t.Parallel()

	added := rules()
	added.Path = []string{"/project/.build/bin", "/project/scripts"}

	// Nothing of the host is on it, whatever the caller's holds.
	path, _ := find(seal.Environment(added, []string{"PATH=/opt/elsewhere:/usr/bin"}, "linux"), "PATH")
	if want := "/root/tools:/project/.build/bin:/project/scripts"; path.Value != want {
		t.Errorf("PATH = %q, want %q", path.Value, want)
	}

	path, _ = find(seal.Environment(added, []string{`SystemRoot=C:\Windows`}, "windows"), "PATH")
	if want := "/root/tools;/project/.build/bin;/project/scripts"; path.Value != want {
		t.Errorf("PATH on Windows = %q, want %q", path.Value, want)
	}
}

func TestTheHostPassesWhatItNamesToEveryProject(t *testing.T) {
	t.Parallel()

	with := rules()
	with.Host = []string{"SSH_AUTH_SOCK", "AWS_*", "GITHUB_TOKEN"}

	sealed := seal.Environment(with, []string{
		"SSH_AUTH_SOCK=/tmp/agent", "AWS_PROFILE=dev", "AWS=not AWS_", "GITHUB_TOKEN=secret", "GOFLAGS=-mod=mod",
	}, "linux")

	for name, layer := range map[string]seal.Layer{
		"SSH_AUTH_SOCK": seal.LayerHost,
		"AWS_PROFILE":   seal.LayerHost,
		// The project asks for it as well, and the later layer names it.
		"GITHUB_TOKEN": seal.LayerPass,
	} {
		if found, passed := find(sealed, name); !passed || found.Layer != layer || !found.Layer.FromCaller() {
			t.Errorf("%s: %+v, passed %v; want it from %s", name, found, passed, layer)
		}
	}

	for _, name := range []string{"AWS", "GOFLAGS"} {
		if _, passed := find(sealed, name); passed {
			t.Errorf("%s passed, and nothing names it", name)
		}
	}
}

func TestAStepOfGitHubActionsGetsWhatTheJobIs(t *testing.T) {
	t.Parallel()

	job := []string{
		"CI=true", "GITHUB_SHA=0123abcd", "GITHUB_OUTPUT=/runner/output", "RUNNER_TEMP=/runner/tmp",
		"ACTIONS_ID_TOKEN_REQUEST_TOKEN=a-secret", "ACTIONS_RUNTIME_TOKEN=another", "GH_TOKEN=a-third",
		"GITHUB_SECRET_OF_MINE=a-fourth",
	}

	without := rules()
	without.Pass = nil

	sealed := seal.Environment(without, append([]string{"GITHUB_ACTIONS=true", "GITHUB_TOKEN=secret"}, job...), "linux")

	for _, name := range []string{"CI", "GITHUB_ACTIONS", "GITHUB_SHA", "GITHUB_OUTPUT", "RUNNER_TEMP"} {
		if found, passed := find(
			sealed,
			name,
		); !passed || found.Layer != seal.LayerActions ||
			!found.Layer.FromCaller() {
			t.Errorf("%s: %+v, passed %v; want it from the profile", name, found, passed)
		}
	}

	// A credential is the project's to ask for, by name.
	for _, name := range []string{
		"GITHUB_TOKEN", "GH_TOKEN", "ACTIONS_ID_TOKEN_REQUEST_TOKEN", "ACTIONS_RUNTIME_TOKEN", "GITHUB_SECRET_OF_MINE",
	} {
		if _, passed := find(sealed, name); passed {
			t.Errorf("%s passed, and the profile holds no credential", name)
		}
	}

	// Elsewhere, the same names are nobody's.
	for _, caller := range [][]string{job, append([]string{"GITHUB_ACTIONS=false"}, job...)} {
		for _, variable := range seal.Environment(without, caller, "linux") {
			if variable.Layer == seal.LayerActions {
				t.Errorf("%s passed by the profile, outside GitHub Actions", variable.Name)
			}
		}
	}
}
