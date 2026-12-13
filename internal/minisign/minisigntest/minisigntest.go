// Package minisigntest makes minisign keys and signatures for tests: a
// publisher that signs as minisign does.
package minisigntest

import (
	"crypto/ed25519"
	"encoding/base64"
	"slices"
	"testing"

	"github.com/forkcloser/hermetic/internal/minisign"
)

// Signer is a publisher's key pair.
type Signer struct {
	number  [8]byte
	public  ed25519.PublicKey
	private ed25519.PrivateKey
}

// New makes a key pair.
func New(t *testing.T) Signer {
	t.Helper()

	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	return Signer{number: [8]byte{1, 2, 3, 4, 5, 6, 7, 8}, public: public, private: private}
}

// Key is the public key, as a manifest holds it.
func (s Signer) Key() string {
	return base64.StdEncoding.EncodeToString(append(append([]byte("Ed"), s.number[:]...), s.public...))
}

// Sign is the content of a signature file for a file's content.
func (s Signer) Sign(content []byte) []byte {
	const comment = "signed in a test"

	hashed := minisign.Hash()
	hashed.Write(content)

	over := ed25519.Sign(s.private, hashed.Sum(nil))
	global := ed25519.Sign(s.private, slices.Concat(over, []byte(comment)))

	return []byte("untrusted comment: a test's signature\n" +
		base64.StdEncoding.EncodeToString(append(append([]byte("ED"), s.number[:]...), over...)) + "\n" +
		"trusted comment: " + comment + "\n" +
		base64.StdEncoding.EncodeToString(global) + "\n")
}
