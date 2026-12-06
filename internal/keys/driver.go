package keys

import (
	"context"
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"fmt"
	"sync"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/secrets"
)

// Drivers of the key store (concept "key management", phase K5). A driver
// keeps the secret parts of the keys the wiki makes itself (the algorithm
// HybridSig) and signs with them; the secret parts never leave it. The
// table keys names the driver of each key (column store): a key stays with
// the driver it was made by, also when new keys go elsewhere.
//
// The first driver is DriverSealed: the secret part sealed by the vault in
// the row of the key. External stores (OpenBao, PKCS#11 devices through
// the helper program ewiki-pkcs11) follow as further drivers.

// DriverSealed is the name of the driver that seals in the database.
const DriverSealed = "db-sealed"

// A Driver keeps the secret parts of hybrid signing keys.
type Driver interface {
	// Name is the value of the column keys.store for its keys.
	Name() string
	// Algorithm is the hybrid algorithm of the keys it makes (hybrid.go);
	// it may ask the store what it can.
	Algorithm(ctx context.Context) (string, error)
	// Kept is where the inventory says the secret part is (Store…).
	Kept() string
	// Create makes the secret part of the new key k, whose row exists in
	// tx without a public key, and stores in that row what the driver needs
	// (a sealed secret part or a reference). It returns the public key
	// (Ed25519 followed by ML-DSA-65).
	Create(ctx context.Context, tx pgx.Tx, k *Stored) ([]byte, error)
	// Signer returns what signs with key k (its row is read through q).
	Signer(ctx context.Context, q db.Querier, k *Stored) (HybridSigner, error)
	// Forget drops what the driver keeps open (after the vault changed).
	Forget()
	// Drop forgets the opened key id, whose row was deleted.
	Drop(id int64)
}

// A HybridSigner signs with one hybrid key: each part its message (the
// store builds them after the algorithm of the key, hybrid.go).
type HybridSigner interface {
	SignParts(p HybridParts) (HybridSignature, error)
}

// sealedDriver keeps the secret part (the two seeds) sealed by the vault
// in the column private, bound to the row (AAD keys:<id>): copied to
// another row it does not open. Opened parts are cached by id.
type sealedDriver struct {
	box func() *secrets.Box

	mu    sync.RWMutex
	cache map[int64]*hybrid
}

func newSealedDriver(box func() *secrets.Box) *sealedDriver {
	return &sealedDriver{box: box, cache: map[int64]*hybrid{}}
}

func (d *sealedDriver) Name() string                              { return DriverSealed }
func (d *sealedDriver) Algorithm(context.Context) (string, error) { return HybridSig, nil }
func (d *sealedDriver) Kept() string                              { return StoreDatabase }

func (d *sealedDriver) Create(ctx context.Context, tx pgx.Tx, k *Stored) ([]byte, error) {
	seed := make([]byte, ed25519.SeedSize+mldsa.PrivateKeySize)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	h, pub, err := openHybrid(seed)
	if err != nil {
		return nil, err
	}
	sealed, err := d.box().Seal(seed, aad(k.ID))
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE keys SET private=$2 WHERE id=$1`, k.ID, sealed); err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.cache[k.ID] = h
	d.mu.Unlock()
	return pub, nil
}

func (d *sealedDriver) Signer(ctx context.Context, q db.Querier, k *Stored) (HybridSigner, error) {
	d.mu.RLock()
	h := d.cache[k.ID]
	d.mu.RUnlock()
	if h != nil {
		return h, nil
	}
	var sealed []byte
	// keys: the secret part of a key whose owner asks (checked by the store)
	if err := q.QueryRow(ctx, `SELECT private FROM keys WHERE id=$1`, k.ID).Scan(&sealed); err != nil {
		return nil, err
	}
	seed, err := d.box().Open(sealed, aad(k.ID))
	if err != nil {
		return nil, fmt.Errorf("keys: %s: %w", k.Ref(), err)
	}
	h, _, err = openHybrid(seed)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.cache[k.ID] = h
	d.mu.Unlock()
	return h, nil
}

func (d *sealedDriver) Forget() {
	d.mu.Lock()
	d.cache = map[int64]*hybrid{}
	d.mu.Unlock()
}

func (d *sealedDriver) Drop(id int64) {
	d.mu.Lock()
	delete(d.cache, id)
	d.mu.Unlock()
}

// SignParts makes the signature of both parts.
func (h *hybrid) SignParts(p HybridParts) (HybridSignature, error) {
	ml, err := h.ml.Sign(rand.Reader, p.MLDSA, &mldsa.Options{Context: p.MLContext})
	if err != nil {
		return HybridSignature{}, err
	}
	return HybridSignature{Ed25519: ed25519.Sign(h.ed, p.Ed25519), MLDSA: ml}, nil
}
