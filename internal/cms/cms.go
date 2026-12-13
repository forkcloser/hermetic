// Package cms verifies a detached CMS signature (RFC 5652 SignedData, the
// PKCS#7 shape vendors publish beside a download) over content, against an
// X.509 chain that ends at a root the caller pins by its SHA-256 fingerprint.
// The standard library has the X.509 half; this package carries the ASN.1
// shape of SignedData and the signed-attributes rules, and nothing else.
//
// What a successful verification means: one signer of the signature holds a
// certificate that chains, through the certificates the signature carries,
// to the pinned root, found by its fingerprint among the roots the caller
// supplies and the certificates the signature carries, never in the system's
// store (which differs by platform, and whose code-signing roots Go's macOS
// verifier refuses); that certificate is for code signing and valid at the
// given time; the signed attributes, when present, name the content's digest
// and the signature covers them, or the signature covers the content itself.
//
// A certificate lasts a year or three, and what it signed is used for longer.
// [VerifyDated] holds the certificate to the time the signature was made
// instead, as a timestamp authority the caller pins the same way dated it (RFC
// 3161): the signature then holds for as long as the authority is believed.
package cms

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"slices"
	"strings"
	"time"
)

// Content writes the bytes a signature is over into a digest. It is called once
// for each digest the signers name, and must write the same bytes each time.
type Content func(into io.Writer) error

// Bytes is content held in memory.
func Bytes(data []byte) Content {
	return func(into io.Writer) error {
		_, err := into.Write(data)

		return err //nolint:wrapcheck // a digest's Write does not fail.
	}
}

// What a signature may hold. Whoever serves it writes it, and each signer, each
// certificate and each bit of a key is work for whoever checks it.
const (
	maxSigners      = 8
	maxCertificates = 64
	maxRSABits      = 8192
)

// digested is the content with its digests, each computed once: a signature
// names a digest for each signer, and the content is not read again for any.
type digested struct {
	content Content
	sums    map[crypto.Hash][]byte
	// failed is why the content could not be read; it is not read again.
	failed error
}

// by is the content's digest under a hash.
func (d *digested) by(hash crypto.Hash) ([]byte, error) {
	if d.failed != nil {
		return nil, d.failed
	}

	if sum, held := d.sums[hash]; held {
		return sum, nil
	}

	digest := hash.New()
	if err := d.content(digest); err != nil {
		d.failed = fmt.Errorf("reading what is signed: %w", err)

		return nil, d.failed
	}

	if d.sums == nil {
		d.sums = map[crypto.Hash][]byte{}
	}

	d.sums[hash] = digest.Sum(nil)

	return d.sums[hash], nil
}

// checkKeys refuses certificates in a number, or with an RSA key of a length,
// that nobody issues and that somebody pays to check.
func checkKeys(certs []*x509.Certificate) error {
	if len(certs) > maxCertificates {
		return fmt.Errorf("%w: %d certificates, and %d are read at most", ErrShape, len(certs), maxCertificates)
	}

	for _, cert := range certs {
		if key, isRSA := cert.PublicKey.(*rsa.PublicKey); isRSA && key.N.BitLen() > maxRSABits {
			return fmt.Errorf("%w: a certificate with an RSA key of %d bits, and %d are read at most",
				ErrShape, key.N.BitLen(), maxRSABits)
		}
	}

	return nil
}

// Verified is what a signature vouched for.
type Verified struct {
	// Signer is the certificate whose key made the signature.
	Signer *x509.Certificate
	// Root is the pinned root the signer's chain ends at.
	Root *x509.Certificate
	// Dated is when a pinned authority says the signature was made, the time
	// the signer's certificate was held to; zero when it was held to the time
	// given.
	Dated time.Time
}

// Authority is who is trusted to say when a signature was made: a timestamp
// authority, under a root pinned as a signer's is.
type Authority struct {
	// Roots are certificates the caller supplies; the pinned one may be among
	// them, or among those the timestamp carries.
	Roots []*x509.Certificate
	// Fingerprint is the SHA-256 of the root pinned, in hexadecimal.
	Fingerprint string
}

