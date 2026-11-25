package digest_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/digest"
)

// The SHA-256 of the empty input, from FIPS 180-4's test vectors.
const empty = "sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

func TestParse(t *testing.T) {
	t.Parallel()

	parsed, err := digest.Parse(empty)
	if err != nil {
		t.Fatal(err)
	}

	if parsed.String() != empty {
		t.Errorf("String() = %q, want %q", parsed.String(), empty)
	}

	if parsed != digest.Of(nil) {
		t.Errorf("Parse(%q) is not the digest of the empty input", empty)
	}

	if want := strings.TrimPrefix(empty, "sha256:"); parsed.Hex() != want {
		t.Errorf("Hex() = %q, want %q", parsed.Hex(), want)
	}

	if fromHex, err := digest.FromHex(parsed.Hex()); err != nil || fromHex != parsed {
		t.Errorf("FromHex(Hex()) = %s, %v; want %s", fromHex, err, parsed)
	}
}

func TestParseRefuses(t *testing.T) {
	t.Parallel()

	hexDigits := strings.TrimPrefix(empty, "sha256:")

	for name, text := range map[string]string{
		"nothing":              "",
		"no algorithm":         hexDigits,
		"another algorithm":    "sha512:" + hexDigits + hexDigits,
		"a weak algorithm":     "md5:" + hexDigits[:32],
		"uppercase algorithm":  "SHA256:" + hexDigits,
		"uppercase digits":     "sha256:" + strings.ToUpper(hexDigits),
		"too short":            "sha256:" + hexDigits[1:],
		"too long":             "sha256:" + hexDigits + "0",
		"not hexadecimal":      "sha256:" + strings.Repeat("g", len(hexDigits)),
		"space before":         " " + empty,
		"newline after":        empty + "\n",
		"algorithm only":       "sha256:",
		"two digests together": empty + empty,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			parsed, err := digest.Parse(text)
			if !errors.Is(err, digest.ErrMalformed) {
				t.Fatalf("Parse(%q) = %v, %v; want ErrMalformed", text, parsed, err)
			}

			if !parsed.IsZero() {
				t.Errorf("Parse(%q) returned a digest with its error", text)
			}
		})
	}
}

func TestZero(t *testing.T) {
	t.Parallel()

	var zero digest.Digest

	if !zero.IsZero() || zero.String() != "" || zero.Hex() != "" {
		t.Errorf("the zero value is %q (hex %q, zero %v)", zero.String(), zero.Hex(), zero.IsZero())
	}

	if digest.Of(nil).IsZero() {
		t.Error("the digest of the empty input is the zero value")
	}
}

func TestHash(t *testing.T) {
	t.Parallel()

	hashed := digest.NewHash()

	for _, part := range []string{"split ", "across ", "writes"} {
		if _, err := hashed.Write([]byte(part)); err != nil {
			t.Fatal(err)
		}
	}

	if got, want := hashed.Digest(), digest.Of([]byte("split across writes")); got != want {
		t.Errorf("Digest() = %s, want %s", got, want)
	}
}

func TestText(t *testing.T) {
	t.Parallel()

	var decoded digest.Digest

	if err := decoded.UnmarshalText([]byte(empty)); err != nil {
		t.Fatal(err)
	}

	encoded, err := decoded.MarshalText()
	if err != nil {
		t.Fatal(err)
	}

	if string(encoded) != empty {
		t.Errorf("MarshalText = %q, want %q", encoded, empty)
	}

	if err := decoded.UnmarshalText([]byte("sha256:nope")); !errors.Is(err, digest.ErrMalformed) {
		t.Errorf("UnmarshalText of a malformed digest = %v, want ErrMalformed", err)
	}

	if decoded.String() != empty {
		t.Errorf("a failed UnmarshalText changed the value to %q", decoded.String())
	}
}
