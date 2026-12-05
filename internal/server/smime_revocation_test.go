package server_test

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ocsp"

	"github.com/mtsonline/enterprisewiki/internal/mail"
)

// revocationCA serves the revocation list and the OCSP answers of a test
// authority over HTTP (a real server in the test, as the wiki meets it).
type revocationCA struct {
	*testCA
	mu      sync.Mutex
	revoked map[string]time.Time // serial (decimal) -> when
	broken  bool                 // answer 500 (the authority is down)
	srv     *httptest.Server
}

func newRevocationCA(t *testing.T) *revocationCA {
	t.Helper()
	r := &revocationCA{testCA: newTestCA(t), revoked: map[string]time.Time{}}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.broken {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		now := time.Now()
		switch req.URL.Path {
		case "/crl":
			tpl := &x509.RevocationList{Number: big.NewInt(now.UnixNano()), ThisUpdate: now.Add(-time.Minute), NextUpdate: now.Add(12 * time.Hour)}
			for s, at := range r.revoked {
				n, _ := new(big.Int).SetString(s, 10)
				tpl.RevokedCertificateEntries = append(tpl.RevokedCertificateEntries, x509.RevocationListEntry{SerialNumber: n, RevocationTime: at})
			}
			der, err := x509.CreateRevocationList(rand.Reader, tpl, r.cert, r.key)
			if err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			_, _ = w.Write(der)
		case "/ocsp":
			b, _ := io.ReadAll(req.Body)
			q, err := ocsp.ParseRequest(b)
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			tpl := ocsp.Response{Status: ocsp.Good, SerialNumber: q.SerialNumber, ThisUpdate: now.Add(-time.Minute), NextUpdate: now.Add(12 * time.Hour)}
			if at, ok := r.revoked[q.SerialNumber.String()]; ok {
				tpl.Status, tpl.RevokedAt = ocsp.Revoked, at
			}
			der, err := ocsp.CreateResponse(r.cert, r.cert, tpl, r.key)
			if err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			_, _ = w.Write(der)
		default:
			http.NotFound(w, req)
		}
	}))
	t.Cleanup(r.srv.Close)
	return r
}

// issueWith issues a sender certificate naming a revocation list and/or an
// OCSP server of the test authority.
func (r *revocationCA) issueWith(t *testing.T, email string, crl, ocspServer bool) (*x509.Certificate, crypto.Signer) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sn, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tpl := &x509.Certificate{SerialNumber: sn, Subject: pkix.Name{CommonName: email}, EmailAddresses: []string{email},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(365 * 24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection}}
	if crl {
		tpl.CRLDistributionPoints = []string{r.srv.URL + "/crl"}
	}
	if ocspServer {
		tpl.OCSPServer = []string{r.srv.URL + "/ocsp"}
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, r.cert, k.Public(), r.key)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	return c, k
}

func (r *revocationCA) revoke(c *x509.Certificate) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.revoked[c.SerialNumber.String()] = time.Now().Add(-time.Minute).Truncate(time.Second)
}