var (
	// ErrShape is a signature that is not a CMS SignedData.
	ErrShape = errors.New("not a CMS SignedData signature")
	// ErrSignature is a signature that does not verify over the content.
	ErrSignature = errors.New("the signature does not verify over the content")
	// ErrChain is a signer whose certificate does not chain to the pinned root.
	ErrChain = errors.New("the signer's certificate does not chain to the pinned root")
	// ErrFingerprint is a root fingerprint that is not a SHA-256.
	ErrFingerprint = errors.New("the root fingerprint must be 64 hex digits")
	// ErrTimestamp is a signature that no pinned authority dated: it carries
	// no timestamp, or none that holds.
	ErrTimestamp = errors.New("no timestamp of the signature holds")
)

// The object identifiers the shape uses.
//
//nolint:gochecknoglobals // immutable identifiers.
var (
	oidSignedData        = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 2}
	oidData              = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}
	oidAttrContentType   = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 3}
	oidAttrMessageDigest = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 4}
	oidSHA256            = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 1}
	oidSHA384            = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 2}
	oidSHA512            = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 3}
	oidRSAEncryption     = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 1}
	oidRSAPSS            = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 10}
	oidSHA256WithRSA     = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 11}
	oidSHA384WithRSA     = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 12}
	oidSHA512WithRSA     = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 13}
	oidECDSAWithSHA256   = asn1.ObjectIdentifier{1, 2, 840, 10045, 4, 3, 2}
	oidECDSAWithSHA384   = asn1.ObjectIdentifier{1, 2, 840, 10045, 4, 3, 3}
	oidECDSAWithSHA512   = asn1.ObjectIdentifier{1, 2, 840, 10045, 4, 3, 4}
	oidECPublicKey       = asn1.ObjectIdentifier{1, 2, 840, 10045, 2, 1}
)

// The ASN.1 shapes of RFC 5652, as encoding/asn1 reads them.
type contentInfo struct {
	ContentType asn1.ObjectIdentifier
	Content     asn1.RawValue `asn1:"explicit,tag:0"`
}

type signedData struct {
	Version          int
	DigestAlgorithms []pkix.AlgorithmIdentifier `asn1:"set"`
	EncapContentInfo encapsulatedContentInfo
	Certificates     asn1.RawValue `asn1:"optional,tag:0"`
	CRLs             asn1.RawValue `asn1:"optional,tag:1"`
	SignerInfos      []signerInfo  `asn1:"set"`
}

type encapsulatedContentInfo struct {
	ContentType asn1.ObjectIdentifier
	Content     []byte `asn1:"explicit,optional,tag:0"`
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

type issuerAndSerial struct {
	Issuer       asn1.RawValue
	SerialNumber *big.Int
}

type attribute struct {
	Type   asn1.ObjectIdentifier
	Values asn1.RawValue `asn1:"set"`
}

// Verify checks that signature, a DER ContentInfo carrying a SignedData
// detached from content, signs content, and that a verified signer's
// certificate chains at the time now to the root whose SHA-256 fingerprint
// is rootFingerprint (hex, case and colons aside), the root being one of
// roots or one of the certificates the signature carries.
func Verify(
	content Content,
	signature []byte,
	roots []*x509.Certificate,
	rootFingerprint string,
	now time.Time,
) (Verified, error) {
	return verifyAt(content, signature, roots, rootFingerprint, nil, now)
}

// VerifyDated checks what [Verify] does, but for the time: the signer's
// certificate must chain at the time the signature was made, which a timestamp
// the signature carries states, and which the authority pinned vouches for. A
// signature that carries no timestamp that holds is refused, and so is a
// timestamp later than now.
func VerifyDated(
	content Content,
	signature []byte,
	roots []*x509.Certificate,
	rootFingerprint string,
	authority Authority,
	now time.Time,
) (Verified, error) {
	pin, err := parseFingerprint(authority.Fingerprint)
	if err != nil {
		return Verified{}, err
	}

	return verifyAt(content, signature, roots, rootFingerprint, &dating{roots: authority.Roots, pin: pin}, now)
}

// verifyAt is [Verify], or [VerifyDated] when dated says who dates.
func verifyAt(
	content Content,
	signature []byte,
	roots []*x509.Certificate,
	rootFingerprint string,
	dated *dating,
	now time.Time,
) (Verified, error) {
	pin, err := parseFingerprint(rootFingerprint)
	if err != nil {
		return Verified{}, err
	}

	signed, certs, err := parse(signature, oidData)
	if err != nil {
		return Verified{}, err
	}

	read := &digested{content: content}

	if err = checkKeys(roots); err != nil {
		return Verified{}, err
	}

	if carried := signed.EncapContentInfo.Content; len(carried) != 0 {
		given, err := read.by(crypto.SHA256)
		if err != nil {
			return Verified{}, err
		}

		if sum := sha256.Sum256(carried); !bytes.Equal(sum[:], given) {
			return Verified{}, fmt.Errorf(
				"%w: the signature carries content that is not the content given", ErrSignature,
			)
		}
	}

	var failures []error

	for _, info := range signed.SignerInfos {
		verified, err := verifySigner(info, read, anchored{certs: certs, roots: roots, pin: pin}, dated, now)
		if err == nil {
			return verified, nil
		}

		failures = append(failures, err)
	}

	if len(failures) == 0 {
		return Verified{}, fmt.Errorf("%w: no signer", ErrShape)
	}

	return Verified{}, errors.Join(failures...)
}

// parseFingerprint reads a SHA-256 fingerprint as a pin writes it.
func parseFingerprint(text string) ([sha256.Size]byte, error) {
	var pin [sha256.Size]byte

	clean := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(text), ":", ""))

	raw, err := hex.DecodeString(clean)
	if err != nil || len(raw) != sha256.Size {
		return pin, fmt.Errorf("%w: %q", ErrFingerprint, text)
	}

	copy(pin[:], raw)

	return pin, nil
}

