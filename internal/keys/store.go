package keys

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/secrets"
)

// The key store (concept "key management", phase K1c): one table for the
// keys of the core and the plugins. Every key has a name after the
// namespace rule (core/seal, auth.shib/sp, signature.smime/org) and
// versions; the secret part is sealed by the vault, bound to its row
// (AAD keys:<id>), and never leaves this package. Callers sign with a
// key by its name; whoever asks must own the name (Owner of the name:
// the part before the slash). Public keys and certificates are open.

// Algorithms of the store.
const (
	// HybridSig is Ed25519 together with ML-DSA-65: a signature is valid
	// only if both parts are (safe against quantum computers as far as
	// known today, and against a flaw in either method). The public key is
	// the Ed25519 key followed by the ML-DSA-65 key; the secret part the
	// two seeds.
	HybridSig = "hybrid-sig-v1"
)

// Errors of the store.
var (
	ErrNotOwner = errors.New("keys: the key belongs to another owner")
	ErrNoKey    = errors.New("keys: no such key")
)

// Stored is a key of the store without its secret part.
type Stored struct {
	ID          int64      `json:"id"`
	Name        string     `json:"name"`
	Version     int        `json:"version"`
	Algorithm   string     `json:"algorithm"`
	Public      []byte     `json:"public"`
	Certificate string     `json:"certificate,omitempty"`
	Purpose     string     `json:"purpose"`
	Created     time.Time  `json:"created"`
	NotAfter    *time.Time `json:"not_after,omitempty"`
	Retired     *time.Time `json:"retired,omitempty"`
}

// Ref is "name" (the current version) or "name@version".
func (k Stored) Ref() string { return k.Name + "@" + strconv.Itoa(k.Version) }

// ParseRef splits a reference "key:owner/name" or "key:owner/name@3"
// (the prefix is optional); version 0 means the current one.
func ParseRef(ref string) (name string, version int, err error) {
	ref = strings.TrimPrefix(ref, "key:")
	name, v, found := strings.Cut(ref, "@")
	if found {
		if version, err = strconv.Atoi(v); err != nil || version < 1 {
			return "", 0, fmt.Errorf("keys: bad version in %q", ref)
		}
	}
	owner, rest, ok := strings.Cut(name, "/")
	if !ok || owner == "" || rest == "" {
		return "", 0, fmt.Errorf("keys: a name is owner/name, not %q", ref)
	}
	return name, version, nil
}

// OwnerOf returns the owner of a key name (the part before the slash).
func OwnerOf(name string) string {
	owner, _, _ := strings.Cut(name, "/")
	return owner
}

// Store keeps the keys in the table keys.
type Store struct {
	// Box returns the vault that seals the secret parts (nil: plain).
	Box func() *secrets.Box

	mu       sync.RWMutex
	cache    map[int64]*hybrid       // opened secret parts, by id
	certKeys map[int64]crypto.Signer // opened keys of certificates (x509.go), by id
}

// NewStore returns a store sealing with box.
func NewStore(box func() *secrets.Box) *Store {
	return &Store{Box: box, cache: map[int64]*hybrid{}, certKeys: map[int64]crypto.Signer{}}
}

func init() {
	// the secret parts take part in a change of the vault (rewrap); they
	// are listed as keys of their own, not as a column of secrets
	secrets.Register(secrets.Column{Table: "keys", Key: "id::text", Value: "private", OwnEntry: true})
}

func (s *Store) box() *secrets.Box {
	if s.Box != nil {
		if b := s.Box(); b != nil {
			return b
		}
	}
	return secrets.Plain()
}

func aad(id int64) string { return secrets.AAD("keys", strconv.FormatInt(id, 10)) }

const storedCols = `id, name, version, algorithm, public, coalesce(certificate, ''), purpose, created_at, not_after, retired_at`

func scanStored(r pgx.Row) (*Stored, error) {
	var k Stored
	if err := r.Scan(&k.ID, &k.Name, &k.Version, &k.Algorithm, &k.Public, &k.Certificate, &k.Purpose, &k.Created, &k.NotAfter, &k.Retired); err != nil {
		return nil, err
	}
	return &k, nil
}

// Current returns the current key of a name: the newest version that is
// not retired, or ErrNoKey.
func (s *Store) Current(ctx context.Context, q db.Querier, name string) (*Stored, error) {
	k, err := scanStored(q.QueryRow(ctx, `SELECT `+storedCols+` FROM keys WHERE name=$1 AND retired_at IS NULL ORDER BY version DESC LIMIT 1`, name))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoKey
	}
	return k, err
}

// Versions lists all versions of a name (also retired ones), oldest first.
func (s *Store) Versions(ctx context.Context, q db.Querier, name string) ([]Stored, error) {
	rows, err := q.Query(ctx, `SELECT `+storedCols+` FROM keys WHERE name=$1 ORDER BY version`, name)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Stored, error) {
		k, err := scanStored(r)
		if err != nil {
			return Stored{}, err
		}
		return *k, nil
	})
}

