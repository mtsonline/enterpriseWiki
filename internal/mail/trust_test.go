package mail

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestMailTLSTrust: a mail server whose certificate comes from an own
// authority is reached when the authority is on the trust list core.mail,
// or – without a list – in the CA setting; never without either. A list
// with entries wins over the setting.
func TestMailTLSTrust(t *testing.T) {
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	caTpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Mail CA"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, _ := x509.CreateCertificate(rand.Reader, caTpl, caTpl, caKey.Public(), caKey)
	ca, _ := x509.ParseCertificate(caDER)
	srvKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	srvTpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "localhost"}, DNSNames: []string{"localhost"},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	srvDER, _ := x509.CreateCertificate(rand.Reader, srvTpl, ca, srvKey.Public(), caKey)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{srvDER}, PrivateKey: srvKey}}, MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	defer srv.Close()
	addr := srv.Listener.Addr().String()
	caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}))
	withCA := func() *x509.CertPool {
		p := x509.NewCertPool()
		p.AddCert(ca)
		return p
	}
	otherKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	otherTpl := *caTpl
	otherTpl.SerialNumber = big.NewInt(3)
	otherDER, _ := x509.CreateCertificate(rand.Reader, &otherTpl, &otherTpl, otherKey.Public(), otherKey)
	otherPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: otherDER}))
	handshake := func(trust func(context.Context) (*x509.CertPool, error), ca string) error {
		cfg, err := mailTLS(context.Background(), trust, "localhost", ca, false)
		if err != nil {
			return err
		}
		c, err := tls.Dial("tcp", addr, cfg)
		if err == nil {
			_ = c.Close()
		}
		return err
	}
	list := func(p *x509.CertPool) func(context.Context) (*x509.CertPool, error) {
		return func(context.Context) (*x509.CertPool, error) { return p, nil }
	}
	if err := handshake(list(nil), ""); err == nil {
		t.Fatal("reached without the authority")
	}
	if err := handshake(list(withCA()), ""); err != nil {
		t.Fatalf("with the authority on the list: %v", err)
	}
	if err := handshake(list(nil), caPEM); err != nil {
		t.Fatalf("with the authority in the setting and an empty list: %v", err)
	}
	// a list with entries counts, the setting not
	if err := handshake(list(x509.NewCertPool()), caPEM); err == nil {
		t.Fatal("the setting counted although the list has entries")
	}
	if err := handshake(list(withCA()), otherPEM); err != nil {
		t.Fatalf("the list did not win over the setting: %v", err)
	}
}
