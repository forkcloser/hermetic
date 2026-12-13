// Package minisign verifies a minisign signature: Ed25519 over the BLAKE2b-512
// digest of a file, with a comment the same key signs.
//
// Only that form is read. The earlier one, which signs the file itself and not
// its digest, is refused by name: minisign has written none since 2021, and
// verifying one takes the whole file in memory.
//
// A public key is the base64 of "Ed", an eight-byte key number and the key. A
// signature is four lines:
//
//	untrusted comment: <anything, signed by nobody>
//	<base64 of "ED", the key number and the signature of the digest>
//	trusted comment: <text>
//	<base64 of the signature of the signature above followed by that text>
package minisign

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"hash"
	"strings"

	"golang.org/x/crypto/blake2b"
)

var (
	// ErrKey is the error for a public key that is not one.
	ErrKey = errors.New("not a minisign public key")
	// ErrSignature is the error for a signature that cannot be read, or that
	// does not hold.
	ErrSignature = errors.New("minisign signature")
)

const (
	keyNumberSize = 8
	algorithmSize = 2

	// The algorithm a key names, and those a signature does: of the file's
	// digest, and of the file.
	keyAlgorithm       = "Ed"
	prehashedAlgorithm = "ED"
	legacyAlgorithm    = "Ed"

	untrustedPrefix = "untrusted comment: "
	trustedPrefix   = "trusted comment: "
	signatureLines  = 4
)

// Key is a public key.
type Key struct {
	number [keyNumberSize]byte
	public ed25519.PublicKey
}

// ParseKey reads a public key as minisign writes it: the one line of base64,
// without the comment above it.
func ParseKey(text string) (Key, error) {
	decoded, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		return Key{}, fmt.Errorf("%w: %w", ErrKey, err)
	}

	if len(decoded) != algorithmSize+keyNumberSize+ed25519.PublicKeySize ||
		string(decoded[:algorithmSize]) != keyAlgorithm {
		return Key{}, fmt.Errorf("%w: it is not an Ed25519 key with its number", ErrKey)
	}

	key := Key{public: ed25519.PublicKey(decoded[algorithmSize+keyNumberSize:])}
	copy(key.number[:], decoded[algorithmSize:])

	return key, nil
}

// Hash is the hash a file is digested with before [Key.Verify].
func Hash() hash.Hash {
	digest, err := blake2b.New512(nil)
	if err != nil {
		// Only a key that is too long is refused, and there is none.
		panic(err)
	}

	return digest
}

// Verify reports whether signature, a signature file's content, is this key's
// over a file whose [Hash] sum is digest, and returns its trusted comment. Any
// other outcome is [ErrSignature].
func (k Key) Verify(signature, digest []byte) (string, error) {
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(string(signature), "\r\n", "\n"), "\n"), "\n")
	if len(lines) != signatureLines ||
		!strings.HasPrefix(lines[0], untrustedPrefix) || !strings.HasPrefix(lines[2], trustedPrefix) {
		return "", fmt.Errorf("%w: it is not the four lines minisign writes", ErrSignature)
	}

	signed, err := base64.StdEncoding.DecodeString(lines[1])
	if err != nil || len(signed) != algorithmSize+keyNumberSize+ed25519.SignatureSize {
		return "", fmt.Errorf("%w: its second line is not a signature", ErrSignature)
	}

	global, err := base64.StdEncoding.DecodeString(lines[3])
	if err != nil || len(global) != ed25519.SignatureSize {
		return "", fmt.Errorf("%w: its fourth line is not a signature", ErrSignature)
	}

	algorithm, number, over := signed[:algorithmSize], signed[algorithmSize:algorithmSize+keyNumberSize],
		signed[algorithmSize+keyNumberSize:]

	switch {
	case string(algorithm) == legacyAlgorithm:
		return "", fmt.Errorf("%w: it signs the file and not its digest, a form this does not verify", ErrSignature)
	case string(algorithm) != prehashedAlgorithm:
		return "", fmt.Errorf("%w: it names an algorithm that is not minisign's", ErrSignature)
	case !bytes.Equal(number, k.number[:]):
		return "", fmt.Errorf("%w: it is by key %X, and the key given is %X",
			ErrSignature, reversed(number), reversed(k.number[:]))
	case !ed25519.Verify(k.public, digest, over):
		return "", fmt.Errorf("%w: it is not the key's signature of this file", ErrSignature)
	}

	comment := strings.TrimPrefix(lines[2], trustedPrefix)

	// The comment is the key's word only once this holds.
	if !ed25519.Verify(k.public, append(bytes.Clone(over), comment...), global) {
		return "", fmt.Errorf("%w: its trusted comment is not signed by the key", ErrSignature)
	}

	return comment, nil
}

// reversed is a key number in the order minisign prints it.
func reversed(number []byte) []byte {
	printed := bytes.Clone(number)

	for low, high := 0, len(printed)-1; low < high; low, high = low+1, high-1 {
		printed[low], printed[high] = printed[high], printed[low]
	}

	return printed
}
