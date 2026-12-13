package openpgp_test

import (
	"crypto"
	"errors"
	"io"
	"slices"
	"testing"

	"github.com/forkcloser/hermetic/internal/openpgp"
	"github.com/forkcloser/hermetic/internal/openpgp/openpgptest"
)

// edDSA is a version 4 EdDSA key packet's body up to its key material.
func edDSA(material ...byte) []byte {
	return slices.Concat([]byte{4, 0, 0, 0, 1, 22}, material)
}

func TestAKeyThatEndsInsideItsCurveIsRefused(t *testing.T) {
	t.Parallel()

	signer, err := openpgptest.NewEd25519()
	if err != nil {
		t.Fatal(err)
	}

	// The curve's name is announced as nine octets, and the packet ends
	// before them: alone, and with another key's octets after it.
	for title, block := range map[string][]byte{
		"at the length":      openpgptest.RawKeyBlock(edDSA(9)),
		"one octet after it": openpgptest.RawKeyBlock(edDSA(9, 0x2B)),
		"before another key": openpgptest.RawKeyBlock(edDSA(9, 0x2B), signer.KeyBody()),
		"with no length":     openpgptest.RawKeyBlock(edDSA()),
	} {
		if _, err := openpgp.ParseKeys(block); !errors.Is(err, openpgp.ErrPacket) {
			t.Errorf("%s: ParseKeys = %v; want ErrPacket", title, err)
		}
	}
}

func TestAKeyThatIsNotReadLeavesTheOthersOfItsBlock(t *testing.T) {
	t.Parallel()

	signer, err := openpgptest.NewEd25519()
	if err != nil {
		t.Fatal(err)
	}

	// Ed448's name where Ed25519's is read, and a key of version 3.
	other := edDSA(3, 0x2B, 0x65, 0x71, 0, 0)
	old := []byte{3, 0, 0, 0, 1, 0, 0, 1, 0, 0}

	keys, err := openpgp.ParseKeys(openpgptest.RawKeyBlock(other, old, signer.KeyBody()))
	if err != nil || len(keys) != 2 {
		t.Fatalf("ParseKeys = %d keys, %v; want the key that is not read and the one that is", len(keys), err)
	}

	signature, err := signer.SignDetached([]byte(artifact), crypto.SHA512, openpgptest.Detached{})
	if err != nil {
		t.Fatal(err)
	}

	got, err := openpgp.VerifyDetached(openpgp.Bytes([]byte(artifact)), signature, keys)
	if err != nil || string(got) != signer.Fingerprint() {
		t.Errorf("VerifyDetached = %s, %v; want %s", got, err, signer.Fingerprint())
	}
}

func TestTheContentIsReadOnceHoweverManySignatures(t *testing.T) {
	t.Parallel()

	signers := make([]*openpgptest.Signer, 3)
	blocks := make([]*openpgptest.Signer, 0, len(signers))

	for index := range signers {
		signer, err := openpgptest.NewEd25519()
		if err != nil {
			t.Fatal(err)
		}

		signers[index] = signer
		blocks = append(blocks, signer)
	}

	keys, err := openpgp.ParseKeys(openpgptest.KeyBlock(blocks...))
	if err != nil {
		t.Fatal(err)
	}

	// A packet that names no issuer is tried against every key: version 4, of
	// a binary document, EdDSA, SHA-512, no subpacket, and two integers.
	anonymous := []byte{4, 0, 22, 10, 0, 0, 0, 0, 0xAB, 0xCD, 0, 1, 1, 0, 1, 1}

	bodies := make([][]byte, 0, 64)
	for range 63 {
		bodies = append(bodies, anonymous)
	}

	valid, err := signers[2].SignDetached([]byte(artifact), crypto.SHA512, openpgptest.Detached{OldHeader: true})
	if err != nil {
		t.Fatal(err)
	}

	// An old header is one octet and a length of two.
	bodies = append(bodies, valid[3:])

	read := 0
	content := func(into io.Writer) error {
		read++

		_, failed := into.Write([]byte(artifact))

		return failed
	}

	got, err := openpgp.VerifyDetached(content, openpgptest.RawSignature(bodies...), keys)
	if err != nil || string(got) != signers[2].Fingerprint() {
		t.Fatalf("VerifyDetached = %s, %v; want %s", got, err, signers[2].Fingerprint())
	}

	if read != 1 {
		t.Errorf("the content was read %d times for 64 signatures of one digest and 3 keys; want once", read)
	}

	// One more is more than a file holds, whatever it holds.
	if _, err = openpgp.VerifyDetached(
		content, openpgptest.RawSignature(append(bodies, anonymous)...), keys,
	); !errors.Is(err, openpgp.ErrPacket) || read != 1 {
		t.Errorf("65 signatures: %v after %d reads; want ErrPacket and no read", err, read)
	}

	failing := io.ErrUnexpectedEOF
	read = 0

	_, err = openpgp.VerifyDetached(func(io.Writer) error {
		read++

		return failing
	}, openpgptest.RawSignature(bodies...), keys)
	if !errors.Is(err, failing) || read != 1 {
		t.Errorf("content that cannot be read: %v after %d reads; want its error after one", err, read)
	}
}

