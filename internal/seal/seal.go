// Package seal builds the environment of a command run through hermetic.
//
// The environment is built, never inherited: a variable of the caller reaches the
// command only when a rule names it. [Environment] is a pure function of its
// arguments, so that what a command will see can be shown without running it, and
// it imports the standard library only, since the launcher behind every typed
// name runs it.
package seal

import (
	"maps"
	"slices"
	"sort"
	"strings"
)

// Layer is the rule that let a variable into a sealed environment.
type Layer string

const (
	// LayerOS is what a process needs on its operating system: a built-in list.
	LayerOS Layer = "os"
	// LayerHost is a variable of the caller that the host configuration passes
	// to every project.
	LayerHost Layer = "host (pass-env)"
	// LayerActions is a variable GitHub Actions sets for every step of a job,
	// passed when the caller is one.
	LayerActions Layer = "profile (GitHub Actions)"
	// LayerPass is a variable of the caller that the project's manifest asks for
	// by name.
	LayerPass Layer = "project (pass-env)"
	// LayerEnv is a variable the project's manifest sets.
	LayerEnv Layer = "project (env)"
	// LayerHermetic is what hermetic sets itself: PATH, and the variables that
	// let a command call hermetic for the same root and project.
	LayerHermetic Layer = "hermetic"
)

// FromCaller reports whether a variable of the layer holds a value taken from the
// caller's environment, which may be a secret, and not one a committed file or
// hermetic wrote.
func (l Layer) FromCaller() bool {
	return l == LayerOS || l == LayerHost || l == LayerActions || l == LayerPass
}

// Names of the variables hermetic sets itself. A rule of another layer for one of
// them has no effect.
const (
	pathVariable    = "PATH"
	homeVariable    = "HERMETIC_HOME"
	projectVariable = "HERMETIC_PROJECT"
	offlineVariable = "HERMETIC_OFFLINE"
)

const windows = "windows"

// Rules is everything that decides a sealed environment, besides the caller's own.
type Rules struct {
	// Tools is the directory holding the project's tools, first on PATH.
	Tools string
	// Path is the directories the project adds to PATH, after its tools.
	Path []string
	// Host names the caller's variables the host configuration passes; a name
	// ending in "*" stands for every name that starts with what precedes it.
	Host []string
	// Pass names the caller's variables the project asks for.
	Pass []string
	// Set is the variables the project sets, with their values.
	Set map[string]string
	// Home is hermetic's root when it is one directory, and empty otherwise;
	// Project is the project's directory, and empty for the root's global
	// manifest, which is no project. A command that calls hermetic gets the
	// same ones.
	Home, Project string
	// Offline is whether hermetic runs offline, which such a command inherits.
	Offline bool
}

// Variable is one variable of a sealed environment, and the layer it came from.
type Variable struct {
	Name, Value string
	Layer       Layer
}

// Environment is the sealed environment for rules, given the caller's environment
// in the form of [os.Environ] and the operating system as Go names it. The result
// is sorted by name and holds each name once. Later layers win: [LayerOS], then
// [LayerHost], then [LayerActions], then [LayerPass], then [LayerEnv], then
// [LayerHermetic].
func Environment(rules Rules, caller []string, goos string) []Variable {
	sealed := building{variables: map[string]Variable{}, same: sameName(goos)}

	sealed.pass(caller, osVariables(goos), LayerOS)
	sealed.pass(caller, rules.Host, LayerHost)

	if inActions(caller) {
		sealed.pass(caller, actionsVariables(), LayerActions)
	}

	sealed.pass(caller, rules.Pass, LayerPass)

	for name, value := range rules.Set {
		sealed.put(name, value, LayerEnv)
	}

	sealed.put(pathVariable, path(rules.Tools, rules.Path, goos), LayerHermetic)

	if rules.Home != "" {
		sealed.put(homeVariable, rules.Home, LayerHermetic)
	}

	// With no project to name, the variable is not an earlier layer's to set.
	sealed.drop(projectVariable)

	if rules.Project != "" {
		sealed.put(projectVariable, rules.Project, LayerHermetic)
	}

	if rules.Offline {
		sealed.put(offlineVariable, "1", LayerHermetic)
	}

	variables := make([]Variable, 0, len(sealed.variables))
	for _, variable := range sealed.variables {
		variables = append(variables, variable)
	}

	sort.Slice(variables, func(i, j int) bool { return variables[i].Name < variables[j].Name })

	return variables
}

// Dropped is the names of the caller's variables a sealed environment does not
// hold, sorted, each once: what a caller unsets to make its own environment
// that one.
func Dropped(sealed []Variable, caller []string, goos string) []string {
	same := sameName(goos)

	var dropped []string

	for _, entry := range caller {
		name, _, found := strings.Cut(entry, "=")
		if !found || name == "" {
			continue
		}

		if !slices.ContainsFunc(sealed, func(kept Variable) bool { return same(kept.Name, name) }) {
			dropped = append(dropped, name)
		}
	}

	slices.Sort(dropped)

	return slices.Compact(dropped)
}

// Unsealed is the caller's environment, in the form of [os.Environ], with the
// variables the rules set on top: what a tool that serves its caller, and not a
// build, runs in. Nothing else of the rules applies: every variable of the
// caller's stays, PATH among them.
func Unsealed(rules Rules, caller []string, goos string) []string {
	same := sameName(goos)
	set := slices.Sorted(maps.Keys(rules.Set))
	// Room for the caller's alone, and append finds the rest: a sum of two
	// lengths as a size is what code scanning reports as one that may overflow.
	unsealed := make([]string, 0, len(caller))

	for _, entry := range caller {
		name, _, _ := strings.Cut(entry, "=")

		if !slices.ContainsFunc(set, func(each string) bool { return same(each, name) }) {
			unsealed = append(unsealed, entry)
		}
	}

	for _, name := range set {
		unsealed = append(unsealed, name+"="+rules.Set[name])
	}

	return unsealed
}

