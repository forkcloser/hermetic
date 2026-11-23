// Package digest is the one way hermetic names content: a SHA-256, written
// "sha256:" followed by 64 lowercase hexadecimal digits.
//
// A [Digest] is a value: comparable, usable as a map key, and never holding
// anything but a well-formed digest or the zero value. [Parse] is the only way in
// from text; [Of] and [FromHash] are the only ways in from content.
package digest

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"strings"
)

// ErrMalformed is the error of [Parse] for text that is not a digest.
var ErrMalformed = errors.New("malformed digest")

const (
	algorithm = "sha256"
	prefix    = algorithm + ":"
	hexLength = sha256.Size * 2
)

// Digest is a SHA-256. The zero value is no digest: [Digest.IsZero] is true and
// [Digest.String] is empty.
type Digest struct {
	sum [sha256.Size]byte
	set bool
}

// Parse reads a digest in its text form.
func Parse(text string) (Digest, error) {
	encoded, found := strings.CutPrefix(text, prefix)
	if !found {
		return Digest{}, fmt.Errorf("%w: %q does not start with %q", ErrMalformed, text, prefix)
	}

	if len(encoded) != hexLength || strings.ToLower(encoded) != encoded {
		return Digest{}, fmt.Errorf("%w: %q is not %d lowercase hexadecimal digits", ErrMalformed, text, hexLength)
	}

	var parsed Digest

	if _, err := hex.Decode(parsed.sum[:], []byte(encoded)); err != nil {
		return Digest{}, fmt.Errorf("%w: %q: %w", ErrMalformed, text, err)
	}

	parsed.set = true

	return parsed, nil
}

// Of is the digest of content.
func Of(content []byte) Digest {
	return Digest{sum: sha256.Sum256(content), set: true}
}

// NewHash returns the hash a digest is made with, for content read as a stream;
// [FromHash] turns it into a digest.
func NewHash() hash.Hash {
	return sha256.New()
}

// FromHash is the digest of everything written to hashed, which must come from
// [NewHash].
func FromHash(hashed hash.Hash) Digest {
	var made Digest

	hashed.Sum(made.sum[:0])
	made.set = true

	return made
}

// IsZero reports whether d is no digest.
func (d Digest) IsZero() bool {
	return !d.set
}

// Hex is the digest's 64 hexadecimal digits, without the algorithm; empty for the
// zero value.
func (d Digest) Hex() string {
	if !d.set {
		return ""
	}

	return hex.EncodeToString(d.sum[:])
}

// Algorithm is the name of the digest's hash, as it appears in its text form.
func (Digest) Algorithm() string {
	return algorithm
}

// String is the digest's text form; empty for the zero value.
func (d Digest) String() string {
	if !d.set {
		return ""
	}

	return prefix + d.Hex()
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
