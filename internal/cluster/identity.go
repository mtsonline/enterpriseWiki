// Package cluster is the network between the nodes of one wiki
// (plan-cluster-relay-technik.md, decided by the project owner on
// 13.11.2026): every pair of nodes keeps one connection over TLS 1.3 with
// the hybrid key exchange X25519MLKEM768 and certificates of the cluster's
// own authority on both sides, signed with ML-DSA-65 (NIST FIPS 204). Live
// editing uses it to reach the editors of a document at other nodes.
//
// Nothing here carries the rights of a person: every node checks the
// people of its own connections as before; the cluster only passes on
// what its nodes already allowed.
package cluster

import (
	"crypto"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"time"
)

// Lifetimes of the certificates: the authority lives long, the certificate
// of a node is renewed by the node itself well before it ends.
const (
	caLifetime   = 20 * 365 * 24 * time.Hour
	nodeLifetime = 30 * 24 * time.Hour
	// RenewAfter is when a node asks for a new certificate.
	RenewAfter = 20 * 24 * time.Hour
)

// Signatures are the signature methods of the cluster (NIST FIPS 204, all
// in the Go standard library; decision of the project owner of 26.12.2026:
// selectable in the settings). The authority and the nodes use the same.
var Signatures = map[string]mldsa.Parameters{"ML-DSA-44": mldsa.MLDSA44(), "ML-DSA-65": mldsa.MLDSA65(), "ML-DSA-87": mldsa.MLDSA87()}

// KeyExchanges are the key exchanges the network may use: only hybrid or
// pure post-quantum ones of TLS 1.3, none without ML-KEM.
var KeyExchanges = map[string]tls.CurveID{"X25519MLKEM768": tls.X25519MLKEM768, "SecP256r1MLKEM768": tls.SecP256r1MLKEM768,
	"SecP384r1MLKEM1024": tls.SecP384r1MLKEM1024, "MLKEM1024": tls.MLKEM1024}

// Defaults of the settings (cluster_security).
const (
	DefaultSignature   = "ML-DSA-65"
	DefaultKeyExchange = "X25519MLKEM768"
)

// keyParams are the parameters of the keys of the default signature.
var keyParams = mldsa.MLDSA65()

// CurvesOf turns the names of key exchanges of the settings into those of
// TLS, in their order; unknown names are left out (the settings check
// them), none gives the default.
func CurvesOf(names []string) []tls.CurveID {
	var out []tls.CurveID
	for _, n := range names {
		if c, ok := KeyExchanges[n]; ok {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		out = []tls.CurveID{KeyExchanges[DefaultKeyExchange]}
	}
	return out
}

// SignatureOf names the signature method of a key ("" for none known).
func SignatureOf(params mldsa.Parameters) string {
	for name, p := range Signatures {
		if p == params {
			return name
		}
	}
	return ""
}

// Authority is the certificate authority of one cluster. Its key never
// leaves the wiki's vault; it signs the certificates of the nodes.
type Authority struct {
	Cert *x509.Certificate
	key  *mldsa.PrivateKey
}

// NewKey creates a key for the authority or a node with the default method.
func NewKey() (*mldsa.PrivateKey, error) { return mldsa.GenerateKey(keyParams) }

// NewKeyFor creates a key for the signature method sig (one of Signatures).
func NewKeyFor(sig string) (*mldsa.PrivateKey, error) {
	p, ok := Signatures[sig]
	if !ok {
		return nil, fmt.Errorf("cluster: unknown signature method %q", sig)
	}
	return mldsa.GenerateKey(p)
}

// MarshalKey and ParseKey store a key (PKCS #8).
func MarshalKey(k *mldsa.PrivateKey) ([]byte, error) { return x509.MarshalPKCS8PrivateKey(k) }

// ParseKey reads a key stored with MarshalKey; only keys of the methods
// in Signatures are taken.
func ParseKey(der []byte) (*mldsa.PrivateKey, error) {
	k, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, err
	}
	mk, ok := k.(*mldsa.PrivateKey)
	if !ok || SignatureOf(mk.PublicKey().Parameters()) == "" {
		return nil, errors.New("cluster: the key is no ML-DSA key")
	}
	return mk, nil
}

func serial() (*big.Int, error) {
	return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
}

// NewAuthority creates the authority of a new cluster (default method).
func NewAuthority(name string) (*Authority, error) { return NewAuthorityFor(name, DefaultSignature) }

