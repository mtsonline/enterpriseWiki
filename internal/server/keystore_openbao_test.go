package server_test

import (
	"context"
	"encoding/pem"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/keys"
)

// TestRealOpenBao (K5): the key store makes new keys in a real OpenBao
// (tests/keystores/start.sh: TLS with its own CA, Transit, AppRole with a
// narrow policy).
//
//   - The server is trusted through the CA of config.yaml while the trust
//     list "key store OpenBao" is empty (shown as not approved), so a new
//     wiki makes its seal there; without it nothing is made.
//   - A change of the list that would cut the wiki off from OpenBao is
//     refused; adding its CA through a request works, then the list counts.
//   - A key is two Transit keys that cannot be exported; it signs with
//     hybrid-sig-v2, for its use only. The key log is sealed with it and
//     checks; a renewal makes a new key there; the inventory names the store.
func TestRealOpenBao(t *testing.T) {
	addr := os.Getenv("EWIKI_TEST_OPENBAO_ADDR")
	if addr == "" {
		t.Skip("EWIKI_TEST_OPENBAO_ADDR not set (tests/keystores/start.sh)")
	}
	caFile := os.Getenv("EWIKI_TEST_OPENBAO_CA")
	caPEM, err := os.ReadFile(caFile)
	if err != nil {
		t.Fatal(err)
	}
	bao := config.OpenBao{Address: addr, Mount: os.Getenv("EWIKI_TEST_OPENBAO_MOUNT"),
		RoleID: os.Getenv("EWIKI_TEST_OPENBAO_ROLE_ID"), SecretIDEnv: "EWIKI_TEST_OPENBAO_SECRET_ID", KeyPrefix: "ewiki-test"}
	ctx := context.Background()
	ensureIn := func(e *env, name string) (*keys.Stored, error) {
		var k *keys.Stored
		err := pgx.BeginFunc(ctx, e.app.DB, func(tx pgx.Tx) error {
			var err error
			k, err = e.app.KeyStore.EnsureHybrid(ctx, tx, "core", name, "keys.purpose.seal")
			return err
		})
		return k, err
	}
	// without the CA the server is not trusted: no key, no row left behind
	untrusted := setupWith(t, func(c *config.Config) {
		c.Secrets.KeyStore = keys.DriverOpenBao
		c.Secrets.OpenBao = bao
	})
	if _, err := ensureIn(untrusted, "core/bao-test"); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("a key made at a server that is not trusted: %v", err)
	}
	var n int
	if err := untrusted.app.DB.QueryRow(ctx, `SELECT count(*) FROM keys WHERE name='core/bao-test'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("rows after the refused key: %d %v", n, err)
	}

	// with the CA in config.yaml: the seal is made in OpenBao
	e := setupWith(t, func(c *config.Config) {
		c.Secrets.KeyStore = keys.DriverOpenBao
		c.Secrets.OpenBao = bao
		c.Secrets.OpenBao.CA = caFile
	})
	st := e.app.KeyStore
	ensure := func(name string) (*keys.Stored, error) { return ensureIn(e, name) }
	if _, err := ensure("core/seal"); err != nil {
		t.Fatalf("the seal with the CA of config.yaml: %v", err)
	}
	inventoryItem := func(id string) keys.Item {
		t.Helper()
		items, err := e.app.Keys.Inventory(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			if it.ID == id {
				return it
			}
		}
		t.Fatalf("%s missing in the inventory", id)
		return keys.Item{}
	}
	if it := inventoryItem("core/openbao-ca"); it.Advice != "keys.advice.unapproved_ca" {
		t.Fatalf("CA of config.yaml in the inventory: %+v", it)
	}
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
	trust := keys.TrustAction(keys.TrustOpenBao)
	// a list without the CA of OpenBao would cut the wiki off: refused
	other := newTestCA(t)
	otherPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: other.cert.Raw}))
	r := keeper.request(t, trust, map[string]any{"add": otherPEM})
	if code, after := keeper.vote(t, r.ID, "confirm"); code != 200 || after.State != "failed" || !strings.Contains(after.Error, "would not be trusted") {
		t.Fatalf("a list that cuts the wiki off from OpenBao: %d %+v", code, after)
	}
	if anchors, err := keys.Anchors(ctx, e.app.DB, keys.TrustOpenBao); err != nil || len(anchors) != 0 {
		t.Fatalf("the refused authority is on the list: %+v %v", anchors, err)
	}
	// its own CA: taken, and the list counts from now on
	r = keeper.request(t, trust, map[string]any{"add": string(caPEM)})
	if code, after := keeper.vote(t, r.ID, "confirm"); code != 200 || after.State != "done" {
		t.Fatalf("add the CA of OpenBao: %d %+v", code, after)
	}
	if it := inventoryItem("core/openbao-ca"); it.Advice != "keys.advice.ignored_ca" {
		t.Fatalf("CA of config.yaml once the list counts: %+v", it)
	}

	// a key in OpenBao: two Transit keys, named in the row, nothing sealed
	k, err := ensure("core/bao-test")
	if err != nil {
		t.Fatal(err)
	}
	if k.Driver != keys.DriverOpenBao || k.Algorithm != keys.HybridSigV2 || !strings.Contains(k.Handle, "ewiki-test-") {
		t.Fatalf("key in OpenBao: %s %s %s %q", k.Ref(), k.Driver, k.Algorithm, k.Handle)
	}
	var private []byte
	if err := e.app.DB.QueryRow(ctx, `SELECT private FROM keys WHERE id=$1`, k.ID).Scan(&private); err != nil || len(private) != 0 {
		t.Fatalf("a secret part in the database: %d bytes %v", len(private), err)
	}
	sig, err := st.SignHybrid(ctx, e.app.DB, "core", k, []byte("evidence"), "test")
	if err != nil {
		t.Fatal(err)
	}
	if ed, ml := keys.VerifyHybrid(k.Algorithm, k.Public, []byte("evidence"), sig, "test"); !ed || !ml {
		t.Fatalf("signature of OpenBao does not verify: %v %v", ed, ml)
	}
	if ed, ml := keys.VerifyHybrid(k.Algorithm, k.Public, []byte("evidence"), sig, "other"); ed || ml {
		t.Fatalf("signature of OpenBao verifies for another use: %v %v", ed, ml)
	}
	// a fresh driver signs in again (AppRole) and signs with the same key
	st.Forget()
	if _, err := st.SignHybrid(ctx, e.app.DB, "core", k, []byte("again"), "test"); err != nil {
		t.Fatalf("after signing in again: %v", err)
	}

	// the key log sealed in OpenBao, checked; a renewal makes a new key there
	if err := pgx.BeginFunc(ctx, e.app.DB, func(tx pgx.Tx) error {
		_, err := st.Checkpoint(ctx, tx, "core/seal")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if check, err := keys.VerifyLog(ctx, e.app.DB); err != nil || !check.OK || check.Checkpoints == 0 {
		t.Fatalf("key log sealed in OpenBao: %+v %v", check, err)
	}
	seal, err := st.Current(ctx, e.app.DB, "core/seal")
	if err != nil || seal.Driver != keys.DriverOpenBao {
		t.Fatalf("seal key: %+v %v", seal, err)
	}
	var renewed *keys.Stored
	if err := pgx.BeginFunc(ctx, e.app.DB, func(tx pgx.Tx) error {
		var err error
		renewed, err = st.RotateHybrid(ctx, tx, "core", "core/seal")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if renewed.Driver != keys.DriverOpenBao || renewed.Handle == seal.Handle || renewed.Version != seal.Version+1 {
		t.Fatalf("renewal in OpenBao: %+v after %+v", renewed, seal)
	}
	if check, err := keys.VerifyLog(ctx, e.app.DB); err != nil || !check.OK {
		t.Fatalf("key log after the renewal: %+v %v", check, err)
	}

	// the inventory names the store; the key counts as protected
	if it := inventoryItem(k.Ref()); it.Store != keys.StoreOpenBao || !it.Protected || it.Light != keys.Green || it.Advice != "" {
		t.Fatalf("key of OpenBao in the inventory: %+v", it)
	}
}