// parse reads the ContentInfo of a SignedData over content of a type, and the
// certificates it carries.
func parse(signature []byte, contentType asn1.ObjectIdentifier) (signedData, []*x509.Certificate, error) {
	var info contentInfo

	rest, err := asn1.Unmarshal(signature, &info)
	if err != nil || len(rest) != 0 {
		return signedData{}, nil, fmt.Errorf("%w: %w", ErrShape, orTrailing(err))
	}

	if !info.ContentType.Equal(oidSignedData) {
		return signedData{}, nil, fmt.Errorf("%w: content type %s", ErrShape, info.ContentType)
	}

	var signed signedData

	rest, err = asn1.Unmarshal(info.Content.Bytes, &signed)
	if err != nil || len(rest) != 0 {
		return signedData{}, nil, fmt.Errorf("%w: SignedData: %w", ErrShape, orTrailing(err))
	}

	if !signed.EncapContentInfo.ContentType.Equal(contentType) {
		return signedData{}, nil, fmt.Errorf(
			"%w: encapsulated content type %s",
			ErrShape,
			signed.EncapContentInfo.ContentType,
		)
	}

	if len(signed.SignerInfos) > maxSigners {
		return signedData{}, nil, fmt.Errorf("%w: %d signers, and %d are read at most",
			ErrShape, len(signed.SignerInfos), maxSigners)
	}

	var certs []*x509.Certificate

	if len(signed.Certificates.Bytes) != 0 {
		certs, err = x509.ParseCertificates(signed.Certificates.Bytes)
		if err != nil {
			return signedData{}, nil, fmt.Errorf("%w: certificates: %w", ErrShape, err)
		}

		if err = checkKeys(certs); err != nil {
			return signedData{}, nil, err
		}
	}

	return signed, certs, nil
}

var errTrailing = errors.New("trailing bytes")

func orTrailing(err error) error {
	if err != nil {
		return err
	}

	return errTrailing
}

// anchored is what a signer's chain is built from: the certificates a
// signature carries, those the caller supplies, and the fingerprint of the one
// trusted.
type anchored struct {
	certs, roots []*x509.Certificate
	pin          [sha256.Size]byte
}

