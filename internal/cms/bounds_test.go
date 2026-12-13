package cms_test

import (
	"crypto/x509"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/forkcloser/hermetic/internal/cms"
	"github.com/forkcloser/hermetic/internal/cms/cmstest"
)

// A signature is written by whoever serves it: what it costs to refuse is
// bounded, however much it holds.
func TestWhatASignatureHoldsIsBounded(t *testing.T) {
	t.Parallel()

	made := chain(t, cmstest.Options{})
	pin := cms.Fingerprint(made.Root)

	read := 0
	counted := func(into io.Writer) error {
		read++

		_, err := into.Write(content)

		return err
	}

	// Eight signers, none of which signed this content: each is tried, and
	// the content is read once for the digest they all name.
	_, err := cms.Verify(
		counted,
		sign(t, made, cmstest.SignOptions{Signers: 8, WrongDigest: true}),
		nil,
		pin,
		time.Now(),
	)
	if !errors.Is(err, cms.ErrSignature) || read != 1 {
		t.Errorf("eight signers: %v after %d reads of the content; want ErrSignature after one", err, read)
	}

	if _, err = cms.Verify(
		cms.Bytes(content), sign(t, made, cmstest.SignOptions{Signers: 8}), nil, pin, time.Now(),
	); err != nil {
		t.Errorf("eight signers that signed: %v", err)
	}

	read = 0

	_, err = cms.Verify(counted, sign(t, made, cmstest.SignOptions{Signers: 9}), nil, pin, time.Now())
	if !errors.Is(err, cms.ErrShape) || read != 0 {
		t.Errorf("nine signers: %v after %d reads; want ErrShape and none", err, read)
	}

	long, err := cmstest.LongRSA(8193)
	if err != nil {
		t.Fatal(err)
	}

	carrying := sign(t, made, cmstest.SignOptions{Carry: []*x509.Certificate{long}})
	if _, err = cms.Verify(cms.Bytes(content), carrying, nil, pin, time.Now()); !errors.Is(err, cms.ErrShape) {
		t.Errorf("a carried certificate with an RSA key of 8193 bits: %v; want ErrShape", err)
	}

	signature := sign(t, made, cmstest.SignOptions{OmitRoot: true})
	given := []*x509.Certificate{made.Root, long}

	if _, err = cms.Verify(cms.Bytes(content), signature, given, pin, time.Now()); !errors.Is(err, cms.ErrShape) {
		t.Errorf("a certificate given with an RSA key of 8193 bits: %v; want ErrShape", err)
	}
}
