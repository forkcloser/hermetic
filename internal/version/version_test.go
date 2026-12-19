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

func TestWhatIsNotOrdered(t *testing.T) {
	t.Parallel()

	for _, written := range []string{"", "nightly", "1.27rc1", "1..2", "1.-2", "+1", "1.0-", "1.0-rc..1", "go1.27"} {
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
