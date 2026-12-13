package server_test

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/keys"
)

// TestRealPKCS11 (K5): the key store makes new keys in a real SoftHSM with
// ML-DSA (PKCS#11 3.2), through the helper ewiki-pkcs11 running as a user
// of its own (tests/keystores/pkcs11.sh).
//
//   - A helper user other than the configured one is refused before a word
//     is sent (nobody can put another program behind the socket).
//   - A key is two key pairs in the token; the token takes the context of
//     ML-DSA, so the key signs with hybrid-sig-v1; its signatures verify
//     with the public keys the wiki keeps, for their use only.
//   - The key log is sealed with it and checks; a renewal makes a new key
//     in the token; the inventory names the store.
func TestRealPKCS11(t *testing.T) {
	sock := os.Getenv("EWIKI_TEST_PKCS11_SOCKET")
	if sock == "" {
		t.Skip("EWIKI_TEST_PKCS11_SOCKET not set (tests/keystores/pkcs11.sh)")
	}
	helperUID, err := strconv.Atoi(os.Getenv("EWIKI_TEST_PKCS11_HELPER_UID"))
	if err != nil {
		t.Fatal(err)
	}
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
	// another user than the helper's at the socket: refused, nothing made
	wrong := setupWith(t, func(c *config.Config) {
		c.Secrets.KeyStore = keys.DriverPKCS11
		c.Secrets.PKCS11 = config.PKCS11{Socket: sock, HelperUID: helperUID + 1}
	})
	if _, err := ensureIn(wrong, "core/hsm-test"); err == nil {
		t.Fatal("a key made through a socket of another user")
	}
	var n int
	if err := wrong.app.DB.QueryRow(ctx, `SELECT count(*) FROM keys WHERE name='core/hsm-test'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("rows after the refused key: %d %v", n, err)
	}

	e := setupWith(t, func(c *config.Config) {
		c.Secrets.KeyStore = keys.DriverPKCS11
		c.Secrets.PKCS11 = config.PKCS11{Socket: sock, HelperUID: helperUID}
	})
	st := e.app.KeyStore
	k, err := ensureIn(e, "core/hsm-test")
	if err != nil {
		t.Fatal(err)
	}
	if k.Driver != keys.DriverPKCS11 || k.Algorithm != keys.HybridSig || !strings.Contains(k.Handle, "ewiki-") {
		t.Fatalf("key in the token: %s %s %s %q", k.Ref(), k.Driver, k.Algorithm, k.Handle)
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
		t.Fatalf("signature of the token does not verify: %v %v", ed, ml)
	}
	if _, ml := keys.VerifyHybrid(k.Algorithm, k.Public, []byte("evidence"), sig, "other"); ml {
		t.Fatal("the ML-DSA part of the token verifies for another use")
	}

	// the key log sealed in the token, checked; a renewal makes a new key
	if err := pgx.BeginFunc(ctx, e.app.DB, func(tx pgx.Tx) error {
		_, err := st.Checkpoint(ctx, tx, "core/seal")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if check, err := keys.VerifyLog(ctx, e.app.DB); err != nil || !check.OK || check.Checkpoints == 0 {
		t.Fatalf("key log sealed in the token: %+v %v", check, err)
	}
	seal, err := st.Current(ctx, e.app.DB, "core/seal")
	if err != nil || seal.Driver != keys.DriverPKCS11 {
		t.Fatalf("seal key: %v", err)
	}
	var renewed *keys.Stored
	if err := pgx.BeginFunc(ctx, e.app.DB, func(tx pgx.Tx) error {
		var err error
		renewed, err = st.RotateHybrid(ctx, tx, "core", "core/seal")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if renewed.Driver != keys.DriverPKCS11 || renewed.Handle == seal.Handle || renewed.Version != seal.Version+1 {
		t.Fatalf("renewal in the token: %s after %s", renewed.Ref(), seal.Ref())
	}
	if check, err := keys.VerifyLog(ctx, e.app.DB); err != nil || !check.OK {
		t.Fatalf("key log after the renewal: %+v %v", check, err)
	}
	items, err := e.app.Keys.Inventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.ID == k.Ref() {
			if it.Store != keys.StorePKCS11 || !it.Protected || it.Light != keys.Green {
				t.Fatalf("key of the token in the inventory: %+v", it)
			}
			return
		}
	}
	t.Fatal("key of the token missing in the inventory")
}