// All lists every key of the store (for the inventory), by name and version.
func (s *Store) All(ctx context.Context, q db.Querier) ([]Stored, error) {
	rows, err := q.Query(ctx, `SELECT `+storedCols+` FROM keys ORDER BY name, version`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Stored, error) {
		k, err := scanStored(r)
		if err != nil {
			return Stored{}, err
		}
		return *k, nil
	})
}

// hybrid is an opened key of the algorithm HybridSig.
type hybrid struct {
	ed ed25519.PrivateKey
	ml *mldsa.PrivateKey
}

func openHybrid(seed []byte) (*hybrid, []byte, error) {
	if len(seed) != ed25519.SeedSize+mldsa.PrivateKeySize {
		return nil, nil, errors.New("keys: hybrid key of the wrong size")
	}
	ed := ed25519.NewKeyFromSeed(seed[:ed25519.SeedSize])
	ml, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), seed[ed25519.SeedSize:])
	if err != nil {
		return nil, nil, err
	}
	pub := append(append([]byte{}, ed.Public().(ed25519.PublicKey)...), ml.PublicKey().Bytes()...)
	return &hybrid{ed: ed, ml: ml}, pub, nil
}

// SplitHybrid returns the Ed25519 and the ML-DSA-65 part of a public key
// of the algorithm HybridSig.
func SplitHybrid(public []byte) (ed, ml []byte, err error) {
	if len(public) != ed25519.PublicKeySize+mldsa.MLDSA65().PublicKeySize() {
		return nil, nil, errors.New("keys: hybrid public key of the wrong size")
	}
	return public[:ed25519.PublicKeySize], public[ed25519.PublicKeySize:], nil
}

// EnsureHybrid returns the current HybridSig key of name, creating the
// first version when there is none. owner must own the name. It runs in
// tx with a lock on the name, so two callers never create two keys.
func (s *Store) EnsureHybrid(ctx context.Context, tx pgx.Tx, owner, name, purpose string) (*Stored, error) {
	if OwnerOf(name) != owner {
		return nil, ErrNotOwner
	}
	k, err := s.Current(ctx, tx, name)
	if err == nil {
		return k, nil
	}
	if !errors.Is(err, ErrNoKey) {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('keys:' || $1))`, name); err != nil {
		return nil, err
	}
	if k, err := s.Current(ctx, tx, name); err == nil || !errors.Is(err, ErrNoKey) {
		return k, err
	}
	k, err = s.newHybrid(ctx, tx, name, purpose)
	if err != nil {
		return nil, err
	}
	return k, AppendLog(ctx, tx, EventCreate, k.Ref(), map[string]any{"algorithm": k.Algorithm, "purpose": purpose})
}

// RotateHybrid renews the HybridSig key name of owner: a new version signs
// from now on, the versions before it are retired (they only verify; the
// evidence they sealed keeps naming them). It runs in tx with the lock of
// the name, so two renewals never run side by side.
func (s *Store) RotateHybrid(ctx context.Context, tx pgx.Tx, owner, name string) (*Stored, error) {
	if OwnerOf(name) != owner {
		return nil, ErrNotOwner
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('keys:' || $1))`, name); err != nil {
		return nil, err
	}
	cur, err := s.Current(ctx, tx, name)
	if err != nil {
		return nil, err // nothing to renew yet: the first version is made when it is used
	}
	if cur.Algorithm != HybridSig {
		return nil, fmt.Errorf("keys: %s is no %s key", cur.Ref(), HybridSig)
	}
	k, err := s.newHybrid(ctx, tx, name, cur.Purpose)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE keys SET retired_at = now() WHERE name = $1 AND id <> $2 AND retired_at IS NULL`, name, k.ID); err != nil {
		return nil, err
	}
	return k, AppendLog(ctx, tx, EventRenew, k.Ref(), map[string]any{"retired": cur.Ref(), "algorithm": k.Algorithm})
}

// newHybrid creates the next version of the HybridSig key name (the caller
// holds the lock of the name).
func (s *Store) newHybrid(ctx context.Context, tx pgx.Tx, name, purpose string) (*Stored, error) {
	seed := make([]byte, ed25519.SeedSize+mldsa.PrivateKeySize)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	h, pub, err := openHybrid(seed)
	if err != nil {
		return nil, err
	}
	var version int
	if err := tx.QueryRow(ctx, `SELECT coalesce(max(version), 0) + 1 FROM keys WHERE name=$1`, name).Scan(&version); err != nil {
		return nil, err
	}
	// the row first: the seal is bound to its id
	k, err := scanStored(tx.QueryRow(ctx, `INSERT INTO keys(name, version, algorithm, public, private, purpose) VALUES ($1,$2,$3,$4,'',$5) RETURNING `+storedCols,
		name, version, HybridSig, pub, purpose))
	if err != nil {
		return nil, err
	}
	sealed, err := s.box().Seal(seed, aad(k.ID))
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE keys SET private=$2 WHERE id=$1`, k.ID, sealed); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.cache[k.ID] = h
	s.mu.Unlock()
	return k, nil
}

