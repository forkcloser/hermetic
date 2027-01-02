package digest_test

import (
	"regexp"
	"testing"

	"github.com/forkcloser/hermetic/internal/digest"
)

var written = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// A digest is read from one text and from no other: what Parse accepts is
// "sha256:" and 64 lowercase hexadecimal digits, and is written back as it was
// read. A second text for one digest would be a second name for one entry of
// the store.
func FuzzParseReadsOneTextForADigest(f *testing.F) {
	f.Add(digest.Of(nil).String())
	f.Add("sha256:" + digest.Of(nil).Hex()[:63])
	f.Add("SHA256:" + digest.Of(nil).Hex())
	f.Add("sha512:" + digest.Of(nil).Hex() + digest.Of(nil).Hex())
	f.Add("")

	f.Fuzz(func(t *testing.T, text string) {
		parsed, err := digest.Parse(text)

		if accepted := err == nil; accepted != written.MatchString(text) {
			t.Fatalf("Parse(%q): %v", text, err)
		}

		if err != nil {
			if !parsed.IsZero() {
				t.Fatalf("Parse(%q) refuses and returns %s", text, parsed)
			}

			return
		}

		if parsed.String() != text || parsed.IsZero() || parsed.Algorithm()+":"+parsed.Hex() != text {
			t.Fatalf("Parse(%q) is written %q", text, parsed.String())
		}
	})
}
