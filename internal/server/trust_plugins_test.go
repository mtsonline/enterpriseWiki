package server_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestTrustListOIDC (key management, further trust lists): the identity
// providers of OpenID Connect are checked against the system certificates
// plus the trust list "OpenID Connect". A provider whose certificate comes
// from an authority that is not on the list is refused; once the authority
// is added through an approved request, the wiki talks to it. (Against a
// stand-in provider over https; the sign-in itself is tested against a
// real Keycloak in TestRealSignIn.)
func TestTrustListOIDC(t *testing.T) {
	ca := newTestCA(t)
	srv := tlsServerOf(t, ca, func(w http.ResponseWriter, r *http.Request, base string) {
		if r.URL.Path != "/.well-known/openid-configuration" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": base, "authorization_endpoint": base + "/authorize",
			"token_endpoint": base + "/token", "jwks_uri": base + "/jwks", "id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	check := func(e *env) bool {
		t.Helper()
		e.setPluginSettings(t, "auth.oidc", map[string]any{"issuer": srv.URL, "client_id": "wiki", "client_secret": "s3cret"})
		admin := e.client()
		admin.login("admin", adminPW)
		var res struct {
			OK      bool   `json:"ok"`
			Message string `json:"message"`
		}
		admin.must("GET", "/api/v1/x/auth.oidc/check?instance=oidc", nil, &res, 200)
		return res.OK
	}
	// the authority is not on the list: refused
	if check(setup(t)) {
		t.Fatal("a provider of an authority that is not trusted")
	}
	// on the list through a request: accepted
	e := setup(t)
	origin := passkeyEnv(t, e)
	admin := e.client()
	admin.login("admin", adminPW)
	pw := "Passw0rd!Passw0rd"
	var u, role struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "keeper", "password": pw, "display_name": "keeper", "email": "keeper@example.com"}, &u, 201)
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Keys keeper", "permissions": []string{"core.keys.manage"}}, &role, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"roles": []int64{role.ID}}, nil, 200)
	kc := e.client()
	kc.login("keeper", pw)
	keeper := newKeyVoter(t, kc, origin)
	caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw}))
	r := keeper.request(t, "core.keys.trust.auth.oidc", map[string]any{"add": caPEM})
	if code, after := keeper.vote(t, r.ID, "confirm"); code != 200 || after.State != "done" {
		t.Fatalf("adding the authority: %d %+v", code, after)
	}
	if !check(e) {
		t.Fatal("a provider of an authority on the list is refused")
	}
}

// tlsServerOf starts an https server on 127.0.0.1 with a certificate of ca;
// handle gets the base address of the server.
func tlsServerOf(t *testing.T, ca *testCA, handle func(w http.ResponseWriter, r *http.Request, base string)) *httptest.Server {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	var srv *httptest.Server
	srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handle(w, r, srv.URL) }))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}
