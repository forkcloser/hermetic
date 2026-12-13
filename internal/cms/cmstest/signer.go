// Package cmstest makes the material the cms tests need: a chain of fresh
// certificates (a root, an intermediate, a code-signing leaf) and detached
// CMS signatures made with the leaf, in the shapes vendors publish (signed
// attributes, or a signature over the content alone); and a timestamp
// authority, which dates such a signature as RFC 3161 has it.
package cmstest

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1" // #nosec G505 -- RFC 2634's form names a certificate by its SHA-1.
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"fmt"
	"math/big"
	"time"
)

// The sizes and names the chain is made with.
const (
	rsaKeyBits         = 2048
	rsaExponent        = 65537
	testOrganization   = "Test"
	longFormLengthMask = 0x7f
)

// Chain is a root, an intermediate and a leaf, with the leaf's key.
type Chain struct {
	Root         *x509.Certificate
	Intermediate *x509.Certificate
	Leaf         *x509.Certificate
	key          crypto.Signer
	rsa          bool
}

// Options shape the chain.
type Options struct {
	// RSA keys the leaf with RSA (the vendors' usual) rather than ECDSA P-256.
	RSA bool
	// NoCodeSigning leaves the code-signing purpose off the leaf.
	NoCodeSigning bool
	// Subject is the leaf's subject; "CN=Test Signer,O=Test" when empty.
	Subject pkix.Name
	// NotAfter is the leaf's expiry; a year from now when zero.
	NotAfter time.Time
	// Timestamping makes the leaf an authority's: for timestamping, and not
	// for code signing.
	Timestamping bool
}

// NewChain makes a fresh chain.
func NewChain(opts Options) (*Chain, error) {
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("root key: %w", err)
	}

	intermediateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("intermediate key: %w", err)
	}

	var leafKey crypto.Signer

	if opts.RSA {
		leafKey, err = rsa.GenerateKey(rand.Reader, rsaKeyBits)
	} else {
		leafKey, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	}

	if err != nil {
		return nil, fmt.Errorf("leaf key: %w", err)
	}

	now := time.Now()

	rootTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test Root", Organization: []string{testOrganization}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(10 * 365 * 24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}

	root, err := selfSigned(rootTemplate, rootKey)
	if err != nil {
		return nil, err
	}

	usage := x509.ExtKeyUsageCodeSigning
	if opts.Timestamping {
		usage = x509.ExtKeyUsageTimeStamping
	}

	intermediateTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: "Test Intermediate", Organization: []string{testOrganization}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(5 * 365 * 24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{usage},
	}

	intermediate, err := issue(intermediateTemplate, root, intermediateKey.Public(), rootKey)
	if err != nil {
		return nil, err
	}

	subject := opts.Subject
	if subject.CommonName == "" {
		subject = pkix.Name{CommonName: "Test Signer", Organization: []string{testOrganization}}
	}

	notAfter := opts.NotAfter
	if notAfter.IsZero() {
		notAfter = now.Add(365 * 24 * time.Hour)
	}

	leafTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(3),
		Subject:      subject,
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		SubjectKeyId: []byte{3, 3, 3, 3},
	}

	if !opts.NoCodeSigning {
		leafTemplate.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning}
	}

	if opts.Timestamping {
		leafTemplate.ExtKeyUsage = []x509.ExtKeyUsage{usage}
	}

	leaf, err := issue(leafTemplate, intermediate, leafKey.Public(), intermediateKey)
	if err != nil {
		return nil, err
	}

	return &Chain{Root: root, Intermediate: intermediate, Leaf: leaf, key: leafKey, rsa: opts.RSA}, nil
}

func selfSigned(template *x509.Certificate, key *ecdsa.PrivateKey) (*x509.Certificate, error) {
	return issue(template, template, key.Public(), key)
}

func issue(
	template, parent *x509.Certificate,
	public crypto.PublicKey,
	signer crypto.Signer,
) (*x509.Certificate, error) {
	der, err := x509.CreateCertificate(rand.Reader, template, parent, public, signer)
	if err != nil {
		return nil, fmt.Errorf("issuing %s: %w", template.Subject.CommonName, err)
	}

	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", template.Subject.CommonName, err)
	}

	return cert, nil
}

