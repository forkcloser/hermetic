package platform_test

import (
	"slices"
	"testing"

	"github.com/forkcloser/hermetic/internal/platform"
)

// A platform is read from its own text and from no other, and is one of All: a
// second text for one platform would be a second key for it in a lock.
func FuzzParseReadsThePlatformsOfAll(f *testing.F) {
	for _, each := range platform.All() {
		f.Add(each.String())
	}

	f.Add("linux/amd64-musl ")
	f.Add("Linux/amd64")
	f.Add("linux//amd64")
	f.Add("")

	f.Fuzz(func(t *testing.T, text string) {
		parsed, err := platform.Parse(text)
		if err != nil {
			if parsed != (platform.Platform{}) {
				t.Fatalf("Parse(%q) refuses and returns %s", text, parsed)
			}

			return
		}

		if parsed.String() != text || !slices.Contains(platform.All(), parsed) {
			t.Fatalf("Parse(%q) is %q, of All: %t", text, parsed, slices.Contains(platform.All(), parsed))
		}
	})
}
