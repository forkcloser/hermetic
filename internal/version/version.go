// Package version orders versions: which of two a publisher released later in
// its numbering, and which are for general use.
//
// A version is numbers separated by dots, any count of them ("1.27", "8.23.0.5"),
// after an optional "v"; then an optional pre-release ("-rc.1") and optional
// build metadata ("+linux"), as Semantic Versioning writes them.
//
// A publisher may put a word between the numbers ("2.56.1.windows.1"). Such a
// version is ordered against another with the same words at the same places,
// and against no other: nothing says whether "2.56.1.windows.1" comes before
// "2.56.1" or "2.56.1.linux.1", see [Version.Comparable].
//
// What is written otherwise ("1.27rc1", "nightly") is not ordered: nothing is
// guessed about it.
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
	// words is the version with each number left out, its words and dots
	// kept: ".." for 1.27.0, "...windows." for 2.56.1.windows.1. Empty for a
	// version of numbers alone, however many.
	words string
	// pre is the pre-release's identifiers; none for a version for general use.
	pre []string
}

// Parse reads a version, and reports whether it is one this package orders.
func Parse(written string) (Version, bool) {
	written = strings.TrimPrefix(written, "v")
	written, _, _ = strings.Cut(written, "+")
	numbers, pre, hasPre := strings.Cut(written, "-")

	var (
		parsed Version
		words  []string
		worded bool
	)

	for part := range strings.SplitSeq(numbers, ".") {
		number, err := strconv.ParseUint(part, 10, 64)

		switch {
		// ParseUint takes a sign; a version has none.
		case err == nil && !strings.ContainsAny(part, "+-"):
			parsed.numbers = append(parsed.numbers, number)
			words = append(words, "")
		// A version starts with a number: "go.1" is a name and a number.
		case len(parsed.numbers) > 0 && word(part):
			words, worded = append(words, part), true
		default:
			return Version{}, false
		}
	}

	if worded {
		parsed.words = strings.Join(words, ".")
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

// word reports whether part is letters of the alphabet and nothing else.
func word(part string) bool {
	for _, char := range part {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') {
			return false
		}
	}

	return part != ""
}

// Plain reports whether the version is numbers alone, with no word among them.
func (v Version) Plain() bool {
	return v.words == ""
}

// Comparable reports whether [Version.Compare] orders v and other: both are
// numbers alone, or both have the same words at the same places among as many
// numbers.
func (v Version) Comparable(other Version) bool {
	return v.words == other.words
}

// Stable reports whether the version is for general use: not a pre-release.
func (v Version) Stable() bool {
	return len(v.pre) == 0
}

// Compare is negative when v comes before other, positive when it comes after,
// and zero when neither does. A number that is not written is zero: 1.27 and
// 1.27.0 are one version. A pre-release comes before its version, and
// pre-releases are ordered as Semantic Versioning orders them. Between two
// versions that are not [Version.Comparable] it says nothing.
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