// SignOptions shape a signature.
type SignOptions struct {
	// NoAttributes signs the content itself rather than signed attributes.
	NoAttributes bool
	// OmitRoot leaves the root out of the carried certificates.
	OmitRoot bool
	// OmitIntermediate leaves the intermediate out, breaking the chain.
	OmitIntermediate bool
	// WrongDigest writes a message-digest attribute for other content.
	WrongDigest bool
	// BySubjectKeyID identifies the signer by subject key identifier
	// (SignerInfo version 3) rather than by issuer and serial.
	BySubjectKeyID bool
	// Stamp, when set, is given the signature made and returns a timestamp
	// token of it, which the signature then carries: [Chain.Stamp], of an
	// authority's chain.
	Stamp func(signature []byte) ([]byte, error)
	// Signers is how many times the signer is written; once when zero.
	Signers int
	// Carry is certificates carried beside the chain's.
	Carry []*x509.Certificate
}

// LongRSA is a certificate for an RSA key of a length, which nobody holds: its
// modulus is made up, and no signature by it verifies.
func LongRSA(bits int) (*x509.Certificate, error) {
	issuer, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("issuer key: %w", err)
	}

	modulus := new(big.Int).Lsh(big.NewInt(1), uint(bits-1)) // #nosec G115 -- a test's length.
	modulus.SetBit(modulus, 0, 1)

	template := &x509.Certificate{
		SerialNumber: big.NewInt(9),
		Subject:      pkix.Name{CommonName: "Test Long Key", Organization: []string{testOrganization}},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}

	return issue(template, template, &rsa.PublicKey{N: modulus, E: rsaExponent}, issuer)
}

// StampOptions shape a timestamp.
type StampOptions struct {
	// At is the time stated.
	At time.Time
	// OfAnother states the time of another signature than the one given.
	OfAnother bool
	// SHA1 names the authority's certificate by its SHA-1, as RFC 2634 has it,
	// rather than by its SHA-256.
	SHA1 bool
	// AnotherCertificate names another certificate than the authority's;
	// NoCertificate names none.
	AnotherCertificate, NoCertificate bool
}

// The identifiers the signer writes.
//
//nolint:gochecknoglobals // immutable identifiers.
var (
	oidSignedData        = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 2}
	oidData              = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}
	oidAttrContentType   = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 3}
	oidAttrMessageDigest = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 4}
	oidSHA256            = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 1}
	oidRSAEncryption     = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 1}
	oidECDSAWithSHA256   = asn1.ObjectIdentifier{1, 2, 840, 10045, 4, 3, 2}
	oidTSTInfo           = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 16, 1, 4}
	oidAttrTimestamp     = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 16, 2, 14}
	oidAttrSigningCert   = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 16, 2, 12}
	oidAttrSigningCertV2 = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 16, 2, 47}
	oidTestPolicy        = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 99999, 1}
)

// What a timestamp states, and how it names its signer's certificate.
type imprint struct {
	HashAlgorithm pkix.AlgorithmIdentifier
	HashedMessage []byte
}

type statement struct {
	Version        int
	Policy         asn1.ObjectIdentifier
	MessageImprint imprint
	SerialNumber   *big.Int
	GenTime        time.Time `asn1:"generalized"`
}

type certID struct {
	CertHash []byte
}

type signingCertificate struct {
	Certs []certID
}

type attribute struct {
	Type   asn1.ObjectIdentifier
	Values []asn1.RawValue `asn1:"set"`
}

type issuerAndSerial struct {
	Issuer       asn1.RawValue
	SerialNumber *big.Int
}

type signerInfo struct {
	Version            int
	SID                asn1.RawValue
	DigestAlgorithm    pkix.AlgorithmIdentifier
	SignedAttrs        asn1.RawValue `asn1:"optional,tag:0"`
	SignatureAlgorithm pkix.AlgorithmIdentifier
	Signature          []byte
	UnsignedAttrs      asn1.RawValue `asn1:"optional,tag:1"`
}

type encapsulatedContentInfo struct {
	ContentType asn1.ObjectIdentifier
	Content     []byte `asn1:"explicit,optional,omitempty,tag:0"`
}

