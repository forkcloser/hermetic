package minisign_test

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/forkcloser/hermetic/internal/minisign"
)

// signer is a key pair, and signs as minisign does.
type signer struct {
	number  [8]byte
	public  ed25519.PublicKey
	private ed25519.PrivateKey
}

func newSigner(t *testing.T, number byte) signer {
	t.Helper()

	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	return signer{number: [8]byte{number, 2, 3, 4, 5, 6, 7, 8}, public: public, private: private}
}

func (s signer) key() string {
	return base64.StdEncoding.EncodeToString(append(append([]byte("Ed"), s.number[:]...), s.public...))
}

func sum(content string) []byte {
	hashed := minisign.Hash()
	hashed.Write([]byte(content))

	return hashed.Sum(nil)
}

// sign writes a signature file for content, naming an algorithm.
func (s signer) sign(algorithm, content, comment string) string {
	message := sum(content)
	if algorithm == "Ed" {
		message = []byte(content)
	}

	over := ed25519.Sign(s.private, message)
	global := ed25519.Sign(s.private, slices.Concat(over, []byte(comment)))

	return "untrusted comment: anything\n" +
		base64.StdEncoding.EncodeToString(append(append([]byte(algorithm), s.number[:]...), over...)) + "\n" +
		"trusted comment: " + comment + "\n" +
		base64.StdEncoding.EncodeToString(global) + "\n"
}

func TestVerify(t *testing.T) {
	t.Parallel()

	publisher, other := newSigner(t, 1), newSigner(t, 9)

	key, err := minisign.ParseKey(publisher.key())
	if err != nil {
		t.Fatal(err)
	}

	const content, comment = "the file", "timestamp:1700000000\tfile:the file"

	signature := publisher.sign("ED", content, comment)

	if said, err := key.Verify([]byte(signature), sum(content)); err != nil || said != comment {
		t.Errorf("a signature that holds: %q, %v; want %q", said, err, comment)
	}

	if said, err := key.Verify(
		[]byte(strings.ReplaceAll(signature, "\n", "\r\n")),
		sum(content),
	); err != nil ||
		said != comment {
		t.Errorf("a signature with Windows line ends: %q, %v", said, err)
	}

	sameNumber := other
	sameNumber.number = publisher.number

	lines := strings.Split(signature, "\n")
	commentChanged := strings.Join([]string{lines[0], lines[1], "trusted comment: another", lines[3], ""}, "\n")

	for name, refused := range map[string]struct {
		signature, content, says string
	}{
		"another file":             {signature, "another file", "not the key's signature of this file"},
		"a signature of another":   {publisher.sign("ED", "another file", comment), content, "not the key's signature of this file"},
		"another key":              {other.sign("ED", content, comment), content, "is by key 0807060504030209"},
		"another key, same number": {sameNumber.sign("ED", content, comment), content, "not the key's signature"},
		"a comment changed":        {commentChanged, content, "trusted comment is not signed"},
		"the file itself signed":   {publisher.sign("Ed", content, comment), content, "not its digest"},
		"an unknown algorithm":     {publisher.sign("XX", content, comment), content, "not minisign's"},
		"three lines":              {strings.Join(lines[:3], "\n"), content, "four lines"},
		"no signature":             {"untrusted comment: x\n!!\ntrusted comment: y\n!!\n", content, "second line"},
		"nothing":                  {"", content, "four lines"},
	} {
		said, err := key.Verify([]byte(refused.signature), sum(refused.content))
		if !errors.Is(err, minisign.ErrSignature) || said != "" || !strings.Contains(err.Error(), refused.says) {
			t.Errorf("%s: %q, %v; want refused, saying %q", name, said, err, refused.says)
		}
	}
}

func TestParseKey(t *testing.T) {
	t.Parallel()

	publisher := newSigner(t, 1)

	for name, text := range map[string]string{
		"not base64":        "RW!",
		"too short":         publisher.key()[:40],
		"another algorithm": base64.StdEncoding.EncodeToString(append([]byte("XX"), make([]byte, 40)...)),
		"a secret key":      base64.StdEncoding.EncodeToString(append([]byte("Ed"), make([]byte, 100)...)),
		"empty":             "",
	} {
		if _, err := minisign.ParseKey(text); !errors.Is(err, minisign.ErrKey) {
			t.Errorf("%s: %v; want not a key", name, err)
		}
	}
}

func FuzzVerify(f *testing.F) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		f.Fatal(err)
	}

	publisher := signer{number: [8]byte{1}, public: public, private: private}

	key, err := minisign.ParseKey(publisher.key())
	if err != nil {
		f.Fatal(err)
	}

	f.Add([]byte(publisher.sign("ED", "the file", "a comment")))
	f.Add([]byte("untrusted comment: \n\ntrusted comment: \n\n"))

	digest := sum("another file")

	f.Fuzz(func(t *testing.T, signature []byte) {
		// Nothing the fuzzer writes is this key's signature of that file.
		if said, err := key.Verify(signature, digest); err == nil {
			t.Fatalf("a signature nobody made holds, saying %q", said)
		}
	})
}