// NewAuthorityFor creates an authority with the signature method sig.
func NewAuthorityFor(name, sig string) (*Authority, error) {
	key, err := NewKeyFor(sig)
	if err != nil {
		return nil, err
	}
	sn, err := serial()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tpl := &x509.Certificate{
		SerialNumber:          sn,
		Subject:               pkix.Name{CommonName: "ewiki cluster " + name},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(caLifetime),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLenZero:        true, // the authority signs nodes only, never another authority
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, key.Public(), key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &Authority{Cert: cert, key: key}, nil
}

// LoadAuthority puts together an authority from its certificate (DER) and
// its key (PKCS #8); the key must belong to the certificate.
func LoadAuthority(certDER, keyDER []byte) (*Authority, error) {
	cert, err := x509.ParseCertificate(certDER)
	if err != nil {
		return nil, err
	}
	key, err := ParseKey(keyDER)
	if err != nil {
		return nil, err
	}
	if !key.PublicKey().Equal(cert.PublicKey) || !cert.IsCA {
		return nil, errors.New("cluster: the key does not belong to the authority")
	}
	return &Authority{Cert: cert, key: key}, nil
}

// Key returns the key of the authority (to store it in the vault).
func (a *Authority) Key() *mldsa.PrivateKey { return a.key }

// Signature names the signature method of the authority.
func (a *Authority) Signature() string { return SignatureOf(a.key.PublicKey().Parameters()) }

// Issue signs the certificate of node id for its public key: usable as
// client and server of the cluster network, named by its number (the name
// is checked against the list of nodes, not against a host name).
func (a *Authority) Issue(id int64, pub crypto.PublicKey) (*x509.Certificate, error) {
	// the node uses the method of the authority
	pk, ok := pub.(*mldsa.PublicKey)
	if !ok || pk.Parameters() != a.key.PublicKey().Parameters() {
		return nil, fmt.Errorf("cluster: the key of a node must be %s like the authority", a.Signature())
	}
	sn, err := serial()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tpl := &x509.Certificate{
		SerialNumber: sn,
		Subject:      pkix.Name{CommonName: NodeName(id)},
		DNSNames:     []string{NodeName(id)},
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(nodeLifetime),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, a.Cert, pk, a.key)
	if err != nil {
		return nil, err
	}
	return x509.ParseCertificate(der)
}

// NodeName is the name of node id in its certificate.
func NodeName(id int64) string { return "node-" + strconv.FormatInt(id, 10) + ".ewiki-cluster" }

// nodeID reads the number of a node from its certificate (0: none).
func nodeID(c *x509.Certificate) int64 {
	var id int64
	if _, err := fmt.Sscanf(c.Subject.CommonName, "node-%d.ewiki-cluster", &id); err != nil || NodeName(id) != c.Subject.CommonName {
		return 0
	}
	return id
}

// Fingerprint is the SHA-256 of a certificate, as the list of nodes keeps it.
func Fingerprint(c *x509.Certificate) string {
	sum := sha256.Sum256(c.Raw)
	return hex.EncodeToString(sum[:])
}

// Trust decides whether a node may take part: its certificate is valid for
// the cluster and the list of nodes knows it under this number and this
// fingerprint, not revoked.
type Trust func(id int64, fingerprint string) bool

// Identity is what one node needs to speak in the cluster.
type Identity struct {
	ID   int64
	Cert *x509.Certificate
	Key  *mldsa.PrivateKey
	// CAs are the authorities to trust: the current one and, while it is
	// renewed, the one before.
	CAs   []*x509.Certificate
	Trust Trust
	// Curves are the key exchanges allowed now, in order of preference
	// (nil: DefaultKeyExchange); read for every new connection, so that a
	// change of the setting holds for the next connections.
	Curves func() []tls.CurveID
}

// curves are the key exchanges allowed now.
func (n *Identity) curves() []tls.CurveID {
	if n.Curves != nil {
		if c := n.Curves(); len(c) > 0 {
			return c
		}
	}
	return []tls.CurveID{KeyExchanges[DefaultKeyExchange]}
}

// TLS returns the configuration for the connections of the node, as server
// and as client: TLS 1.3 only, the hybrid key exchange only (a peer without
// it gets no connection), certificates of the authority on both sides, and
// every peer checked against the list of nodes (Trust).
func (n *Identity) TLS() *tls.Config {
	pool := x509.NewCertPool()
	for _, c := range n.CAs {
		pool.AddCert(c)
	}
	own := tls.Certificate{Certificate: [][]byte{n.Cert.Raw}, PrivateKey: n.Key, Leaf: n.Cert}
	curves := n.curves()
	verify := func(cs tls.ConnectionState) error {
		if cs.Version != tls.VersionTLS13 || !slices.Contains(curves, cs.CurveID) {
			return errors.New("cluster: only TLS 1.3 with a key exchange the settings allow")
		}
		if len(cs.PeerCertificates) == 0 {
			return errors.New("cluster: the peer has no certificate")
		}
		leaf := cs.PeerCertificates[0]
		opts := x509.VerifyOptions{Roots: pool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
		if _, err := leaf.Verify(opts); err != nil {
			return fmt.Errorf("cluster: certificate of the peer: %w", err)
		}
		id := nodeID(leaf)
		if id == 0 || id == n.ID || n.Trust == nil || !n.Trust(id, Fingerprint(leaf)) {
			return errors.New("cluster: the peer is no node of this cluster")
		}
		return nil
	}
	return &tls.Config{
		MinVersion:       tls.VersionTLS13,
		MaxVersion:       tls.VersionTLS13,
		CurvePreferences: curves,
		Certificates:     []tls.Certificate{own},
		ClientAuth:       tls.RequireAnyClientCert,
		// the chain and the name are checked in VerifyConnection (against
		// the authority and the list of nodes, not a host name)
		InsecureSkipVerify: true, // #nosec G402 -- verified in VerifyConnection with the cluster's own authority
		VerifyConnection:   verify,
	}
}

// PeerID is the number of the node at the other end of a verified connection.
func PeerID(cs tls.ConnectionState) int64 {
	if len(cs.PeerCertificates) == 0 {
		return 0
	}
	return nodeID(cs.PeerCertificates[0])
}