// hybridKey opens the secret part of key id (cached after the first time).
func (s *Store) hybridKey(ctx context.Context, q db.Querier, k *Stored) (*hybrid, error) {
	s.mu.RLock()
	h := s.cache[k.ID]
	s.mu.RUnlock()
	if h != nil {
		return h, nil
	}
	if k.Algorithm != HybridSig {
		return nil, fmt.Errorf("keys: %s is no %s key", k.Ref(), HybridSig)
	}
	var sealed []byte
	// keys: the secret part of a key the caller owns (checked by SignHybrid)
	if err := q.QueryRow(ctx, `SELECT private FROM keys WHERE id=$1`, k.ID).Scan(&sealed); err != nil {
		return nil, err
	}
	seed, err := s.box().Open(sealed, aad(k.ID))
	if err != nil {
		return nil, fmt.Errorf("keys: %s: %w", k.Ref(), err)
	}
	h, _, err = openHybrid(seed)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.cache[k.ID] = h
	s.mu.Unlock()
	return h, nil
}

// HybridSignature is a signature of the algorithm HybridSig.
type HybridSignature struct {
	Ed25519 []byte
	MLDSA   []byte
}

// SignHybrid signs msg with the key k (a HybridSig key owner owns). The
// ML-DSA part uses context (separating the uses of one key).
func (s *Store) SignHybrid(ctx context.Context, q db.Querier, owner string, k *Stored, msg []byte, context string) (HybridSignature, error) {
	if OwnerOf(k.Name) != owner {
		return HybridSignature{}, ErrNotOwner
	}
	if k.Retired != nil {
		return HybridSignature{}, fmt.Errorf("keys: %s is retired: it only verifies", k.Ref())
	}
	h, err := s.hybridKey(ctx, q, k)
	if err != nil {
		return HybridSignature{}, err
	}
	ml, err := h.ml.Sign(rand.Reader, msg, &mldsa.Options{Context: context})
	if err != nil {
		return HybridSignature{}, err
	}
	return HybridSignature{Ed25519: ed25519.Sign(h.ed, msg), MLDSA: ml}, nil
}

// VerifyHybrid reports whether sig is a valid signature of msg by the
// public key of a HybridSig key: both parts must be valid.
func VerifyHybrid(public, msg []byte, sig HybridSignature, context string) (edOK, mlOK bool) {
	ed, ml, err := SplitHybrid(public)
	if err != nil {
		return false, false
	}
	edOK = ed25519.Verify(ed, msg, sig.Ed25519)
	if pk, err := mldsa.NewPublicKey(mldsa.MLDSA65(), ml); err == nil {
		mlOK = mldsa.Verify(pk, msg, sig.MLDSA, &mldsa.Options{Context: context}) == nil
	}
	return edOK, mlOK
}

// Forget drops the opened secret parts (after the vault changed).
func (s *Store) Forget() {
	s.mu.Lock()
	s.cache = map[int64]*hybrid{}
	s.certKeys = map[int64]crypto.Signer{}
	s.mu.Unlock()
}

// algorithmName is the method of an algorithm of the store as shown.
var algorithmName = map[string]string{HybridSig: "Ed25519 + ML-DSA-65"}

// Inventory lists the keys of the store for the inventory: every version,
// its owner taken from its name. A hybrid key is green; one whose secret
// part is not sealed (vault in the mode plain at the time) says so. Keys
// of certificates are listed by their owners, who know the certificates
// (and count personal ones instead of naming each person).
func (s *Store) Inventory(ctx context.Context, q db.Querier) ([]Item, error) {
	// keys: facts about the secret parts (sealed or not), never the parts
	rows, err := q.Query(ctx, `SELECT `+storedCols+`, private FROM keys WHERE algorithm <> $1 ORDER BY name, version`, X509)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Item{}
	for rows.Next() {
		var k Stored
		var private []byte
		if err := rows.Scan(&k.ID, &k.Name, &k.Version, &k.Algorithm, &k.Public, &k.Certificate, &k.Purpose, &k.Created, &k.NotAfter, &k.Retired, &private); err != nil {
			return nil, err
		}
		alg := algorithmName[k.Algorithm]
		if alg == "" {
			alg = k.Algorithm
		}
		created := k.Created
		it := Item{ID: k.Ref(), Owner: OwnerOf(k.Name), Kind: "key", Purpose: k.Purpose, Algorithm: alg, Store: StoreDatabase,
			Protected: secrets.Sealed(private), Created: &created, Expires: k.NotAfter, Retired: k.Retired, Light: Green}
		if k.Algorithm != HybridSig {
			it.Light = Yellow
		}
		if Expired(k.NotAfter, time.Now()) && k.Retired == nil {
			it.Light = Red
		}
		if !it.Protected {
			it.Advice = "keys.advice.not_sealed"
		}
		out = append(out, it)
	}
	return out, rows.Err()
}
