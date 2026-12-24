package version_test

import (
	"testing"

	"github.com/forkcloser/hermetic/internal/version"
)

func TestOrder(t *testing.T) {
	t.Parallel()

	// Each comes before the next, or is the same version when marked.
	ascending := []string{
		"0.9", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-rc.2", "1.0.0-rc.10",
		"1.0.0", "v1.0.1", "1.2", "1.10.0", "8.23.0", "8.23.0.5", "8.23.0.10", "9",
	}

	for index, written := range ascending {
		lower, valid := version.Parse(written)
		if !valid {
			t.Fatalf("%s is not read", written)
		}

		for _, after := range ascending[index+1:] {
			higher, _ := version.Parse(after)

			if lower.Compare(higher) >= 0 || higher.Compare(lower) <= 0 {
				t.Errorf("%s is not ordered before %s", written, after)
			}
		}
	}

	for one, other := range map[string]string{"1.27": "1.27.0", "v2.0.0": "2.0.0+linux", "1.0-rc.1": "1.0.0-rc.1+x"} {
		first, _ := version.Parse(one)
		second, _ := version.Parse(other)

		if first.Compare(second) != 0 {
			t.Errorf("%s and %s are not one version", one, other)
		}
	}
}

// A word between the numbers is the publisher's, and two versions are ordered
// when they have the same words at the same places.
func TestVersionsWithWords(t *testing.T) {
	t.Parallel()

	read := func(written string) version.Version {
		t.Helper()

		parsed, ordered := version.Parse(written)
		if !ordered {
			t.Fatalf("%s is not read", written)
		}

		return parsed
	}

	ascending := []string{
		"2.9.0.windows.1", "2.56.1.windows.1", "2.56.1.windows.2", "2.56.1.windows.10", "v2.57.0.windows.1",
	}

	// A word against a number is a word as one between dots is.
	for _, ascending := range [][]string{
		ascending,
		{"9.9p2", "10.6p1", "10.6p2", "10.6p10", "v10.7p1"},
		{"1.27rc1", "1.27rc2", "1.28rc1"},
		{"1.2b3.4", "1.2b3.5", "1.2b4.0", "1.3b0.0"},
		{"1.w1.2", "1.w2.0"},
	} {
		for index, written := range ascending {
			for _, after := range ascending[index+1:] {
				one, other := read(written), read(after)
				if !one.Comparable(other) || one.Compare(other) >= 0 || other.Compare(one) <= 0 {
					t.Errorf("%s is not ordered before %s", written, after)
				}
			}
		}
	}

	if one := read("10.6p2"); one.Plain() || !one.Stable() || one.Compare(read("10.6p2+x")) != 0 ||
		read("10.6p2-rc.1").Compare(one) >= 0 {
		t.Errorf("10.6p2: plain %v, stable %v", one.Plain(), one.Stable())
	}

	if one := read("2.56.1.windows.1"); one.Plain() || !one.Stable() || one.Compare(read("2.56.1.windows.1+x")) != 0 {
		t.Errorf("2.56.1.windows.1: plain %v, stable %v", one.Plain(), one.Stable())
	}

	if early := read("2.56.1.windows.1-rc.1"); early.Stable() || early.Compare(read("2.56.1.windows.1")) >= 0 {
		t.Error("a pre-release of 2.56.1.windows.1 is not before it")
	}

	if !read("1.27").Plain() || !read("1.27").Comparable(read("1.27.0.5")) {
		t.Error("versions of numbers alone are not comparable")
	}

	for one, other := range map[string]string{
		"2.56.1.windows.1": "2.56.1",
		"2.56.1.windows.2": "2.56.1.linux.2",
		"2.56.windows.1":   "2.56.1.windows.1",
		"2.56.1.windows":   "2.56.1.windows.1",
		"2.56.1.1.windows": "2.56.1.windows.1",
		"2.56.1.Windows.1": "2.56.1.windows.1",
		// A word says nothing of where its version stands among those without
		// it, with another, or with it written another way.
		"10.6p1":   "10.6",
		"10.6p2":   "10.7",
		"1.27rc1":  "1.27",
		"1.27rc2":  "1.27p2",
		"10.6P1":   "10.6p1",
		"10.6.p.1": "10.6p1",
		"10.6.p1":  "10.6p1",
		"10.6p":    "10.6p1",
		"10p6.1":   "10.6p1",
	} {
		if read(one).Comparable(read(other)) || read(other).Comparable(read(one)) {
			t.Errorf("%s and %s are comparable", one, other)
		}
	}
}

func TestWhatIsNotOrdered(t *testing.T) {
	t.Parallel()

	for _, written := range []string{
		"", "nightly", "1..2", "1.-2", "+1", "1.0-", "1.0-rc..1", "go1.27", "go.1.27", "windows", "p1", "1.win_32.2",
		"1.é.2", "1.2p_3", "1.2p3.", "1.99999999999999999999999p1", "١.٢",
	} {
		if _, valid := version.Parse(written); valid {
			t.Errorf("%q is read as a version", written)
		}
	}
}

func TestStable(t *testing.T) {
	t.Parallel()

	for written, want := range map[string]bool{"1.2.3": true, "8.23.0.5": true, "1.2.3-rc.1": false, "1.2.3+build": true} {
		parsed, _ := version.Parse(written)

		if parsed.Stable() != want {
			t.Errorf("%s: stable is %v", written, parsed.Stable())
		}
	}
}