// verifySigner verifies one SignerInfo: its certificate is found among the
// carried ones, the signature verifies over the signed attributes (which
// then name the content's digest) or over the content, and the certificate
// chains to the pinned root, at the time given or at the time an authority
// dated the signature.
func verifySigner(
	info signerInfo,
	content *digested,
	trust anchored,
	dated *dating,
	now time.Time,
) (Verified, error) {
	signer, _, err := signedBy(info, content, trust.certs, oidData)
	if err != nil {
		return Verified{}, err
	}

	// Absent extended key usage means "any" to x509; a code-signing
	// certificate says so, and a signature by one that does not is not the
	// vendor's release signature.
	if !slices.Contains(signer.ExtKeyUsage, x509.ExtKeyUsageCodeSigning) &&
		!slices.Contains(signer.ExtKeyUsage, x509.ExtKeyUsageAny) {
		return Verified{}, fmt.Errorf("%w: the signer's certificate is not for code signing", ErrChain)
	}

	verified := Verified{Signer: signer}
	held := now

	if dated != nil {
		if verified.Dated, err = dated.of(info, now); err != nil {
			return Verified{}, err
		}

		held = verified.Dated
	}

	if verified.Root, err = chainTo(signer, trust, held, x509.ExtKeyUsageCodeSigning); err != nil {
		return Verified{}, err
	}

	return verified, nil
}

// signedBy verifies a SignerInfo's signature over content of a type, and
// returns the carried certificate whose key made it, with the attributes
// signed, when there are any. It says nothing of whose the certificate is.
func signedBy(
	info signerInfo,
	content *digested,
	certs []*x509.Certificate,
	contentType asn1.ObjectIdentifier,
) (*x509.Certificate, []attribute, error) {
	signer, err := findSigner(info, certs)
	if err != nil {
		return nil, nil, err
	}

	algorithm, hash, err := signatureAlgorithm(info)
	if err != nil {
		return nil, nil, err
	}

	digest, err := content.by(hash)
	if err != nil {
		return nil, nil, err
	}

	if len(info.SignedAttrs.Bytes) == 0 {
		return signer, nil, checkDigest(signer, algorithm, hash, digest, info.Signature)
	}

	attrs, err := checkSignedAttributes(info.SignedAttrs, digest, contentType)
	if err != nil {
		return nil, nil, err
	}

	// The attributes are signed as a SET (tag 0x31), carried as [0]
	// IMPLICIT: the same bytes under the other tag.
	signed := append([]byte{asn1.TagSet | 0x20}, info.SignedAttrs.FullBytes[1:]...)

	if err := signer.CheckSignature(algorithm, signed, info.Signature); err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrSignature, err)
	}

	return signer, attrs, nil
}

// checkDigest verifies a signature of the content itself from the content's
// digest, which is all of it that is at hand: x509 verifies over the bytes
// signed, and these are never held whole.
func checkDigest(
	signer *x509.Certificate,
	algorithm x509.SignatureAlgorithm,
	hash crypto.Hash,
	digest, signature []byte,
) error {
	held := false

	switch public := signer.PublicKey.(type) {
	case *rsa.PublicKey:
		if slices.Contains(
			[]x509.SignatureAlgorithm{x509.SHA256WithRSA, x509.SHA384WithRSA, x509.SHA512WithRSA},
			algorithm,
		) {
			held = rsa.VerifyPKCS1v15(public, hash, digest, signature) == nil
		}

		if slices.Contains(
			[]x509.SignatureAlgorithm{x509.SHA256WithRSAPSS, x509.SHA384WithRSAPSS, x509.SHA512WithRSAPSS}, algorithm,
		) {
			held = rsa.VerifyPSS(public, hash, digest, signature,
				&rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash}) == nil
		}
	case *ecdsa.PublicKey:
		if slices.Contains(
			[]x509.SignatureAlgorithm{x509.ECDSAWithSHA256, x509.ECDSAWithSHA384, x509.ECDSAWithSHA512}, algorithm,
		) {
			held = ecdsa.VerifyASN1(public, digest, signature)
		}
	default:
	}

	if !held {
		return fmt.Errorf("%w: not the signer's key's, under %s", ErrSignature, algorithm)
	}

	return nil
}

// findSigner is the carried certificate the SignerInfo names, by issuer and
// serial (version 1) or by subject key identifier (version 3).
func findSigner(info signerInfo, certs []*x509.Certificate) (*x509.Certificate, error) {
	if info.SID.Class == asn1.ClassContextSpecific && info.SID.Tag == 0 {
		for _, cert := range certs {
			if bytes.Equal(cert.SubjectKeyId, info.SID.Bytes) {
				return cert, nil
			}
		}

		return nil, fmt.Errorf("%w: no carried certificate has the signer's subject key identifier", ErrChain)
	}

	var sid issuerAndSerial
	if _, err := asn1.Unmarshal(info.SID.FullBytes, &sid); err != nil {
		return nil, fmt.Errorf("%w: signer identifier: %w", ErrShape, err)
	}

	for _, cert := range certs {
		if cert.SerialNumber.Cmp(sid.SerialNumber) == 0 && bytes.Equal(cert.RawIssuer, sid.Issuer.FullBytes) {
			return cert, nil
		}
	}

	return nil, fmt.Errorf("%w: no carried certificate has the signer's issuer and serial", ErrChain)
}

