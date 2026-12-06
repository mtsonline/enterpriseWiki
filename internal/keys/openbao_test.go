package keys

import (
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestOpenBaoDriverRefuses: what the driver of OpenBao refuses from a
// server that answers wrongly (a stand-in server; the real one is tested
// in internal/server, TestRealOpenBao): a signature that does not verify,
// a redirect (the token would follow it), a key that can be exported or
// was there before, http to another machine, a context for ML-DSA.
func TestOpenBaoDriverRefuses(t *testing.T) {
	seed := make([]byte, 64)
	if _, err := rand.Read(seed); err != nil {
		t.Fatal(err)
	}
	_, pub, err := openHybrid(seed)
	if err != nil {
		t.Fatal(err)
	}
	var redirects, exportable atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Vault-Token") != "token-1" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if redirects.Load() {
			http.Redirect(w, r, "https://elsewhere.example.com/", http.StatusTemporaryRedirect)
			return
		}
		switch {
		case strings.Contains(r.URL.Path, "/keys/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"type": "ed25519", "exportable": exportable.Load(), "latest_version": 1,
				"keys": map[string]any{"1": map[string]any{"public_key": base64.StdEncoding.EncodeToString(pub[:32])}}}})
		case strings.Contains(r.URL.Path, "/sign/"):
			// a signature of the right size from nothing
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"signature": "vault:v1:" + base64.StdEncoding.EncodeToString(make([]byte, 64))}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	tokenFile := t.TempDir() + "/token"
	if err := os.WriteFile(tokenFile, []byte("token-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.OpenBao{Address: srv.URL, TokenFile: tokenFile}
	d := NewOpenBaoDriver(func() config.OpenBao { return cfg }, func(context.Context) (*x509.CertPool, error) { return pool, nil })
	ctx := context.Background()
	k := &Stored{ID: 1, Name: "core/x", Version: 1, Algorithm: HybridSigV2, Driver: DriverOpenBao, Public: pub,
		Handle: `{"ed25519":"a-ed25519","ml_dsa_65":"a-mldsa65"}`}
	signer, err := d.Signer(ctx, nil, k)
	if err != nil {
		t.Fatal(err)
	}
	parts, _ := hybridParts(HybridSigV2, []byte("msg"), "seal")
	if _, err := signer.SignParts(parts); err == nil || !strings.Contains(err.Error(), "does not verify") {
		t.Fatalf("a signature that does not verify: %v", err)
	}
	if _, err := signer.SignParts(HybridParts{Ed25519: []byte("m"), MLDSA: []byte("m"), MLContext: "seal"}); err == nil {
		t.Fatal("a context for ML-DSA, which Transit drops")
	}
	// a name that exists is never taken over
	if _, err := d.makeKey(ctx, "a-ed25519", "ed25519", 32); err == nil || !strings.Contains(err.Error(), "exists") {
		t.Fatalf("an existing key taken over: %v", err)
	}
	exportable.Store(true)
	if _, err := d.readKey(ctx, "a-ed25519", "ed25519"); err == nil {
		t.Fatal("an exportable key is taken")
	}
	exportable.Store(false)
	redirects.Store(true)
	if _, err := d.readKey(ctx, "a-ed25519", "ed25519"); err == nil || !strings.Contains(err.Error(), "307") {
		t.Fatalf("a redirect is followed: %v", err)
	}
	redirects.Store(false)
	// http only to the machine itself
	cfg.Address = "http://openbao.example.com:8200"
	if _, err := d.readKey(ctx, "a-ed25519", "ed25519"); err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("http to another machine: %v", err)
	}
}
