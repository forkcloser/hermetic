// Package version orders versions: which of two a publisher released later in
// its numbering, and which are for general use.
//
// A version is numbers separated by dots, any count of them ("1.27", "8.23.0.5"),
// after an optional "v"; then an optional pre-release ("-rc.1") and optional
// build metadata ("+linux"), as Semantic Versioning writes them.
//
// A publisher may put a word among the numbers, between dots
// ("2.56.1.windows.1") or against a number ("10.6p2", "1.27rc1"). Such a
// version is ordered against another with the same words at the same places,
// written the same way, and against no other: nothing says whether "10.6p2"
// comes before "10.6" or "10.6rc2", nor "1.27rc1" before "1.27", see
// [Version.Comparable]. What a word means is never read.
//
// What is written otherwise ("nightly", "go1.27") is not ordered: nothing is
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
	// words is the version with a mark in place of each number, its words
	// and dots kept: "#.#.#.windows.#" for 2.56.1.windows.1, "#.#p#" for
	// 10.6p2. Empty for a version of numbers alone, however many.
	words string
	// pre is the pre-release's identifiers; none for a version for general use.
	pre []string
}

// Parse reads a version, and reports whether it is one this package orders.
func Parse(written string) (Version, bool) {
	written = strings.TrimPrefix(written, "v")
	written, _, _ = strings.Cut(written, "+")
	numbered, pre, hasPre := strings.Cut(written, "-")

	numbers, words, ordered := read(numbered)
	if !ordered {
		return Version{}, false
	}

	parsed := Version{numbers: numbers, words: words}

	if !hasPre {
		return parsed, true
	}

	parsed.pre = strings.Split(pre, ".")

	if slices.Contains(parsed.pre, "") {
		return Version{}, false
	}

	return parsed, true
}

// read reads what a version has before its pre-release: its numbers, and
// where its words stand among them, empty when it has none.
func read(numbered string) (numbers []uint64, words string, ordered bool) {
	var (
		shape  strings.Builder
		worded bool
		// between is whether nothing was read since the last dot, or the start.
		between = true
	)

	for _, run := range split(numbered) {
		switch {
		case run == ".":
			if between {
				return nil, "", false
			}

			shape.WriteByte('.')
		case digit(run[0]):
			// A number too long to hold is no number to order by.
			number, err := strconv.ParseUint(run, 10, 64)
			if err != nil {
				return nil, "", false
			}

			numbers = append(numbers, number)

			shape.WriteByte('#')
		// A version starts with a number: "go.1" is a name and a number. What
		// is neither a letter nor a digit is in no version.
		case len(numbers) == 0 || !letter(run[0]):
			return nil, "", false
		default:
			shape.WriteString(run)

			worded = true
		}

		between = run == "."
	}

	switch {
	case between:
		return nil, "", false
	case !worded:
		return numbers, "", true
	}

	return numbers, shape.String(), true
}

// split cuts a version into its numbers, its words and its dots, in order:
// "10.6p2" is 10, a dot, 6, p and 2. Any other character is cut alone.
func split(text string) []string {
	var runs []string

	for start := 0; start < len(text); {
		end := start + 1

		for end < len(text) && kind(text[end]) == kind(text[start]) && kind(text[start]) != kindOther {
			end++
		}

		runs = append(runs, text[start:end])
		start = end
	}

	return runs
}

// The kinds of character a version is cut by.
const (
	kindOther = iota
	kindNumber
	kindWord
)

func kind(char byte) int {
	switch {
	case digit(char):
		return kindNumber
	case letter(char):
		return kindWord
	}

	return kindOther
}

func digit(char byte) bool {
	return char >= '0' && char <= '9'
}

func letter(char byte) bool {
	return (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z')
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
