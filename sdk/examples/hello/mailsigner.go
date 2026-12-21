package main

// The mail signer of the example (manifest mail_signer, serves MailSigner,
// provider grant mail.sign): it signs the part of an outgoing e-mail the
// wiki hands over and returns a detached CMS signature (RFC 5652) with
// SHA-256 and RSA (mail programs such as Outlook do not accept every other
// kind of key for S/MIME). A real signer would use a certificate of a key
// service; the example makes a self-signed certificate for each sender,
// so a receiver sees the signature but does not trust it. It is written
// with the Go standard library only, to show what the wiki expects.
//
// To show the other answers, the local part of the sender decides:
// nocert@… has no certificate, retry@… cannot sign now, forged@… is
// signed with the certificate of another address (the wiki refuses it).

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"math/big"
	"sort"
	"strings"
	"sync"
	"time"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

var (
	oidData          = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}
	oidSignedData    = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 2}
	oidContentType   = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 3}
	oidMessageDigest = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 4}
	oidSigningTime   = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 5}
	oidSHA256        = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 1}
	oidRSAEncryption = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 1}
)

// signerCert is the certificate and key of one sender address.
type signerCert struct {
	cert *x509.Certificate
	key  *rsa.PrivateKey
}

// certs are made once per address while the plugin runs.
var (
	certsMu sync.Mutex
	certs   = map[string]*signerCert{}
)

// certFor returns the self-signed certificate of an address.
func certFor(addr string) (*signerCert, error) {
	certsMu.Lock()
	defer certsMu.Unlock()
	if c, ok := certs[addr]; ok && time.Now().Before(c.cert.NotAfter) {
		return c, nil
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return nil, err
	}
	tpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: addr + " (example plugin)"},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(24 * time.Hour),
		EmailAddresses: []string{addr}, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	c := &signerCert{cert: cert, key: key}
	certs[addr] = c
	return c, nil
}

// SignMail implements pluginv1.MailSignerServer.
func (h *hello) SignMail(_ context.Context, req *pluginv1.SignMailRequest) (*pluginv1.SignMailResponse, error) {
	from := strings.ToLower(req.GetFrom())
	local, _, _ := strings.Cut(from, "@")
	switch local {
	case "nocert":
		return &pluginv1.SignMailResponse{Result: pluginv1.SignMailResponse_RESULT_NO_CERTIFICATE}, nil
	case "retry":
		return &pluginv1.SignMailResponse{Result: pluginv1.SignMailResponse_RESULT_RETRY, Message: "the key service is not reachable (example)"}, nil
	case "forged":
		from = "someone@example.org"
	}
	c, err := certFor(from)
	if err != nil {
		return nil, err
	}
	sig, err := detachedSignature(req.GetContent(), c, time.Now())
	if err != nil {
		return nil, err
	}
	h.signed.Add(1)
	return &pluginv1.SignMailResponse{Result: pluginv1.SignMailResponse_RESULT_SIGNED, Signature: sig}, nil
}

// detachedSignature builds a CMS SignedData over content without the
// content itself: the signed attributes content type, message digest and
// signing time are signed, the certificate travels along.
func detachedSignature(content []byte, c *signerCert, now time.Time) ([]byte, error) {
	digest := sha256.Sum256(content)
	attr := func(typ asn1.ObjectIdentifier, value any) ([]byte, error) {
		v, err := asn1.Marshal(value)
		if err != nil {
			return nil, err
		}
		return asn1.Marshal(struct {
			Type   asn1.ObjectIdentifier
			Values asn1.RawValue
		}{typ, asn1.RawValue{Class: asn1.ClassUniversal, Tag: asn1.TagSet, IsCompound: true, Bytes: v}})
	}
	var attrs [][]byte
	for _, a := range []struct {
		typ   asn1.ObjectIdentifier
		value any
	}{{oidContentType, oidData}, {oidMessageDigest, digest[:]}, {oidSigningTime, now.UTC()}} {
		b, err := attr(a.typ, a.value)
		if err != nil {
			return nil, err
		}
		attrs = append(attrs, b)
	}
	// DER: the elements of a SET OF in the order of their encodings
	sort.Slice(attrs, func(i, j int) bool { return bytes.Compare(attrs[i], attrs[j]) < 0 })
	signedAttrs := bytes.Join(attrs, nil)
	// the signature covers the attributes encoded as a SET (RFC 5652 5.4)
	set, err := asn1.Marshal(asn1.RawValue{Class: asn1.ClassUniversal, Tag: asn1.TagSet, IsCompound: true, Bytes: signedAttrs})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(set)
	signature, err := rsa.SignPKCS1v15(rand.Reader, c.key, crypto.SHA256, sum[:])
	if err != nil {
		return nil, err
	}
	type algorithm struct{ Algorithm asn1.ObjectIdentifier }
	// RSA names its parameters as NULL (RFC 3370)
	type algorithmNull struct {
		Algorithm  asn1.ObjectIdentifier
		Parameters asn1.RawValue
	}
	type issuerAndSerial struct {
		Issuer asn1.RawValue
		Serial *big.Int
	}
	signerInfo, err := asn1.Marshal(struct {
		Version         int
		SID             issuerAndSerial
		DigestAlgorithm algorithm
		SignedAttrs     asn1.RawValue
		SignatureAlg    algorithmNull
		Signature       []byte
	}{1, issuerAndSerial{asn1.RawValue{FullBytes: c.cert.RawIssuer}, c.cert.SerialNumber}, algorithm{oidSHA256},
		asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: signedAttrs},
		algorithmNull{oidRSAEncryption, asn1.NullRawValue}, signature})
	if err != nil {
		return nil, err
	}
	digestAlgs, err := asn1.Marshal(algorithm{oidSHA256})
	if err != nil {
		return nil, err
	}
	signedData, err := asn1.Marshal(struct {
		Version          int
		DigestAlgorithms asn1.RawValue
		EncapContentInfo struct{ Type asn1.ObjectIdentifier }
		Certificates     asn1.RawValue
		SignerInfos      asn1.RawValue
	}{1, asn1.RawValue{Class: asn1.ClassUniversal, Tag: asn1.TagSet, IsCompound: true, Bytes: digestAlgs},
		struct{ Type asn1.ObjectIdentifier }{oidData},
		asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: c.cert.Raw},
		asn1.RawValue{Class: asn1.ClassUniversal, Tag: asn1.TagSet, IsCompound: true, Bytes: signerInfo}})
	if err != nil {
		return nil, err
	}
	return asn1.Marshal(struct {
		Type    asn1.ObjectIdentifier
		Content asn1.RawValue
	}{oidSignedData, asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: signedData}})
}
