// Package digest is the one way hermetic names content: a SHA-256, written
// "sha256:" followed by 64 lowercase hexadecimal digits.
//
// A [Digest] is a value: comparable, usable as a map key, and never holding
// anything but a digest hermetic accepts or the zero value. [Parse] is the only
// way in from text; [Of] and [Hash.Digest] are the only ways in from content.
//
// The type and its text form are go-integrity's, which knows more algorithms
// than hermetic accepts: this package is where the others are refused.
package digest

import (
	"errors"
	"fmt"

	integrity "github.com/forkcloser/go-integrity/digest"
)

// ErrMalformed is the error of [Parse] for text that is not a digest hermetic
// accepts.
var ErrMalformed = errors.New("malformed digest")

// The one algorithm: what hermetic computes, and all it accepts. Whatever writes a
// digest writes this name with it; a place that kept the digits alone would read
// another algorithm's entries as this one's the day this changes.
const algorithm = integrity.SHA256

// Digest is a SHA-256. The zero value is no digest: [Digest.IsZero] is true and
// [Digest.String] is empty.
type Digest struct {
	value integrity.Digest
}

// Parse reads a digest in its text form.
func Parse(text string) (Digest, error) {
	parsed, err := integrity.Parse(text)
	if err != nil {
		return Digest{}, fmt.Errorf("%w: %q: %w", ErrMalformed, text, err)
	}

	if parsed.Algorithm() != algorithm {
		return Digest{}, fmt.Errorf("%w: %q is not a %s", ErrMalformed, text, algorithm)
	}

	return Digest{value: parsed}, nil
}

// Of is the digest of content.
func Of(content []byte) Digest {
	return Digest{value: algorithm.Of(content)}
}

// Hash computes the digest of content written to it as a stream. [NewHash] makes
// one.
type Hash struct {
	state *integrity.Hash
}

// NewHash returns a hash that has seen no content.
func NewHash() *Hash {
	return &Hash{state: algorithm.NewHash()}
}

// Write adds content. It never fails.
func (h *Hash) Write(content []byte) (int, error) {
	return h.state.Write(content) //nolint:wrapcheck // a hash never returns an error.
}

// Digest is the digest of everything written so far.
func (h *Hash) Digest() Digest {
	return Digest{value: h.state.Digest()}
}

// IsZero reports whether d is no digest.
func (d Digest) IsZero() bool {
	return d.value.IsZero()
}

// Hex is the digest's 64 hexadecimal digits, without the algorithm; empty for the
// zero value.
func (d Digest) Hex() string {
	return d.value.Hex()
}

// Algorithm is the name of the digest's hash, as it appears in its text form;
// empty for the zero value.
func (d Digest) Algorithm() string {
	return string(d.value.Algorithm())
}

// String is the digest's text form; empty for the zero value.
func (d Digest) String() string {
	return d.value.String()
}

// MarshalText is [Digest.String], for encoders.
func (d Digest) MarshalText() ([]byte, error) {
	return []byte(d.String()), nil
}

// UnmarshalText is [Parse], for decoders.
func (d *Digest) UnmarshalText(text []byte) error {
	parsed, err := Parse(string(text))
	if err != nil {
		return err
	}

	*d = parsed

	return nil
}
