package version_test

import (
	"testing"

	"github.com/forkcloser/hermetic/internal/version"
)

// Whatever is written, Parse answers, and what it orders is an order: a version
// is neither before nor after itself, two versions are each on its side of the
// other, and one before another that is before a third is before the third.
// An order that broke one of these would have update pick a version by the
// order the publisher happened to list them in.
func FuzzCompareIsAnOrder(f *testing.F) {
	for _, seed := range [][3]string{
		{"1.27", "1.27.0", "v1.27.1"},
		{"2.56.1.windows.1", "2.56.1.windows.2", "2.56.2.windows.1"},
		{"1.0.0-rc.1", "1.0.0-rc.10", "1.0.0"},
		{"10.6p2", "10.6p3", "10.7p1"},
		{"1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-1"},
		{"8.23.0.5+linux", "8.23.0.5", "nightly"},
		{"18446744073709551615", "18446744073709551616", "0"},
	} {
		f.Add(seed[0], seed[1], seed[2])
	}

	f.Fuzz(func(t *testing.T, first, second, third string) {
		one, isOne := version.Parse(first)
		two, isTwo := version.Parse(second)
		three, isThree := version.Parse(third)

		itself := one

		if isOne && (one.Compare(itself) != 0 || !one.Comparable(itself)) {
			t.Fatalf("%q is not itself: Compare = %d", first, one.Compare(itself))
		}

		if !isOne || !isTwo || !one.Comparable(two) {
			return
		}

		if !two.Comparable(one) {
			t.Fatalf("%q is ordered against %q, and %q is not against %q", first, second, second, first)
		}

		forth, back := one.Compare(two), two.Compare(one)
		if sign(forth) != -sign(back) {
			t.Fatalf("%q against %q is %d, and %q against %q is %d", first, second, forth, second, first, back)
		}

		if !isThree || !two.Comparable(three) {
			return
		}

		if !one.Comparable(three) {
			t.Fatalf("%q is ordered against %q, %q against %q, and %q is not against %q",
				first, second, second, third, first, third)
		}

		next, across := two.Compare(three), one.Compare(three)

		// Before or the same, twice, is before or the same; the same twice is the same.
		if forth <= 0 && next <= 0 && (across > 0 || (forth == 0 && next == 0) != (across == 0)) {
			t.Fatalf("%q against %q is %d, %q against %q is %d, and %q against %q is %d",
				first, second, forth, second, third, next, first, third, across)
		}
	})
}

func sign(order int) int {
	switch {
	case order < 0:
		return -1
	case order > 0:
		return 1
	}

	return 0
}