func TestASubpacketOfTwoOctetsOfLengthIsRead(t *testing.T) {
	t.Parallel()

	signer, err := openpgptest.NewEd25519()
	if err != nil {
		t.Fatal(err)
	}

	keys, err := openpgp.ParseKeys(signer.PublicKeyBlock())
	if err != nil {
		t.Fatal(err)
	}

	signed, err := signer.SignDetached([]byte(artifact), crypto.SHA256, openpgptest.Detached{OldHeader: true})
	if err != nil {
		t.Fatal(err)
	}

	// The body: four octets, the hashed area under its length, the unhashed
	// one under its own, and the rest. The unhashed area is not signed, so a
	// notation of 8,384 octets is added to it: the shortest whose length
	// opens with 224, which a packet's length reads as partial.
	body := signed[3:]
	hashedEnd := 6 + int(body[4])<<8 + int(body[5])
	unhashed := body[hashedEnd+2 : hashedEnd+2+int(body[hashedEnd])<<8+int(body[hashedEnd+1])]
	rest := body[hashedEnd+2+len(unhashed):]

	notation := append([]byte{0xE0, 0x00, 100}, make([]byte, 8383)...)
	area := slices.Concat(unhashed, notation)
	grown := slices.Concat(body[:hashedEnd], []byte{byte(len(area) >> 8), byte(len(area))}, area, rest)

	got, err := openpgp.VerifyDetached(openpgp.Bytes([]byte(artifact)), openpgptest.RawSignature(grown), keys)
	if err != nil || string(got) != signer.Fingerprint() {
		t.Errorf("VerifyDetached = %s, %v; want %s", got, err, signer.Fingerprint())
	}
}

// A key is its maker's, and a check with it costs what its length does: one
// longer than anybody makes is kept and not read.
func TestAnRSAKeyLongerThanAnyoneMakesIsNotRead(t *testing.T) {
	t.Parallel()

	const bits = 8193

	modulus := make([]byte, (bits+7)/8)
	modulus[0], modulus[len(modulus)-1] = 1, 1

	// Version 4, RSA, a modulus under its length in bits, and 65537.
	body := slices.Concat([]byte{4, 0, 0, 0, 1, 1, byte(bits >> 8), byte(bits & 0xFF)}, modulus, []byte{0, 17, 1, 0, 1})

	keys, err := openpgp.ParseKeys(openpgptest.RawKeyBlock(body))
	if err != nil || len(keys) != 1 {
		t.Fatalf("ParseKeys = %d keys, %v; want the key, kept", len(keys), err)
	}

	// A signature that names no issuer, of RSA and SHA-512.
	anonymous := []byte{4, 0, 1, 10, 0, 0, 0, 0, 0xAB, 0xCD, 0, 1, 1}

	_, err = openpgp.VerifyDetached(openpgp.Bytes([]byte(artifact)), openpgptest.RawSignature(anonymous), keys)
	if !errors.Is(err, openpgp.ErrUnsupported) {
		t.Errorf("VerifyDetached against it: %v; want ErrUnsupported", err)
	}
}
