package manifest

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ErrRequires is the error for a manifest that relies on a hermetic later than
// the one reading it.
var ErrRequires = errors.New("the manifest requires a later hermetic")

// A release as a requirement names one, and a version as a build carries it: a
// build's may end in a pre-release or build suffix.
var (
	requirement  = regexp.MustCompile(`^>= ?v?(\d+)\.(\d+)\.(\d+)$`)
	buildVersion = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
)

// release is a version of hermetic, as far as an order needs it.
type release struct {
	numbers [3]int
	// before is whether it is a build made before the release with these
	// numbers, which it then does not reach.
	before bool
}

func numbers(fields []string) ([3]int, bool) {
	var parsed [3]int

	for i, field := range fields {
		number, err := strconv.Atoi(field)
		if err != nil {
			return parsed, false
		}

		parsed[i] = number
	}

	return parsed, true
}

// parseRequirement reads what requires.hermetic holds: ">= 1.2.3".
func parseRequirement(text string) (release, bool) {
	fields := requirement.FindStringSubmatch(text)
	if fields == nil {
		return release{}, false
	}

	parsed, valid := numbers(fields[1:])

	return release{numbers: parsed}, valid
}

func (r release) String() string {
	return fmt.Sprintf("%d.%d.%d", r.numbers[0], r.numbers[1], r.numbers[2])
}

// reaches reports whether a build is the required release or a later one.
func (r release) reaches(required release) bool {
	for i := range r.numbers {
		if r.numbers[i] != required.numbers[i] {
			return r.numbers[i] > required.numbers[i]
		}
	}

	return !r.before
}

// CheckHermetic reports whether a hermetic of the given version may use the
// manifest: it may when the manifest requires none, or one this version reaches.
// A version that cannot be compared does not reach any. Otherwise the error is
// [ErrRequires].
func (m Manifest) CheckHermetic(version string) error {
	if m.Requires == "" {
		return nil
	}

	// Parse accepted it.
	required, _ := parseRequirement(m.Requires)

	fields := buildVersion.FindStringSubmatch(strings.TrimSpace(version))
	if fields == nil {
		return fmt.Errorf("%w: requires.hermetic = %q, and this hermetic's version, %q, cannot be compared to it",
			ErrRequires, m.Requires, version)
	}

	parsed, valid := numbers(fields[1:4])
	build := release{numbers: parsed, before: fields[4] != ""}

	if !valid || !build.reaches(required) {
		return fmt.Errorf(
			"%w: requires.hermetic = %q, and this hermetic is %s; to use the project: install hermetic %s or later",
			ErrRequires,
			m.Requires,
			version,
			required,
		)
	}

	return nil
}