// signatureAlgorithm maps the SignerInfo's algorithm identifiers to what
// x509 verifies with, and to the hash the message digest attribute uses.
func signatureAlgorithm(info signerInfo) (x509.SignatureAlgorithm, crypto.Hash, error) {
	hash, err := digestHash(info.DigestAlgorithm.Algorithm)
	if err != nil {
		return x509.UnknownSignatureAlgorithm, 0, err
	}

	sig := info.SignatureAlgorithm.Algorithm

	switch {
	case sig.Equal(oidSHA256WithRSA):
		return x509.SHA256WithRSA, crypto.SHA256, nil
	case sig.Equal(oidSHA384WithRSA):
		return x509.SHA384WithRSA, crypto.SHA384, nil
	case sig.Equal(oidSHA512WithRSA):
		return x509.SHA512WithRSA, crypto.SHA512, nil
	case sig.Equal(oidECDSAWithSHA256):
		return x509.ECDSAWithSHA256, crypto.SHA256, nil
	case sig.Equal(oidECDSAWithSHA384):
		return x509.ECDSAWithSHA384, crypto.SHA384, nil
	case sig.Equal(oidECDSAWithSHA512):
		return x509.ECDSAWithSHA512, crypto.SHA512, nil
	case sig.Equal(oidRSAEncryption), sig.Equal(oidECPublicKey):
		// The signature algorithm names the key alone; the digest algorithm
		// says the hash (what openssl cms writes).
		return pairedAlgorithm(hash, sig.Equal(oidRSAEncryption), false)
	case sig.Equal(oidRSAPSS):
		return pairedAlgorithm(hash, true, true)
	default:
		return x509.UnknownSignatureAlgorithm, 0, fmt.Errorf("%w: signature algorithm %s", ErrShape, sig)
	}
}

// digestHash maps a digest algorithm identifier to its hash.
func digestHash(oid asn1.ObjectIdentifier) (crypto.Hash, error) {
	switch {
	case oid.Equal(oidSHA256):
		return crypto.SHA256, nil
	case oid.Equal(oidSHA384):
		return crypto.SHA384, nil
	case oid.Equal(oidSHA512):
		return crypto.SHA512, nil
	default:
		return 0, fmt.Errorf("%w: digest algorithm %s", ErrShape, oid)
	}
}

// pairedAlgorithm is the x509 algorithm for a key kind and a hash.
func pairedAlgorithm(hash crypto.Hash, isRSA, pss bool) (x509.SignatureAlgorithm, crypto.Hash, error) {
	table := map[crypto.Hash][3]x509.SignatureAlgorithm{
		crypto.SHA256: {x509.ECDSAWithSHA256, x509.SHA256WithRSA, x509.SHA256WithRSAPSS},
		crypto.SHA384: {x509.ECDSAWithSHA384, x509.SHA384WithRSA, x509.SHA384WithRSAPSS},
		crypto.SHA512: {x509.ECDSAWithSHA512, x509.SHA512WithRSA, x509.SHA512WithRSAPSS},
	}

	row, known := table[hash]
	if !known {
		return x509.UnknownSignatureAlgorithm, 0, fmt.Errorf("%w: no signature algorithm for the digest", ErrShape)
	}

	switch {
	case pss:
		return row[2], hash, nil
	case isRSA:
		return row[1], hash, nil
	default:
		return row[0], hash, nil
	}
}

// readAttributes reads attributes carried as [n] IMPLICIT SET OF Attribute: the
// same bytes as a SET, under another tag.
func readAttributes(raw asn1.RawValue) ([]attribute, error) {
	var attrs []attribute

	set := append([]byte{asn1.TagSet | 0x20}, raw.FullBytes[1:]...)

	rest, err := asn1.UnmarshalWithParams(set, &attrs, "set")
	if err != nil || len(rest) != 0 {
		return nil, fmt.Errorf("%w: attributes: %w", ErrShape, orTrailing(err))
	}

	return attrs, nil
}