type signedData struct {
	Version          int
	DigestAlgorithms []pkix.AlgorithmIdentifier `asn1:"set"`
	EncapContentInfo encapsulatedContentInfo
	Certificates     asn1.RawValue `asn1:"optional,tag:0"`
	SignerInfos      []signerInfo  `asn1:"set"`
}

type contentInfo struct {
	ContentType asn1.ObjectIdentifier
	Content     asn1.RawValue `asn1:"explicit,tag:0"`
}

// Sign makes a detached SignedData over content, SHA-256 throughout, with
// the leaf: ECDSA as ecdsa-with-SHA256, RSA as rsaEncryption beside a
// sha256 digest algorithm, the pair openssl cms writes.
func (c *Chain) Sign(content []byte, opts SignOptions) ([]byte, error) {
	return c.signedData(oidData, content, nil, nil, opts)
}

// Stamp makes a timestamp token of a signature, with the leaf: a SignedData
// that carries what it states, the signature's digest and a time, and names
// the leaf among its signed attributes.
func (c *Chain) Stamp(signature []byte, opts StampOptions) ([]byte, error) {
	if opts.OfAnother {
		signature = append(bytes.Clone(signature), '!')
	}

	covered := sha256.Sum256(signature)

	stated, err := asn1.Marshal(statement{
		Version: 1, Policy: oidTestPolicy, SerialNumber: big.NewInt(1), GenTime: opts.At.UTC().Truncate(time.Second),
		MessageImprint: imprint{
			HashAlgorithm: pkix.AlgorithmIdentifier{Algorithm: oidSHA256, Parameters: asn1.NullRawValue},
			HashedMessage: covered[:],
		},
	})
	if err != nil {
		return nil, fmt.Errorf("TSTInfo: %w", err)
	}

	named := c.Leaf.Raw
	if opts.AnotherCertificate {
		named = c.Intermediate.Raw
	}

	var extra []attribute

	switch sum := sha256.Sum256(named); {
	case opts.NoCertificate:
	case opts.SHA1:
		// #nosec G401 -- RFC 2634's form names a certificate by its SHA-1.
		old := sha1.Sum(named)
		extra = []attribute{{
			Type:   oidAttrSigningCert,
			Values: []asn1.RawValue{mustMarshal(signingCertificate{Certs: []certID{{CertHash: old[:]}}})},
		}}
	default:
		extra = []attribute{{
			Type:   oidAttrSigningCertV2,
			Values: []asn1.RawValue{mustMarshal(signingCertificate{Certs: []certID{{CertHash: sum[:]}}})},
		}}
	}

	return c.signedData(oidTSTInfo, stated, stated, extra, SignOptions{})
}

// signedData makes a SignedData over content of a type, which it carries when
// carried is set, with attributes signed beside the two CMS requires.
func (c *Chain) signedData(
	contentType asn1.ObjectIdentifier,
	content, carried []byte,
	extra []attribute,
	opts SignOptions,
) ([]byte, error) {
	digest := sha256.Sum256(content)
	if opts.WrongDigest {
		digest = sha256.Sum256(append(content, '!'))
	}

	toSign := content

	var attrs asn1.RawValue

	if !opts.NoAttributes {
		set, err := asn1.MarshalWithParams(append([]attribute{
			{Type: oidAttrContentType, Values: []asn1.RawValue{mustMarshal(contentType)}},
			{Type: oidAttrMessageDigest, Values: []asn1.RawValue{mustMarshal(digest[:])}},
		}, extra...), "set")
		if err != nil {
			return nil, fmt.Errorf("attributes: %w", err)
		}

		toSign = set
		attrs = implicit(0, set)
	}

	hashed := sha256.Sum256(toSign)

	signature, err := c.key.Sign(nil, hashed[:], crypto.SHA256)
	if err != nil {
		return nil, fmt.Errorf("signing: %w", err)
	}

	sigAlg := pkix.AlgorithmIdentifier{Algorithm: oidECDSAWithSHA256}
	if c.rsa {
		sigAlg = pkix.AlgorithmIdentifier{Algorithm: oidRSAEncryption, Parameters: asn1.NullRawValue}
	}

	info := signerInfo{
		Version: 1,
		SID: mustMarshal(
			issuerAndSerial{Issuer: asn1.RawValue{FullBytes: c.Leaf.RawIssuer}, SerialNumber: c.Leaf.SerialNumber},
		),
		DigestAlgorithm:    pkix.AlgorithmIdentifier{Algorithm: oidSHA256, Parameters: asn1.NullRawValue},
		SignedAttrs:        attrs,
		SignatureAlgorithm: sigAlg,
		Signature:          signature,
	}

	if opts.BySubjectKeyID {
		info.Version = 3
		info.SID = asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, Bytes: c.Leaf.SubjectKeyId}
	}

	if opts.Stamp != nil {
		if info.UnsignedAttrs, err = stamped(opts.Stamp, signature); err != nil {
			return nil, err
		}
	}

	certs := c.carried(opts)

	infos := []signerInfo{info}
	for len(infos) < opts.Signers {
		infos = append(infos, info)
	}

	signed := signedData{
		Version:          info.Version,
		DigestAlgorithms: []pkix.AlgorithmIdentifier{{Algorithm: oidSHA256, Parameters: asn1.NullRawValue}},
		EncapContentInfo: encapsulatedContentInfo{ContentType: contentType, Content: carried},
		Certificates:     asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: certs},
		SignerInfos:      infos,
	}

	body, err := asn1.Marshal(signed)
	if err != nil {
		return nil, fmt.Errorf("SignedData: %w", err)
	}

	out, err := asn1.Marshal(
		contentInfo{
			ContentType: oidSignedData,
			Content:     asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: body},
		},
	)
	if err != nil {
		return nil, fmt.Errorf("ContentInfo: %w", err)
	}

	return out, nil
}

