package manifest

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultCooldown is how long a version has been published before a project
	// takes it, when its manifest does not say.
	DefaultCooldown = 3 * day
	// CooldownDefault is the key of the cooldown of every origin the manifest
	// does not name.
	CooldownDefault = "default"

	day = 24 * time.Hour

	githubOrigin = "github:"
	httpsOrigin  = "https://"
)

var cooldownPeriod = regexp.MustCompile(`^(0|[1-9]\d{0,3})([dh])$`)

// parseCooldown reads how long a cooldown is: "0", or a count of days ("3d") or
// of hours ("12h").
func parseCooldown(written string) (time.Duration, bool) {
	if written == "0" {
		return 0, true
	}

	parts := cooldownPeriod.FindStringSubmatch(written)
	if parts == nil {
		return 0, false
	}

	// The pattern holds the count to four digits.
	count, _ := strconv.Atoi(parts[1])

	if parts[2] == "d" {
		return time.Duration(count) * day, true
	}

	return time.Duration(count) * time.Hour, true
}

// ParsePeriod reads a period as a manifest writes one: "0", a count of days
// ("3d") or of hours ("12h").
func ParsePeriod(written string) (time.Duration, bool) {
	return parseCooldown(written)
}

// checkCooldown reads the manifest's cooldown: a period by origin, an origin
// being "github:<owner>/<repository>" or "https://<host>", with "*" for any run
// of characters, and "default" for the others.
func checkCooldown(written map[string]string) (map[string]time.Duration, error) {
	periods := make(map[string]time.Duration, len(written))

	for origin, period := range written {
		if origin != CooldownDefault && !strings.HasPrefix(origin, githubOrigin) &&
			!strings.HasPrefix(origin, httpsOrigin) {
			return nil, fmt.Errorf("%w: cooldown: %q is not %s, %s<owner>/<repository> or %s<host>",
				ErrInvalid, origin, CooldownDefault, githubOrigin, httpsOrigin)
		}

		parsed, valid := parseCooldown(period)
		if !valid {
			return nil, fmt.Errorf("%w: cooldown.%q = %q is not \"0\", days (\"3d\") or hours (\"12h\")",
				ErrInvalid, origin, period)
		}

		periods[origin] = parsed
	}

	return periods, nil
}

// CooldownOf is how long a version of an origin has been published before the
// project takes it: the period of the origin named outright, or else of the
// longest pattern that matches it, or else the default.
func (m Manifest) CooldownOf(origin string) time.Duration {
	if period, named := m.Cooldown[origin]; named && origin != CooldownDefault {
		return period
	}

	best, found := "", false

	for pattern := range m.Cooldown {
		if pattern == CooldownDefault || !matches(pattern, origin) {
			continue
		}

		// Of two patterns as long, the first in text order: one answer, whatever
		// the order a map gives them in.
		if !found || len(pattern) > len(best) || (len(pattern) == len(best) && pattern < best) {
			best, found = pattern, true
		}
	}

	if found {
		return m.Cooldown[best]
	}

	if period, set := m.Cooldown[CooldownDefault]; set {
		return period
	}

	return DefaultCooldown
}

// matches reports whether an origin is one a pattern names, "*" standing for any
// run of characters.
func matches(pattern, origin string) bool {
	parts := strings.Split(pattern, "*")
	for index, part := range parts {
		parts[index] = regexp.QuoteMeta(part)
	}

	matched, err := regexp.MatchString("^"+strings.Join(parts, ".*")+"$", origin)

	return err == nil && matched
}

// VersionOf is the version a tag of the publisher names, and whether it names
// one: a tag written as the tool's own says, around something that can be a
// version.
func (t Tool) VersionOf(tag string) (string, bool) {
	if t.Tag == "" {
		return tag, version.MatchString(tag)
	}

	before, after, _ := strings.Cut(t.Tag, versionPlaceholder)

	named, found := strings.CutPrefix(tag, before)
	if !found {
		return "", false
	}

	named, found = strings.CutSuffix(named, after)

	return named, found && version.MatchString(named)
}
