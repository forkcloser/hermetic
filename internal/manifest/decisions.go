package manifest

import (
	"maps"
	"slices"
	"strings"

	"github.com/forkcloser/hermetic/internal/digest"
)

// Decisions is the digest of everything the manifest decides for whoever types
// one of its names: each tool and artifact with where it comes from and who
// vouches for it, the variables set and asked for, the directories added to PATH, and
// the programs of the host run by name, and the hosts settled for less with. Versions are not part of it;
// [Manifest.Versions] has them. Neither are
// the platforms, the cooldown or the hermetic required, which change nothing a
// name runs.
//
// It is the digest of one line per decision, sorted, each a name, a tab, the
// value quoted as a Go string, and a newline.
func (m Manifest) Decisions() digest.Digest {
	lines := m.packageDecisions()

	for name, value := range m.Env {
		lines = append(lines, line("env."+name, value))
	}

	for _, name := range m.PassEnv {
		lines = append(lines, line("pass-env", name))
	}

	for system, programs := range m.System {
		for name, file := range programs {
			lines = append(lines, line("system."+system+"."+name, file))

			if m.Optional[system][name] {
				lines = append(lines, line("system."+system+"."+name, "optional"))
			}
		}
	}

	// The reason is not part of it, as a package's is not.
	for host, settled := range m.Hosts {
		lines = append(lines, line("opt-out."+settled.GivesUp, host))
	}

	for name, where := range m.Locations {
		lines = append(lines, line("locations."+name, where))
	}

	// The order of PATH is a decision: an earlier directory wins.
	lines = append(lines, line("path", strings.Join(m.Path, "\x00")))

	slices.Sort(lines)

	return digest.Of([]byte(strings.Join(lines, "")))
}

// packageDecisions is the lines of [Manifest.Decisions] for the tools and the
// artifacts.
func (m Manifest) packageDecisions() []string {
	var lines []string

	for name, entry := range m.Tools {
		entry.Version = ""
		lines = append(lines, line("tools."+name, entry.Decision().String()))

		// Whose a shared name is, is what the name runs.
		if entry.Overrides != "" {
			lines = append(lines, line("overrides."+name, entry.Overrides))
		}

		// What a name runs in is decided too. The reason is not part of it,
		// as an opt-out's is not.
		if entry.Unsealed != "" {
			lines = append(lines, line("unsealed", name))
		}
	}

	for name, entry := range m.Artifacts {
		entry.Version = ""
		lines = append(lines, line("artifacts."+name, entry.Decision().String()))
	}

	return lines
}

// Versions is the version of each tool and artifact, by the name [Manifest.Decisions]
// gives it: "tools.<name>", "artifacts.<name>".
func (m Manifest) Versions() map[string]string {
	versions := make(map[string]string, len(m.Tools)+len(m.Artifacts))

	for _, name := range slices.Sorted(maps.Keys(m.Tools)) {
		versions["tools."+name] = m.Tools[name].Version
	}

	for _, name := range slices.Sorted(maps.Keys(m.Artifacts)) {
		versions["artifacts."+name] = m.Artifacts[name].Version
	}

	return versions
}
