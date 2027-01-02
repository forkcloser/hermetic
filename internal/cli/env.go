package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/forkcloser/hermetic/internal/drawn"
	"github.com/forkcloser/hermetic/internal/seal"
)

// ErrNoShell is the error for env asked to write for a shell where it has no
// form any shell of the system is known to evaluate into the seal.
var ErrNoShell = errors.New("env writes what a POSIX shell evaluates, and nothing for a shell of Windows")

// shellName is a name a POSIX shell takes for a variable's: it can unset or
// export no other.
var shellName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// envReport is the sealed environment as what turns the caller's into it. No
// value of the caller's is in it: one may be a secret, and this is written to
// be read by another program.
type envReport struct {
	Schema int `json:"schema"`
	// Set is the variables the manifest and hermetic set, with their values.
	Set map[string]string `json:"set"`
	// Pass is the caller's variables the sealed environment keeps as they are.
	Pass []string `json:"pass"`
	// Unset is the caller's variables the sealed environment does not hold.
	Unset []string `json:"unset"`
}

// env writes what turns the environment of the POSIX shell that evaluates it
// into the project's sealed one: the variables to unset, and those to set.
// What the seal passes from the caller is left as it is, and never written.
func (a App) env(ctx context.Context, arguments []string) error {
	asJSON, offline := false, false

	rest, err := a.flags("env", arguments, func(set *flag.FlagSet) {
		jsonFlag(set, &asJSON)
		offlineFlag(set, &offline)
	})
	if err != nil || len(rest) != 0 {
		return errUsage
	}

	// A POSIX shell on Windows keeps a PATH of its own form, which the sealed
	// one is not: what is written here would leave it finding nothing.
	if runtime.GOOS == windows && !asJSON {
		return fmt.Errorf("%w: --json gives the same as data", ErrNoShell)
	}

	opened, err := a.open(offline)
	if err != nil {
		return err
	}

	rules, err := a.rules(ctx, opened)
	if err != nil {
		return err
	}

	// A shell that evaluates this runs the project's tools next.
	if _, err := makeLocations(opened); err != nil {
		return err
	}

	sealed := seal.Environment(rules, a.Environ, runtime.GOOS)
	// Lists that hold nothing are written as lists, never as null.
	report := envReport{
		Schema: reportSchema, Set: map[string]string{}, Pass: []string{},
		Unset: append([]string{}, seal.Dropped(sealed, a.Environ, runtime.GOOS)...),
	}

	for _, variable := range sealed {
		if variable.Layer.FromCaller() {
			report.Pass = append(report.Pass, variable.Name)

			continue
		}

		report.Set[variable.Name] = variable.Value
	}

	lines, left := report.lines()

	// Said, and not an error: the seal a shell cannot make whole is still the
	// one asked for, and exec makes it whole.
	if len(left) > 0 && !asJSON {
		fmt.Fprintf(a.Stderr, "a shell cannot unset a variable of these names, and they stay: %s\n",
			drawn.Line(strings.Join(left, ", ")))
	}

	return a.write(asJSON, report, lines...)
}

// lines is the report as a POSIX shell evaluates it, and the names of the
// variables to unset that such a shell has no way to name.
func (r envReport) lines() (lines, left []string) {
	for _, name := range r.Unset {
		if !shellName.MatchString(name) {
			left = append(left, name)

			continue
		}

		lines = append(lines, "unset "+name)
	}

	for _, name := range slices.Sorted(maps.Keys(r.Set)) {
		lines = append(lines, "export "+name+"="+quotePOSIX(r.Set[name]))
	}

	return lines, left
}

// quotePOSIX is a value as a POSIX shell reads it back, whatever it holds:
// between single quotes nothing is special, and a single quote is written
// outside them.
func quotePOSIX(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
