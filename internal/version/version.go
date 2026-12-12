// Package version orders versions: which of two a publisher released later in
// its numbering, and which are for general use.
//
// A version is numbers separated by dots, any count of them ("1.27", "8.23.0.5"),
// after an optional "v"; then an optional pre-release ("-rc.1") and optional
// build metadata ("+linux"), as Semantic Versioning writes them. What is written
// otherwise ("1.27rc1", "nightly") is not ordered: nothing is guessed about it.
package version

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

// Version is a version that can be ordered.
type Version struct {
	numbers []uint64
	// pre is the pre-release's identifiers; none for a version for general use.
	pre []string
}

// Parse reads a version, and reports whether it is one this package orders.
func Parse(written string) (Version, bool) {
	written = strings.TrimPrefix(written, "v")
	written, _, _ = strings.Cut(written, "+")
	numbers, pre, hasPre := strings.Cut(written, "-")

	var parsed Version

	for part := range strings.SplitSeq(numbers, ".") {
		number, err := strconv.ParseUint(part, 10, 64)
		// ParseUint takes a sign; a version has none.
		if err != nil || strings.ContainsAny(part, "+-") {
			return Version{}, false
		}

		parsed.numbers = append(parsed.numbers, number)
	}

	if !hasPre {
		return parsed, true
	}

	parsed.pre = strings.Split(pre, ".")

	if slices.Contains(parsed.pre, "") {
		return Version{}, false
	}

	return parsed, true
}

// Stable reports whether the version is for general use: not a pre-release.
func (v Version) Stable() bool {
	return len(v.pre) == 0
}

// Compare is negative when v comes before other, positive when it comes after,
// and zero when neither does. A number that is not written is zero: 1.27 and
// 1.27.0 are one version. A pre-release comes before its version, and
// pre-releases are ordered as Semantic Versioning orders them.
func (v Version) Compare(other Version) int {
	for index := range max(len(v.numbers), len(other.numbers)) {
		if order := cmp.Compare(at(v.numbers, index), at(other.numbers, index)); order != 0 {
			return order
		}
	}

	switch {
	case v.Stable() && other.Stable():
		return 0
	case v.Stable():
		return 1
	case other.Stable():
		return -1
	}

	for index := range min(len(v.pre), len(other.pre)) {
		if order := compareIdentifiers(v.pre[index], other.pre[index]); order != 0 {
			return order
		}
	}

	return cmp.Compare(len(v.pre), len(other.pre))
}

func at(numbers []uint64, index int) uint64 {
	if index < len(numbers) {
		return numbers[index]
	}

	return 0
}

// compareIdentifiers orders two identifiers of a pre-release: numbers by value
// and before anything else, the rest as text.
func compareIdentifiers(one, other string) int {
	first, firstErr := strconv.ParseUint(one, 10, 64)
	second, secondErr := strconv.ParseUint(other, 10, 64)

	switch {
	case firstErr == nil && secondErr == nil:
		return cmp.Compare(first, second)
	case firstErr == nil:
		return -1
	case secondErr == nil:
		return 1
	default:
		return strings.Compare(one, other)
	}
}
