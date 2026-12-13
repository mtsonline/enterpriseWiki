package keys

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// testAuthority makes a CA certificate and key.
func testAuthority(t *testing.T, name string) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, k.Public(), k)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	return c, k
}

// TestRevocationListChecks: only a list the issuer signed and that is
// current counts; anything else is "unknown", never "good"; a list larger
// than the bound is refused.
func TestRevocationListChecks(t *testing.T) {
	ca, caKey := testAuthority(t, "CA")
	other, otherKey := testAuthority(t, "Other")
	var signer *x509.Certificate
	var signerKey *ecdsa.PrivateKey
	next := time.Now().Add(time.Hour)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		der, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{Number: big.NewInt(1), ThisUpdate: time.Now().Add(-2 * time.Hour), NextUpdate: next}, signer, signerKey)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		_, _ = w.Write(der)
	}))
	defer srv.Close()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(42), Subject: pkix.Name{CommonName: "a@example.com"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), CRLDistributionPoints: []string{srv.URL + "/crl", "ftp://example.com/crl"}}
	der, _ := x509.CreateCertificate(rand.Reader, tpl, ca, k.Public(), caKey)
	cert, _ := x509.ParseCertificate(der)
	rc := RevocationChecker{Client: srv.Client(), MaxBytes: 1 << 20}
	ctx := context.Background()
	signer, signerKey = ca, caKey
	if r := rc.Check(ctx, cert, ca, time.Now()); r.Status != RevocationGood {
		t.Fatalf("a current list of the issuer: %+v", r)
	}
	signer, signerKey = other, otherKey
	if r := rc.Check(ctx, cert, ca, time.Now()); r.Status != RevocationUnknown {
		t.Fatalf("a list signed by another authority: %+v", r)
	}
	signer, signerKey, next = ca, caKey, time.Now().Add(-time.Minute)
	if r := rc.Check(ctx, cert, ca, time.Now()); r.Status != RevocationUnknown {
		t.Fatalf("an out-of-date list: %+v", r)
	}
	next = time.Now().Add(time.Hour)
	rc.MaxBytes = 10
	if r := rc.Check(ctx, cert, ca, time.Now()); r.Status != RevocationUnknown {
		t.Fatalf("a list above the bound: %+v", r)
	}
	if r := rc.Check(ctx, cert, nil, time.Now()); r.Status != RevocationUnknown {
		t.Fatalf("without the issuer: %+v", r)
	}
}
