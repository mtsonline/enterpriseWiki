package server_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/secrets"
)

// TestSMIMEKeysInTheStore: the private keys of S/MIME certificates live in
// the key store (decision of the project owner, 04.12.2026). Every
// certificate has a name of its own, organisation and persons apart; a
// renewal (same holder, same addresses) is the next version of that name;
// all versions stay until their certificate is deleted, also with its
// person; the plugin table holds no secret; the newest valid one signs.
func TestSMIMEKeysInTheStore(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"mail": map[string]any{"from": "wiki@example.com", "allowed_from": []string{"*@example.com"}}}, nil, 200)
	ca := newTestCA(t)
	const base = "/api/v1/x/signature.smime"
	upload := func(cl *client, scope string, emails []string, valid time.Duration) smimeCert {
		t.Helper()
		c, k := ca.issue(t, emails, valid, true)
		var out smimeCert
		cl.must("POST", base+"/certs", map[string]any{"scope": scope, "file": ca.p12(t, c, k, "pw"), "password": "pw"}, &out, 201)
		return out
	}
	keyOf := func(cert int64) (name string, version int, sealed bool) {
		t.Helper()
		var private []byte
		if err := e.app.DB.QueryRow(ctx, `SELECT k.name, k.version, k.private FROM plugin_smime_certs c JOIN keys k ON k.id = c.key_id WHERE c.id=$1`, cert).
			Scan(&name, &version, &private); err != nil {
			t.Fatal(err)
		}
		return name, version, secrets.Sealed(private)
	}
	first := upload(admin, "org", []string{"wiki@example.com"}, 300*24*time.Hour)
	renewal := upload(admin, "org", []string{"wiki@example.com"}, 600*24*time.Hour)
	other := upload(admin, "org", []string{"news@example.com"}, 300*24*time.Hour)
	n1, v1, _ := keyOf(first.ID)
	n2, v2, _ := keyOf(renewal.ID)
	n3, v3, _ := keyOf(other.ID)
	if n1 != "signature.smime/org-1" || v1 != 1 || n2 != n1 || v2 != 2 || n3 != "signature.smime/org-2" || v3 != 1 {
		t.Fatalf("names: %s@%d %s@%d %s@%d", n1, v1, n2, v2, n3, v3)
	}
	// no secret in the table of the plugin
	var cols int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_name='plugin_smime_certs' AND column_name='key'`).Scan(&cols); err != nil || cols != 0 {
		t.Fatalf("the plugin table still has a key column: %d %v", cols, err)
	}
	// personal: names of their own, per person
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "kim", "password": "Kim-Passw0rd!xy", "display_name": "Kim", "email": "kim@example.com"}, nil, 201)
	var kimID int64
	if err := e.app.DB.QueryRow(ctx, `SELECT id FROM users WHERE username='kim'`).Scan(&kimID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.DB.Exec(ctx, `UPDATE user_emails SET verified=true WHERE user_id=$1`, kimID); err != nil {
		t.Fatal(err)
	}
	kim := e.client()
	kim.login("kim", "Kim-Passw0rd!xy")
	mine := upload(kim, "mine", []string{"kim@example.com"}, 300*24*time.Hour)
	if n, v, _ := keyOf(mine.ID); n != fmt.Sprintf("signature.smime/user-%d-1", kimID) || v != 1 {
		t.Fatalf("personal name: %s@%d", n, v)
	}
	// the store inventory does not list them one by one (the plugin counts
	// personal certificates)
	var inv struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	admin.must("GET", "/api/v1/admin/keys", nil, &inv, 200)
	orgListed := false
	for _, it := range inv.Items {
		if strings.HasPrefix(it.ID, fmt.Sprintf("signature.smime/user-%d-", kimID)) {
			t.Fatal("a personal key is listed by name in the inventory")
		}
		if strings.HasPrefix(it.ID, "signature.smime/org-2") {
			orgListed = true
		}
	}
	if !orgListed {
		t.Fatalf("the certificate of the organisation is not in the inventory: %+v", inv.Items)
	}
	// deleting a certificate removes its key version; the others stay
	admin.must("DELETE", fmt.Sprintf("%s/certs/%d", base, first.ID), nil, nil, 204)
	var left int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM keys WHERE name='signature.smime/org-1'`).Scan(&left); err != nil || left != 1 {
		t.Fatalf("versions of org-1 left: %d %v", left, err)
	}
	// the person goes: the certificate and its key go too
	var personal int
	admin.must("DELETE", fmt.Sprintf("/api/v1/admin/users/%d", kimID), nil, nil, 204)
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM keys WHERE name LIKE 'signature.smime/user-%'`).Scan(&personal); err != nil || personal != 0 {
		t.Fatalf("personal keys left: %d %v", personal, err)
	}
	// another owner cannot sign with a key of S/MIME
	k, err := e.app.KeyStore.Get(ctx, e.app.DB, func() int64 {
		var id int64
		_ = e.app.DB.QueryRow(ctx, `SELECT key_id FROM plugin_smime_certs WHERE id=$1`, renewal.ID).Scan(&id)
		return id
	}())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.KeyStore.Signer(ctx, e.app.DB, "core", k, time.Now()); err == nil {
		t.Fatal("another owner got a signer")
	}
	if s, err := e.app.KeyStore.Signer(ctx, e.app.DB, "signature.smime", k, time.Now()); err != nil || s == nil {
		t.Fatalf("the owner gets no signer: %v", err)
	}
}