// carried is the certificates a signature carries, one after the other.
func (c *Chain) carried(opts SignOptions) []byte {
	certs := bytes.Clone(c.Leaf.Raw)

	if !opts.OmitIntermediate {
		certs = append(certs, c.Intermediate.Raw...)
	}

	if !opts.OmitRoot {
		certs = append(certs, c.Root.Raw...)
	}

	for _, more := range opts.Carry {
		certs = append(certs, more.Raw...)
	}

	return certs
}

// stamped is the unsigned attributes of a signature that carries a timestamp
// token of itself.
func stamped(stamp func([]byte) ([]byte, error), signature []byte) (asn1.RawValue, error) {
	token, err := stamp(signature)
	if err != nil {
		return asn1.RawValue{}, err
	}

	set, err := asn1.MarshalWithParams([]attribute{
		{Type: oidAttrTimestamp, Values: []asn1.RawValue{{FullBytes: token}}},
	}, "set")
	if err != nil {
		return asn1.RawValue{}, fmt.Errorf("unsigned attributes: %w", err)
	}

	return implicit(1, set), nil
}

// implicit is a SET's elements under a context tag: [n] IMPLICIT SET OF.
func implicit(tag int, set []byte) asn1.RawValue {
	elements := set[2:]

	if set[1]&0x80 != 0 {
		// A long-form length: the header is longer than two bytes.
		elements = set[2+int(set[1]&longFormLengthMask):]
	}

	return asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: tag, IsCompound: true, Bytes: elements}
}

func mustMarshal(v any) asn1.RawValue {
	der, err := asn1.Marshal(v)
	if err != nil {
		panic(err)
	}

	return asn1.RawValue{FullBytes: der}
}

// CertsOnly is a certs-only SignedData (the .p7c a CA publishes) carrying
// the given certificates.
func CertsOnly(certs ...*x509.Certificate) ([]byte, error) {
	var raw []byte
	for _, cert := range certs {
		raw = append(raw, cert.Raw...)
	}

	body, err := asn1.Marshal(signedData{
		Version:          1,
		DigestAlgorithms: []pkix.AlgorithmIdentifier{},
		EncapContentInfo: encapsulatedContentInfo{ContentType: oidData},
		Certificates:     asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: raw},
		SignerInfos:      []signerInfo{},
	})
	if err != nil {
		return nil, fmt.Errorf("SignedData: %w", err)
	}

	out, err := asn1.Marshal(
		contentInfo{
			ContentType: oidSignedData,
			Content:     asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: body},
		},
	)
	if err != nil {
		return nil, fmt.Errorf("ContentInfo: %w", err)
	}

	return out, nil
}
