package server_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"encoding/xml"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/crewjam/saml"
	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/secrets"
)

// TestSAMLKeyRenewal: the key pair of the SAML service provider is RSA-3072
// for a year; a successor is published in the metadata before it is used;
// after the switch an identity provider that still encrypts for the old
// certificate keeps working (the previous pair decrypts); the worker
// prepares before the expiry and switches after the time of publication.
func TestSAMLKeyRenewal(t *testing.T) {
	e := setupWith(t, func(c *config.Config) { c.Secrets.Mode = "pq" })
	ctx := t.Context()
	f := newFakeSAML(t, e, map[string]any{"attr_username": "uid"})
	admin := e.client()
	admin.login("admin", adminPW)
	type pair struct {
		Algorithm   string    `json:"algorithm"`
		Fingerprint string    `json:"fingerprint"`
		Expires     time.Time `json:"expires"`
	}
	type state struct {
		Current, Next, Previous *pair
	}
	var st state
	admin.must("GET", "/api/v1/x/auth.shib/sp-keys", nil, &st, 200)
	if st.Current == nil || st.Current.Algorithm != "RSA-3072" || st.Next != nil || st.Previous != nil {
		t.Fatalf("first key pair: %+v", st)
	}
	if d := time.Until(st.Current.Expires); d < 390*24*time.Hour || d > 400*24*time.Hour {
		t.Fatalf("valid for about a year: %v", d)
	}
	first := st.Current.Fingerprint
	metadata := func() *saml.EntityDescriptor {
		t.Helper()
		res, err := http.Get(e.srv.URL + "/api/v1/x/auth.shib/metadata")
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("metadata: %v", err)
		}
		b, _ := io.ReadAll(res.Body)
		md := &saml.EntityDescriptor{}
		if err := xml.Unmarshal(b, md); err != nil {
			t.Fatal(err)
		}
		return md
	}
	certsInMetadata := func() int {
		t.Helper()
		md := metadata()
		seen := map[string]bool{}
		for _, kd := range md.SPSSODescriptors[0].KeyDescriptors {
			for _, c := range kd.KeyInfo.X509Data.X509Certificates {
				seen[c.Data] = true
			}
		}
		return len(seen)
	}
	if n := certsInMetadata(); n != 1 {
		t.Fatalf("certificates in the metadata: %d", n)
	}
	// prepare: published next to the current one, not used yet
	admin.must("POST", "/api/v1/x/auth.shib/sp-keys/next", nil, &st, 201)
	if st.Next == nil || st.Current.Fingerprint != first || certsInMetadata() != 2 {
		t.Fatalf("prepared: %+v", st)
	}
	next := st.Next.Fingerprint
	// the IdP reads the metadata again within the time of publication: it
	// knows both certificates and still encrypts for the first (the old one)
	*f.spMD = *metadata()
	// switch: the IdP checks the requests with the new certificate and still
	// encrypts for the old one – the previous pair decrypts
	admin.must("POST", "/api/v1/x/auth.shib/sp-keys/switch", nil, &st, 200)
	if st.Current.Fingerprint != next || st.Previous == nil || st.Previous.Fingerprint != first || st.Next != nil {
		t.Fatalf("switched: %+v", st)
	}
	if code := admin.do("POST", "/api/v1/x/auth.shib/sp-keys/switch", nil, nil); code != 409 {
		t.Fatalf("switch without a prepared pair: %d", code)
	}
	if loc := f.login(t, e, e.client(), "/"); loc != "/" {
		t.Fatalf("sign-in with the old certificate after the switch: %s", loc)
	}
	// all keys are versions of auth.shib/sp in the key store, sealed and
	// each bound to its row: the switch only changed the references
	var curID, prevID int64
	if err := e.app.DB.QueryRow(ctx, `SELECT key_id, prev_key_id FROM plugin_shib_sp WHERE id=1`).Scan(&curID, &prevID); err != nil {
		t.Fatal(err)
	}
	var prevSealed []byte
	for _, id := range []int64{curID, prevID} {
		var name string
		var private []byte
		if err := e.app.DB.QueryRow(ctx, `SELECT name, private FROM keys WHERE id=$1`, id).Scan(&name, &private); err != nil {
			t.Fatal(err)
		}
		if name != "auth.shib/sp" || !strings.HasPrefix(string(private), "ews1:q:") {
			t.Fatalf("key %d: %s %.30q", id, name, private)
		}
		if id == prevID {
			prevSealed = private
		}
	}
	if _, err := e.app.Instance.Secrets.Open(prevSealed, secrets.AAD("keys", fmt.Sprint(curID))); err == nil {
		t.Fatal("the previous key opens at the place of the current one")
	}

	// the worker: a current pair that expires in 30 days gets a successor …
	soon := storedPair(t, e, time.Now().Add(30*24*time.Hour))
	if _, err := e.app.DB.Exec(ctx, `UPDATE plugin_shib_sp SET key_id=$1`, soon); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Workers.RunOnce(ctx, "auth.shib.sp-keys"); err != nil {
		t.Fatal(err)
	}
	admin.must("GET", "/api/v1/x/auth.shib/sp-keys", nil, &st, 200)
	if st.Next == nil {
		t.Fatalf("no successor 30 days before the expiry: %+v", st)
	}
	// published only now: the next run keeps it prepared (identity providers read it first)
	if err := e.app.Workers.RunOnce(ctx, "auth.shib.sp-keys"); err != nil {
		t.Fatal(err)
	}
	admin.must("GET", "/api/v1/x/auth.shib/sp-keys", nil, &st, 200)
	if st.Next == nil {
		t.Fatalf("switched before the time of publication: %+v", st)
	}
	// … and switches once it was published for 30 days
	if _, err := e.app.DB.Exec(ctx, `UPDATE plugin_shib_sp SET next_created_at=now() - interval '31 days'`); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Workers.RunOnce(ctx, "auth.shib.sp-keys"); err != nil {
		t.Fatal(err)
	}
	admin.must("GET", "/api/v1/x/auth.shib/sp-keys", nil, &st, 200)
	if st.Next != nil || st.Current.Algorithm != "RSA-3072" || time.Until(st.Current.Expires) < 300*24*time.Hour {
		t.Fatalf("switched by the worker: %+v", st)
	}
	// only with the permission to manage the settings
	var u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "kai", "password": "Passw0rd!Passw0rd"}, &u, 201)
	kai := e.client()
	kai.login("kai", "Passw0rd!Passw0rd")
	for _, r := range [][2]string{{"GET", "/api/v1/x/auth.shib/sp-keys"}, {"POST", "/api/v1/x/auth.shib/sp-keys/next"}, {"POST", "/api/v1/x/auth.shib/sp-keys/switch"}} {
		if code := kai.do(r[0], r[1], nil, nil); code != 403 {
			t.Fatalf("%s %s without the permission: %d", r[0], r[1], code)
		}
	}
}

// storedPair makes an RSA key pair with a certificate that expires at
// notAfter and stores it as a version of auth.shib/sp; it returns its id.
func storedPair(t *testing.T, e *env, notAfter time.Time) int64 {
	t.Helper()
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "old"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: notAfter}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	var id int64
	err = pgx.BeginFunc(t.Context(), e.app.DB, func(tx pgx.Tx) error {
		k, err := e.app.KeyStore.AddX509(t.Context(), tx, "auth.shib", "auth.shib/sp", "test", key, cert,
			string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})))
		if err == nil {
			id = k.ID
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}
