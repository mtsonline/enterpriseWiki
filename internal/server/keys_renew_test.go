package server_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/keys"
)

// TestKeyRenewal: renewing a key (K2a) makes a new version that signs from
// then on; the old one is retired and still verifies what it signed. Only
// with core.keys.manage, only keys whose renewal is registered.
func TestKeyRenewal(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	st := e.app.KeyStore
	var first *keys.Stored
	if err := pgx.BeginFunc(ctx, e.app.DB, func(tx pgx.Tx) error {
		var err error
		first, err = st.EnsureHybrid(ctx, tx, "core", "core/seal", "keys.purpose.seal")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sig, err := st.SignHybrid(ctx, e.app.DB, "core", first, []byte("evidence"), "test")
	if err != nil {
		t.Fatal(err)
	}
	admin := e.client()
	admin.login("admin", adminPW)
	pw := "Passw0rd!Passw0rd"
	clients := map[string]*client{}
	for n, key := range map[string]string{"viewer": "core.keys.view", "keeper": "core.keys.manage"} {
		var u, role struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": pw, "display_name": n, "email": n + "@example.com"}, &u, 201)
		admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Keys " + n, "permissions": []string{key}}, &role, 201)
		admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"roles": []int64{role.ID}}, nil, 200)
		clients[n] = e.client()
		clients[n].login(n, pw)
	}
	var inv struct {
		Items []struct {
			ID        string  `json:"id"`
			Renewable bool    `json:"renewable"`
			Retired   *string `json:"retired"`
		} `json:"items"`
	}
	clients["keeper"].must("GET", "/api/v1/admin/keys", nil, &inv, 200)
	found := false
	for _, it := range inv.Items {
		if it.ID == "core/seal@1" {
			found = it.Renewable
		}
		if it.ID == "core/vault" && it.Renewable {
			t.Fatal("a key without a registered renewal is offered for renewal")
		}
	}
	if !found {
		t.Fatalf("the seal is not offered for renewal: %+v", inv.Items)
	}
	renew := func(cl *client, name string) int {
		return cl.do("POST", "/api/v1/admin/keys/renew", map[string]any{"name": name}, nil)
	}
	if code := renew(clients["viewer"], "core/seal"); code != 403 {
		t.Fatalf("renewing with view only: %d", code)
	}
	if code := renew(clients["keeper"], "core/vault"); code != 400 {
		t.Fatalf("renewing a key without a registered renewal: %d", code)
	}
	if code := renew(clients["keeper"], "core/seal"); code != 204 {
		t.Fatalf("renewing the seal: %d", code)
	}
	cur, err := st.Current(ctx, e.app.DB, "core/seal")
	if err != nil || cur.Version != 2 {
		t.Fatalf("current version after the renewal: %+v %v", cur, err)
	}
	vs, err := st.Versions(ctx, e.app.DB, "core/seal")
	if err != nil || len(vs) != 2 || vs[0].Retired == nil || vs[1].Retired != nil {
		t.Fatalf("versions: %+v %v", vs, err)
	}
	// the old version only verifies
	if _, err := st.SignHybrid(ctx, e.app.DB, "core", &vs[0], []byte("x"), "test"); err == nil {
		t.Fatal("a retired version still signs")
	}
	if ed, ml := keys.VerifyHybrid(vs[0].Public, []byte("evidence"), sig, "test"); !ed || !ml {
		t.Fatal("the retired version no longer verifies what it signed")
	}
	if _, err := st.SignHybrid(ctx, e.app.DB, "core", cur, []byte("new"), "test"); err != nil {
		t.Fatalf("the new version does not sign: %v", err)
	}
}