// building is a sealed environment while its layers are applied.
type building struct {
	variables map[string]Variable
	same      func(a, b string) bool
}

// put sets a variable, replacing one an earlier layer set under the same name.
func (b building) put(name, value string, layer Layer) {
	b.drop(name)

	b.variables[name] = Variable{Name: name, Value: value, Layer: layer}
}

// drop removes a variable, whatever layer set it.
func (b building) drop(name string) {
	for existing := range b.variables {
		if b.same(existing, name) {
			delete(b.variables, existing)
		}
	}
}

// pass lets in the caller's variables that one of patterns names.
func (b building) pass(caller, patterns []string, layer Layer) {
	for _, entry := range caller {
		name, value, found := strings.Cut(entry, "=")
		if !found || name == "" {
			continue
		}

		if matches(patterns, name, b.same) {
			b.put(name, value, layer)
		}
	}
}

// Strings is variables in the form of [os.Environ].
func Strings(variables []Variable) []string {
	environ := make([]string, len(variables))
	for i, variable := range variables {
		environ[i] = variable.Name + "=" + variable.Value
	}

	return environ
}

// path is the sealed PATH: the project's tools, then the directories it adds.
// No directory of the operating system is on it: a program of the host the
// project runs is one it names, which is then among its tools.
func path(tools string, added []string, goos string) string {
	separator := ":"
	if goos == windows {
		separator = ";"
	}

	return strings.Join(append([]string{tools}, added...), separator)
}

// osVariables is the caller's variables a process needs whatever it is. A name
// ending in "*" stands for every name that starts with what precedes it.
func osVariables(goos string) []string {
	common := []string{
		"LANG", "LC_*", "TZ", "TERM",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY",
		"http_proxy", "https_proxy", "no_proxy", "all_proxy",
	}

	if goos == windows {
		return append(common,
			"SYSTEMROOT", "SYSTEMDRIVE", "WINDIR", "COMSPEC", "PATHEXT",
			"TEMP", "TMP", "USERPROFILE", "USERNAME", "HOMEDRIVE", "HOMEPATH",
			"APPDATA", "LOCALAPPDATA", "PROGRAMDATA",
		)
	}

	// The XDG base directories are where a program's files are on this system,
	// hermetic's own among them.
	return append(common,
		"HOME", "USER", "LOGNAME",
		"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR",
	)
}

// inActions reports whether the caller is a step of a GitHub Actions job, as
// GitHub says it is told.
func inActions(caller []string) bool {
	return slices.Contains(caller, "GITHUB_ACTIONS=true")
}

// actionsVariables is the variables GitHub Actions sets by default for every
// step: what the job is, never a credential. A token reaches a command only by
// the project's own pass-env.
func actionsVariables() []string {
	return []string{
		"CI",
		"GITHUB_ACTION", "GITHUB_ACTIONS", "GITHUB_ACTION_PATH", "GITHUB_ACTION_REPOSITORY",
		"GITHUB_ACTOR", "GITHUB_ACTOR_ID", "GITHUB_API_URL", "GITHUB_ARTIFACTS", "GITHUB_ARTIFACTS_LIST",
		"GITHUB_BASE_REF", "GITHUB_ENV", "GITHUB_EVENT_NAME", "GITHUB_EVENT_PATH", "GITHUB_GRAPHQL_URL",
		"GITHUB_HEAD_REF", "GITHUB_JOB", "GITHUB_OUTPUT", "GITHUB_PATH",
		"GITHUB_REF", "GITHUB_REF_NAME", "GITHUB_REF_PROTECTED", "GITHUB_REF_TYPE",
		"GITHUB_REPOSITORY", "GITHUB_REPOSITORY_ID", "GITHUB_REPOSITORY_OWNER", "GITHUB_REPOSITORY_OWNER_ID",
		"GITHUB_RETENTION_DAYS", "GITHUB_RUN_ATTEMPT", "GITHUB_RUN_ID", "GITHUB_RUN_NUMBER",
		"GITHUB_SERVER_URL", "GITHUB_SHA", "GITHUB_STEP_SUMMARY", "GITHUB_TRIGGERING_ACTOR",
		"GITHUB_WORKFLOW", "GITHUB_WORKFLOW_REF", "GITHUB_WORKFLOW_SHA", "GITHUB_WORKSPACE",
		"RUNNER_ARCH", "RUNNER_DEBUG", "RUNNER_ENVIRONMENT", "RUNNER_NAME", "RUNNER_OS", "RUNNER_TEMP",
		"RUNNER_TOOL_CACHE",
	}
}

// matches reports whether one of patterns names name.
func matches(patterns []string, name string, same func(a, b string) bool) bool {
	for _, pattern := range patterns {
		if stem, wild := strings.CutSuffix(pattern, "*"); wild {
			if len(name) >= len(stem) && same(name[:len(stem)], stem) {
				return true
			}
		} else if same(name, pattern) {
			return true
		}
	}

	return false
}

// sameName compares variable names as the operating system does: Windows ignores
// their case.
func sameName(goos string) func(a, b string) bool {
	if goos == windows {
		return strings.EqualFold
	}

	return func(a, b string) bool { return a == b }
}