// checkSignedAttributes holds the signed attributes to RFC 5652 11.1 and
// 11.2: a content-type naming the content's and a message-digest equal to the
// content's digest under the signer's digest algorithm. It returns them all.
func checkSignedAttributes(raw asn1.RawValue, digest []byte, wanted asn1.ObjectIdentifier) ([]attribute, error) {
	attrs, err := readAttributes(raw)
	if err != nil {
		return nil, err
	}

	var contentType asn1.ObjectIdentifier

	var messageDigest []byte

	for _, attr := range attrs {
		switch {
		case attr.Type.Equal(oidAttrContentType):
			if _, attrErr := asn1.Unmarshal(attr.Values.Bytes, &contentType); attrErr != nil {
				return nil, fmt.Errorf("%w: content-type attribute: %w", ErrShape, attrErr)
			}
		case attr.Type.Equal(oidAttrMessageDigest):
			if _, attrErr := asn1.Unmarshal(attr.Values.Bytes, &messageDigest); attrErr != nil {
				return nil, fmt.Errorf("%w: message-digest attribute: %w", ErrShape, attrErr)
			}
		}
	}

	if !contentType.Equal(wanted) {
		return nil, fmt.Errorf("%w: the signed attributes do not name %s as the content type", ErrSignature, wanted)
	}

	if !bytes.Equal(messageDigest, digest) {
		return nil, fmt.Errorf("%w: the signed message digest is not the content's", ErrSignature)
	}

	return attrs, nil
}

// chainTo verifies a certificate's chain, for a usage at a time, to the pinned
// root: the certificates with that fingerprint among the roots given and the
// carried ones are the only trust anchors, the other carried ones the
// intermediates.
func chainTo(
	signer *x509.Certificate,
	trust anchored,
	held time.Time,
	usage x509.ExtKeyUsage,
) (*x509.Certificate, error) {
	intermediates := x509.NewCertPool()
	anchors := x509.NewCertPool()
	pinned := 0

	for _, cert := range slices.Concat(trust.roots, trust.certs) {
		switch {
		case sha256.Sum256(cert.Raw) == trust.pin:
			anchors.AddCert(cert)

			pinned++
		case !cert.Equal(signer):
			intermediates.AddCert(cert)
		}
	}

	if pinned == 0 {
		return nil, fmt.Errorf("%w: no certificate with the pinned fingerprint among the roots given"+
			" and the certificates the signature carries", ErrChain)
	}

	chains, err := signer.Verify(x509.VerifyOptions{
		Intermediates: intermediates,
		Roots:         anchors,
		CurrentTime:   held,
		KeyUsages:     []x509.ExtKeyUsage{usage},
	})
	if err != nil {
		return nil, fmt.Errorf("%w: at %s: %w", ErrChain, held.UTC().Format(time.RFC3339), err)
	}

	return chains[0][len(chains[0])-1], nil
}

// ParseCertificates reads certificates as a CA publishes them: PEM blocks, a
// DER certificate or concatenation, or a certs-only PKCS#7 (.p7c).
func ParseCertificates(data []byte) ([]*x509.Certificate, error) {
	var certs []*x509.Certificate

	rest := data

	for {
		block, after := pem.Decode(rest)
		if block == nil {
			break
		}

		rest = after

		if block.Type != "CERTIFICATE" {
			continue
		}

		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%w: PEM certificate: %w", ErrShape, err)
		}

		certs = append(certs, cert)
	}

	if len(certs) > 0 {
		return certs, nil
	}

	if parsed, err := x509.ParseCertificates(data); err == nil && len(parsed) > 0 {
		return parsed, nil
	}

	_, certs, err := parse(data, oidData)
	if err != nil {
		return nil, fmt.Errorf("%w: neither PEM, DER certificates nor a certs-only PKCS#7", ErrShape)
	}

	if len(certs) == 0 {
		return nil, fmt.Errorf("%w: the PKCS#7 carries no certificate", ErrShape)
	}

	return certs, nil
}

// Fingerprint is a certificate's SHA-256 fingerprint as a pin writes it.
func Fingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)

	return hex.EncodeToString(sum[:])
}
