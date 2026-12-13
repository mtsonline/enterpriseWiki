package keys

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/secrets"
)

// Keys of certificates (X.509, RSA or ECDSA), as S/MIME needs them
// (decision of the project owner, 04.12.2026): every certificate has a name
// of its own, a renewal is the next version of that name, all versions are
// kept until somebody deletes them (older ones are needed to decrypt), and
// the newest valid one signs. The secret part is sealed like every key of
// the store; callers get a crypto.Signer that signs with it, never the key.

// X509 is the algorithm of a key with a certificate: the public part is the
// certificate (DER), the secret part the PKCS#8 private key.
const X509 = "x509"

// AddX509 stores key with its certificate (PEM, the certificate first) as
// the next version of name, in tx with a lock on the name. owner must own
// the name; the key must belong to the certificate.
func (s *Store) AddX509(ctx context.Context, tx pgx.Tx, owner, name, purpose string, key crypto.Signer, cert *x509.Certificate, chainPEM string) (*Stored, error) {
	if OwnerOf(name) != owner {
		return nil, ErrNotOwner
	}
	switch key.(type) {
	case *rsa.PrivateKey, *ecdsa.PrivateKey:
	default:
		return nil, errors.New("keys: a certificate key is RSA or ECDSA")
	}
	if !samePublic(key.Public(), cert.PublicKey) {
		return nil, errors.New("keys: the key does not belong to the certificate")
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	defer clear(der)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('keys:' || $1))`, name); err != nil {
		return nil, err
	}
	var version int
	if err := tx.QueryRow(ctx, `SELECT coalesce(max(version), 0) + 1 FROM keys WHERE name=$1`, name).Scan(&version); err != nil {
		return nil, err
	}
	notAfter := cert.NotAfter
	// the row first: the seal is bound to its id
	k, err := scanStored(tx.QueryRow(ctx, `INSERT INTO keys(name, version, algorithm, public, private, certificate, purpose, not_after)
		VALUES ($1,$2,$3,$4,'',$5,$6,$7) RETURNING `+storedCols, name, version, X509, cert.Raw, chainPEM, purpose, notAfter))
	if err != nil {
		return nil, err
	}
	sealed, err := s.box().Seal(der, aad(k.ID))
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE keys SET private=$2 WHERE id=$1`, k.ID, sealed); err != nil {
		return nil, err
	}
	return k, AppendLog(ctx, tx, EventCreate, k.Ref(), map[string]any{"algorithm": k.Algorithm, "purpose": purpose,
		"subject": cert.Subject.String(), "not_after": cert.NotAfter})
}

func samePublic(a, b crypto.PublicKey) bool {
	x, ok := a.(interface{ Equal(crypto.PublicKey) bool })
	return ok && x.Equal(b)
}