// TestSMIMERevocation (key management K2c): the wiki asks the issuer
// whether a certificate was revoked – its revocation list, else its OCSP
// server – only at internal addresses when allowed; a revoked certificate
// signs no more, is red in the inventory and is announced once; a later
// failure to check never makes it valid again.
func TestSMIMERevocation(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	// the senders of the wiki: certificates of the organisation must match one
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"mail": map[string]any{"from": "wiki@example.com",
		"allowed_from": []string{"crl@example.com", "ocsp@example.com", "none@example.com"}}}, nil, 200)
	ca := newRevocationCA(t)
	const base = "/api/v1/x/signature.smime"
	type cert struct {
		ID         int64  `json:"id"`
		Revocation string `json:"revocation"`
		Source     string `json:"revocation_source"`
	}
	upload := func(c *x509.Certificate, k crypto.Signer) cert {
		t.Helper()
		var x cert
		admin.must("POST", base+"/certs", map[string]any{"scope": "org", "file": ca.p12(t, c, k, "p"), "password": "p"}, &x, 201)
		return x
	}
	check := func(id int64) cert {
		t.Helper()
		var x cert
		admin.must("POST", base+"/certs/"+itoa(id)+"/revocation", nil, &x, 200)
		return x
	}
	settings := func(private bool) {
		t.Helper()
		admin.must("PUT", base+"/settings", map[string]any{"mail_signing": true, "on_expired": "unsigned", "personal": true, "seal_evidence": false,
			"revocation_private": private}, nil, 200)
	}
	byCRL, byCRLKey := ca.issueWith(t, "crl@example.com", true, false)
	byOCSP, byOCSPKey := ca.issueWith(t, "ocsp@example.com", false, true)
	none, noneKey := ca.issueWith(t, "none@example.com", false, false)
	c1, c2, c3 := upload(byCRL, byCRLKey), upload(byOCSP, byOCSPKey), upload(none, noneKey)
	if c1.Revocation != "unknown" {
		t.Fatalf("before any check: %+v", c1)
	}
	// the test authority is at 127.0.0.1: blocked unless allowed
	if x := check(c1.ID); x.Revocation != "unknown" {
		t.Fatalf("an internal address was asked without the setting: %+v", x)
	}
	settings(true)
	if x := check(c1.ID); x.Revocation != "good" || x.Source != "crl" {
		t.Fatalf("revocation list: %+v", x)
	}
	if x := check(c2.ID); x.Revocation != "good" || x.Source != "ocsp" {
		t.Fatalf("OCSP: %+v", x)
	}
	if x := check(c3.ID); x.Revocation != "unknown" {
		t.Fatalf("a certificate without revocation data: %+v", x)
	}
	// revoked: found by the background job, no more signing, red,
	// announced once (to the administrators)
	ca.revoke(byCRL)
	ca.revoke(byOCSP)
	if _, err := e.app.DB.Exec(ctx, `UPDATE plugin_smime_certs SET revocation_next = NULL`); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Workers.RunOnce(ctx, "signature.smime.revocation"); err != nil {
		t.Fatal(err)
	}
	get := func(id int64) cert {
		t.Helper()
		var x cert
		admin.must("GET", base+"/certs/"+itoa(id), nil, &x, 200)
		return x
	}
	if x := get(c1.ID); x.Revocation != "revoked" {
		t.Fatalf("revoked in the list: %+v", x)
	}
	if x := get(c2.ID); x.Revocation != "revoked" {
		t.Fatalf("revoked by OCSP: %+v", x)
	}
	var n int
	_ = e.app.DB.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE kind='signature.smime.expiry'`).Scan(&n)
	if n != 2 {
		t.Fatalf("notices about the revocations: %d", n)
	}
	before := n
	if _, err := e.app.DB.Exec(ctx, `UPDATE plugin_smime_certs SET revocation_next = NULL`); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Workers.RunOnce(ctx, "signature.smime.revocation"); err != nil {
		t.Fatal(err)
	}
	_ = e.app.DB.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE kind='signature.smime.expiry'`).Scan(&n)
	if n != before {
		t.Fatal("the revocation was announced again")
	}
	// the authority is down: still revoked
	ca.mu.Lock()
	ca.broken = true
	ca.mu.Unlock()
	if x := check(c1.ID); x.Revocation != "revoked" {
		t.Fatalf("a failed check made a revoked certificate valid: %+v", x)
	}
	// it signs no more: an e-mail from its address goes out unsigned, one
	// from the address of a certificate that was not revoked is signed
	mails := &capture{}
	e.app.Mail.SetTransport(mails)
	for _, from := range []string{"crl@example.com", "none@example.com"} {
		if _, err := e.app.Mail.Enqueue(ctx, e.app.DB, mail.Message{From: from, To: []string{"to-" + from}, Subject: "Hello", Text: "Hello"}); err != nil {
			t.Fatal(err)
		}
	}
	e.flushMail(t)
	if signerEmails(t, mails.lastTo(t, "to-crl@example.com")) != nil {
		t.Fatal("a revoked certificate still signs")
	}
	if got := signerEmails(t, mails.lastTo(t, "to-none@example.com")); len(got) != 1 {
		t.Fatalf("the certificate that was not revoked does not sign: %v", got)
	}
	var inv struct {
		Items []struct {
			ID    string `json:"id"`
			Light string `json:"light"`
		} `json:"items"`
	}
	admin.must("GET", "/api/v1/admin/keys", nil, &inv, 200)
	red := 0
	for _, it := range inv.Items {
		if it.Light == "red" {
			red++
		}
	}
	if red < 2 {
		t.Fatalf("revoked certificates are not red: %+v", inv.Items)
	}
}
