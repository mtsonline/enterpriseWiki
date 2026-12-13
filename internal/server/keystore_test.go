package server_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/keys"
	"github.com/mtsonline/enterprisewiki/internal/secrets"
)

// TestKeyStore: the key store (K1c) makes one key per name, even when two
// ask at the same time; only the owner of a name signs with it; the secret
// part is sealed by the vault and bound to its row; the seal of signatures
// is a key of the store, listed in the inventory with its version. Every
// key names the driver that keeps it.
func TestKeyStore(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	st := e.app.KeyStore
	ensure := func(owner, name string) (*keys.Stored, error) {
		var k *keys.Stored
		err := pgx.BeginFunc(ctx, e.app.DB, func(tx pgx.Tx) error {
			var err error
			k, err = st.EnsureHybrid(ctx, tx, owner, name, "keys.purpose.seal")
			return err
		})
		return k, err
	}
	// one key per name, also at the same time
	const n = 6
	got := make([]*keys.Stored, n)
	errs := make([]error, n)
	done := make(chan int)
	for i := range n {
		go func() { got[i], errs[i] = ensure("core", "core/test"); done <- i }()
	}
	for range n {
		<-done
	}
	for i := range n {
		if errs[i] != nil || got[i].ID != got[0].ID || got[i].Version != 1 {
			t.Fatalf("ensure at the same time: %v %+v %+v", errs[i], got[i], got[0])
		}
	}
	k := got[0]
	// another owner neither makes nor uses it
	if _, err := ensure("auth.shib", "core/test2"); !errors.Is(err, keys.ErrNotOwner) {
		t.Fatalf("a plugin makes a key of the core: %v", err)
	}
	if _, err := st.SignHybrid(ctx, e.app.DB, "auth.shib", k, []byte("x"), "test"); !errors.Is(err, keys.ErrNotOwner) {
		t.Fatalf("a plugin signs with a key of the core: %v", err)
	}
	// a signature verifies with the public key, in both parts, only for its context
	sig, err := st.SignHybrid(ctx, e.app.DB, "core", k, []byte("message"), "test")
	if err != nil {
		t.Fatal(err)
	}
	if ed, ml := keys.VerifyHybrid(k.Algorithm, k.Public, []byte("message"), sig, "test"); !ed || !ml {
		t.Fatalf("signature does not verify: %v %v", ed, ml)
	}
	if _, ml := keys.VerifyHybrid(k.Algorithm, k.Public, []byte("message"), sig, "other"); ml {
		t.Fatal("the ML-DSA part verifies in another context")
	}
	if ed, _ := keys.VerifyHybrid(k.Algorithm, k.Public, []byte("changed"), sig, "test"); ed {
		t.Fatal("a changed message verifies")
	}
	// with a vault: the secret part is sealed and bound to its row; copied
	// to another row it does not open
	box, err := secrets.Load(secrets.ModeAES, t.TempDir()+"/vault.key", "", true)
	if err != nil {
		t.Fatal(err)
	}
	sealedStore := keys.NewStore(func() *secrets.Box { return box })
	mk := func(name string) *keys.Stored {
		var k *keys.Stored
		if err := pgx.BeginFunc(ctx, e.app.DB, func(tx pgx.Tx) error {
			var err error
			k, err = sealedStore.EnsureHybrid(ctx, tx, "core", name, "keys.purpose.seal")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return k
	}
	a, b := mk("core/bound-a"), mk("core/bound-b")
	var private []byte
	if err := e.app.DB.QueryRow(ctx, `SELECT private FROM keys WHERE id=$1`, a.ID).Scan(&private); err != nil || !secrets.Sealed(private) {
		t.Fatalf("the secret part is not sealed: %v", err)
	}
	if _, err := e.app.DB.Exec(ctx, `UPDATE keys SET private=$2 WHERE id=$1`, b.ID, private); err != nil {
		t.Fatal(err)
	}
	fresh := keys.NewStore(func() *secrets.Box { return box }) // nothing opened yet
	if _, err := fresh.SignHybrid(ctx, e.app.DB, "core", a, []byte("x"), "test"); err != nil {
		t.Fatalf("the sealed key does not sign: %v", err)
	}
	if _, err := fresh.SignHybrid(ctx, e.app.DB, "core", b, []byte("x"), "test"); err == nil {
		t.Fatal("a secret part opens at another row")
	}
	// every key names the driver that keeps it; a key of a store that is
	// not set up here never signs (and is not taken for a sealed one)
	if a.Driver != keys.DriverSealed {
		t.Fatalf("driver of a new key: %q", a.Driver)
	}
	if _, err := e.app.DB.Exec(ctx, `UPDATE keys SET store='elsewhere' WHERE id=$1`, a.ID); err != nil {
		t.Fatal(err)
	}
	moved, err := fresh.Current(ctx, e.app.DB, a.Name)
	if err != nil || moved.Driver != "elsewhere" {
		t.Fatalf("driver read back: %+v %v", moved, err)
	}
	if _, err := keys.NewStore(func() *secrets.Box { return box }).SignHybrid(ctx, e.app.DB, "core", moved, []byte("x"), "test"); err == nil {
		t.Fatal("a key of a store that is not set up signs")
	}
	if _, err := e.app.DB.Exec(ctx, `UPDATE keys SET store=$2 WHERE id=$1`, a.ID, keys.DriverSealed); err != nil {
		t.Fatal(err)
	}

	// the seal of signatures lives in the store; the inventory lists it
	var seal *keys.Stored
	if seal, err = ensure("core", "core/seal"); err != nil {
		t.Fatal(err)
	}
	items, err := e.app.Keys.Inventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range items {
		if it.ID == seal.Ref() {
			found = true
			if it.Owner != "core" || it.Light != keys.Green || it.Algorithm != "Ed25519 + ML-DSA-65" || it.Protected || it.Advice != "keys.advice.not_sealed" {
				t.Fatalf("seal key in the inventory: %+v", it)
			}
		}
		if it.ID == "core/secrets.keys" {
			t.Fatalf("the key store listed as a column of secrets: %+v", it)
		}
	}
	if !found {
		t.Fatalf("seal key missing in the inventory: %+v", items)
	}
	pub, err := e.app.Signatures.Keys(ctx)
	if err != nil || len(pub) != 1 || pub[0].ID != seal.ID || pub[0].Fingerprint == "" {
		t.Fatalf("public seal keys: %+v %v", pub, err)
	}
}