// Get returns the key with id, without its secret part.
func (s *Store) Get(ctx context.Context, q db.Querier, id int64) (*Stored, error) {
	k, err := scanStored(q.QueryRow(ctx, `SELECT `+storedCols+` FROM keys WHERE id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoKey
	}
	return k, err
}

// signer signs with an opened certificate key; the key itself is not
// reachable from outside this package.
type signer struct{ key crypto.Signer }

func (x signer) Public() crypto.PublicKey { return x.key.Public() }
func (x signer) Sign(r io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	return x.key.Sign(r, digest, opts)
}

// Signer returns a crypto.Signer for the X509 key k, which owner owns. A
// retired key or one whose certificate has expired does not sign any more
// (it stays for decrypting).
func (s *Store) Signer(ctx context.Context, q db.Querier, owner string, k *Stored, now time.Time) (crypto.Signer, error) {
	if OwnerOf(k.Name) != owner {
		return nil, ErrNotOwner
	}
	if k.Algorithm != X509 {
		return nil, fmt.Errorf("keys: %s is no %s key", k.Ref(), X509)
	}
	if k.Retired != nil || (k.NotAfter != nil && !now.Before(*k.NotAfter)) {
		return nil, fmt.Errorf("keys: %s no longer signs", k.Ref())
	}
	key, err := s.x509Key(ctx, q, k)
	if err != nil {
		return nil, err
	}
	return signer{key: key}, nil
}

// x509Key opens the private key of k (cached after the first time).
func (s *Store) x509Key(ctx context.Context, q db.Querier, k *Stored) (crypto.Signer, error) {
	s.mu.RLock()
	c := s.certKeys[k.ID]
	s.mu.RUnlock()
	if c != nil {
		return c, nil
	}
	var sealed []byte
	// keys: the secret part of a key the caller owns (checked by Signer)
	if err := q.QueryRow(ctx, `SELECT private FROM keys WHERE id=$1`, k.ID).Scan(&sealed); err != nil {
		return nil, err
	}
	der, err := s.box().Open(sealed, aad(k.ID))
	if err != nil {
		return nil, fmt.Errorf("keys: %s: %w", k.Ref(), err)
	}
	defer clear(der)
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("keys: %s: %w", k.Ref(), err)
	}
	key, ok := parsed.(crypto.Signer)
	if !ok {
		return nil, fmt.Errorf("keys: %s cannot sign", k.Ref())
	}
	s.mu.Lock()
	s.certKeys[k.ID] = key
	s.mu.Unlock()
	return key, nil
}

// Delete removes the version id of a name owner owns, with its secret part.
// Only by hand: versions of certificates are kept until deleted.
func (s *Store) Delete(ctx context.Context, tx pgx.Tx, owner string, id int64) error {
	k, err := s.Get(ctx, tx, id)
	if err != nil {
		return err
	}
	if OwnerOf(k.Name) != owner {
		return ErrNotOwner
	}
	if _, err := tx.Exec(ctx, `DELETE FROM keys WHERE id=$1`, id); err != nil {
		return err
	}
	if err := AppendLog(ctx, tx, EventDelete, k.Ref(), nil); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.certKeys, id)
	s.mu.Unlock()
	if d := s.drivers[k.Driver]; d != nil {
		d.Drop(id)
	}
	return nil
}

// Owned is the store as one owner (a plugin) sees it: every call is for
// names of that owner, so a plugin cannot reach the keys of another.
type Owned struct {
	store *Store
	owner string
}

// For returns the store for owner.
func (s *Store) For(owner string) *Owned { return &Owned{store: s, owner: owner} }

// Owner is the owner of the names this view reaches.
func (o *Owned) Owner() string { return o.owner }

// AddX509 stores a certificate key as the next version of name (see
// Store.AddX509).
func (o *Owned) AddX509(ctx context.Context, tx pgx.Tx, name, purpose string, key crypto.Signer, cert *x509.Certificate, chainPEM string) (*Stored, error) {
	return o.store.AddX509(ctx, tx, o.owner, name, purpose, key, cert, chainPEM)
}

// Get returns a key of the owner by its id.
func (o *Owned) Get(ctx context.Context, q db.Querier, id int64) (*Stored, error) {
	k, err := o.store.Get(ctx, q, id)
	if err != nil {
		return nil, err
	}
	if OwnerOf(k.Name) != o.owner {
		return nil, ErrNotOwner
	}
	return k, nil
}

// Signer returns a signer for the key with id (see Store.Signer).
func (o *Owned) Signer(ctx context.Context, q db.Querier, id int64, now time.Time) (crypto.Signer, error) {
	k, err := o.Get(ctx, q, id)
	if err != nil {
		return nil, err
	}
	return o.store.Signer(ctx, q, o.owner, k, now)
}

// Delete removes a version of the owner (see Store.Delete).
func (o *Owned) Delete(ctx context.Context, tx pgx.Tx, id int64) error {
	return o.store.Delete(ctx, tx, o.owner, id)
}

// Sealed reports whether the secret part of the key with id is sealed by
// the vault (for the inventory; the part itself is not read out).
func (o *Owned) Sealed(ctx context.Context, q db.Querier, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	// keys: facts about the secret parts of the owner (sealed or not)
	rows, err := q.Query(ctx, `SELECT id, private FROM keys WHERE id = ANY($1) AND split_part(name, '/', 1) = $2`, ids, o.owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var private []byte
		if err := rows.Scan(&id, &private); err != nil {
			return nil, err
		}
		out[id] = secrets.Sealed(private)
	}
	return out, rows.Err()
}

// RSAKey returns the opened RSA private key with id. Only for a library
// that needs the key itself (SAML: decrypting assertions and signing
// requests through crewjam/saml), decision of the project owner of
// 03.12.2026: only the owner of the name, only in the process, never
// through the API or an export. Prefer Signer wherever it is enough.
func (o *Owned) RSAKey(ctx context.Context, q db.Querier, id int64) (*rsa.PrivateKey, error) {
	k, err := o.Get(ctx, q, id)
	if err != nil {
		return nil, err
	}
	if k.Algorithm != X509 {
		return nil, fmt.Errorf("keys: %s is no %s key", k.Ref(), X509)
	}
	key, err := o.store.x509Key(ctx, q, k)
	if err != nil {
		return nil, err
	}
	r, ok := key.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("keys: %s is no RSA key", k.Ref())
	}
	return r, nil
}
