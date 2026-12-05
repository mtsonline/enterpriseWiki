package auth_shib

// Key pairs of the SAML service provider (decision K4 of the key
// management, 14.11.2026): RSA-3072, valid for a year, renewed every year
// without breaking the sign-in:
//
//  1. Prepare: a new key pair is made and published in the metadata next
//     to the current one, so identity providers learn it before it is used
//     (automatically 60 days before the current one expires, or by hand).
//  2. Switch: the new pair signs and receives the encrypted assertions; the
//     old one stays as "previous" and still decrypts assertions that were
//     encrypted for it (automatically 30 days after preparing, at the
//     latest 7 days before the current one expires, or by hand).
//  3. The previous pair is dropped when its certificate has expired.
//
// SAML has no post-quantum method; RSA key transport stays red in the
// inventory of keys, with that honest note.

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/crewjam/saml"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/keys"
)

const (
	// spKeyBits: RSA-3072 (K4)
	spKeyBits = 3072
	// spKeyValidity: a year, plus the time to switch
	spKeyValidity = 365*24*time.Hour + 30*24*time.Hour
	// spPrepareBefore: a successor is prepared this long before the current pair expires
	spPrepareBefore = 60 * 24 * time.Hour
	// spPublishFor: a prepared successor is published this long before it is used
	spPublishFor = 30 * 24 * time.Hour
	// spSwitchBefore: at the latest this long before the current pair expires
	spSwitchBefore = 7 * 24 * time.Hour
	// spReload: how often a provider looks for a change made elsewhere (other node, worker)
	spReload = time.Minute
)

// spKeyName is the name of the key pairs in the key store (K1c, decision
// of the project owner of 03.12.2026): every pair is a version of it; the
// table plugin_shib_sp says which version is current, next and previous.
// The store keeps the private keys sealed and bound to their rows, so a
// switch only changes the references, never the sealed keys.
const spKeyName = "auth.shib/sp"

// spPair is one key pair with its self-signed certificate.
type spPair struct {
	keyID   int64
	key     *rsa.PrivateKey
	cert    *x509.Certificate
	created time.Time
}

// spKeys are the current pair, a prepared successor and the predecessor.
type spKeys struct {
	current, next, prev *spPair
	loaded              time.Time
}

// newSPPair makes a key pair with a self-signed certificate valid from now
// and stores it as the next version of spKeyName (in tx).
func newSPPair(ctx context.Context, tx pgx.Tx, ko *keys.Owned, now time.Time) (*keys.Stored, error) {
	key, err := rsa.GenerateKey(rand.Reader, spKeyBits)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "Enterprise Wiki SAML SP"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(spKeyValidity),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	return ko.AddX509(ctx, tx, spKeyName, "auth.shib.keys_sp", key, cert, certPEM)
}

// openSPPair opens the pair with key id from the store.
func openSPPair(ctx context.Context, q db.Querier, ko *keys.Owned, id int64, created time.Time) (*spPair, error) {
	k, err := ko.Get(ctx, q, id)
	if err != nil {
		return nil, fmt.Errorf("SAML key pair: %w", err)
	}
	cert, err := x509.ParseCertificate(k.Public)
	if err != nil {
		return nil, fmt.Errorf("SAML key pair: %w", err)
	}
	key, err := ko.RSAKey(ctx, q, id)
	if err != nil {
		return nil, fmt.Errorf("SAML key pair: %w", err)
	}
	return &spPair{keyID: id, key: key, cert: cert, created: created}, nil
}

// spRow is the row of plugin_shib_sp.
type spRow struct {
	current     int64
	createdAt   time.Time
	next, prev  *int64
	nextCreated *time.Time
}

func readSPRow(ctx context.Context, q db.Querier, lock bool) (*spRow, error) {
	var r spRow
	sql := `SELECT key_id, created_at, next_key_id, next_created_at, prev_key_id FROM plugin_shib_sp WHERE id=1`
	if lock {
		sql += ` FOR UPDATE`
	}
	err := q.QueryRow(ctx, sql).Scan(&r.current, &r.createdAt, &r.next, &r.nextCreated, &r.prev)
	return &r, err
}

// loadSPKeys reads the pairs, making the first one when there is none.
func loadSPKeys(ctx context.Context, pool *pgxpool.Pool, ko *keys.Owned) (*spKeys, error) {
	_, err := readSPRow(ctx, pool, false)
	if errors.Is(err, pgx.ErrNoRows) {
		// two nodes at once: a lock, so only one makes the first pair
		err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('auth.shib:sp'))`); err != nil {
				return err
			}
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_shib_sp WHERE id=1)`).Scan(&exists); err != nil || exists {
				return err
			}
			k, err := newSPPair(ctx, tx, ko, time.Now())
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO plugin_shib_sp(id, key_id) VALUES (1,$1)`, k.ID)
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	if err != nil {
		return nil, err
	}
	// The row and the pairs it names are read in one snapshot: a successor
	// prepared again or a switch on another request deletes the pair it
	// replaces, so reading the pairs after the row could miss one.
	ks := &spKeys{loaded: time.Now()}
	err = pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		r, err := readSPRow(ctx, tx, false)
		if err != nil {
			return err
		}
		if ks.current, err = openSPPair(ctx, tx, ko, r.current, r.createdAt); err != nil {
			return err
		}
		if r.next != nil && r.nextCreated != nil {
			if ks.next, err = openSPPair(ctx, tx, ko, *r.next, *r.nextCreated); err != nil {
				return err
			}
		}
		if r.prev != nil {
			if ks.prev, err = openSPPair(ctx, tx, ko, *r.prev, time.Time{}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ks, nil
}

// spKeysOf returns the pairs of the provider, read again when older than
// spReload (a switch on another node or by the worker reaches all).
func (p *Provider) spKeysOf(ctx context.Context) (*spKeys, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.keys != nil && time.Since(p.keys.loaded) < spReload {
		return p.keys, nil
	}
	ks, err := loadSPKeys(ctx, p.pool, p.keyStore)
	if err != nil {
		return nil, err
	}
	p.keys = ks
	return ks, nil
}

// forget drops the cached pairs (after a change on this node).
func (p *Provider) forget() {
	p.mu.Lock()
	p.keys = nil
	p.mu.Unlock()
}

// prepareSPKey makes a successor and publishes it in the metadata. A
// successor prepared before is replaced (it was never used; its time of
// publication starts again) and removed from the store. 409 without a
// current pair.
func prepareSPKey(ctx context.Context, pool *pgxpool.Pool, ko *keys.Owned, now time.Time) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		r, err := readSPRow(ctx, tx, true)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.Conflict("there is no key pair yet")
		}
		if err != nil {
			return err
		}
		k, err := newSPPair(ctx, tx, ko, now)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE plugin_shib_sp SET next_key_id=$1, next_created_at=$2, changed_at=now() WHERE id=1`, k.ID, now); err != nil {
			return err
		}
		if r.next != nil {
			if err := ko.Delete(ctx, tx, *r.next); err != nil {
				return err
			}
		}
		return audit.Log(ctx, tx, "auth.shib.sp_prepare", "settings", 0, nil, map[string]any{"fingerprint": fingerprintDER(k.Public), "key": k.Ref()})
	})
}

// switchSPKey makes the prepared successor the current pair; the current
// one becomes the previous pair (it still decrypts), an older previous one
// leaves the store. Only references change: the sealed keys stay in their
// rows. 409 without a successor.
func switchSPKey(ctx context.Context, pool *pgxpool.Pool, ko *keys.Owned) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		r, err := readSPRow(ctx, tx, true)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.Conflict("there is no key pair yet")
		}
		if err != nil {
			return err
		}
		if r.next == nil || r.nextCreated == nil {
			return apperr.Conflict("no new key pair is prepared")
		}
		cur, err := ko.Get(ctx, tx, r.current)
		if err != nil {
			return err
		}
		nxt, err := ko.Get(ctx, tx, *r.next)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE plugin_shib_sp SET key_id=$1, created_at=$2, prev_key_id=$3,
			next_key_id=NULL, next_created_at=NULL, changed_at=now() WHERE id=1`, *r.next, *r.nextCreated, r.current); err != nil {
			return err
		}
		if r.prev != nil {
			if err := ko.Delete(ctx, tx, *r.prev); err != nil {
				return err
			}
		}
		return audit.Log(ctx, tx, "auth.shib.sp_switch", "settings", 0, map[string]any{"fingerprint": fingerprintDER(cur.Public)}, map[string]any{"fingerprint": fingerprintDER(nxt.Public)})
	})
}

// renewSPKeys is the yearly renewal (worker): prepare a successor before
// the current pair expires, switch once it was published long enough, and
// drop the previous pair once its certificate has expired.
func renewSPKeys(ctx context.Context, pool *pgxpool.Pool, ko *keys.Owned, now time.Time) error {
	// no key pair yet (SAML never used): nothing to renew, none is made here
	exists := false
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_shib_sp WHERE id=1)`).Scan(&exists); err != nil || !exists {
		return err
	}
	ks, err := loadSPKeys(ctx, pool, ko)
	if err != nil {
		return err
	}
	expires := ks.current.cert.NotAfter
	switch {
	case ks.next == nil && now.Add(spPrepareBefore).After(expires):
		if err := prepareSPKey(ctx, pool, ko, now); err != nil && !isConflict(err) {
			return err
		}
	case ks.next != nil && (now.Sub(ks.next.created) >= spPublishFor || now.Add(spSwitchBefore).After(expires)):
		if err := switchSPKey(ctx, pool, ko); err != nil && !isConflict(err) {
			return err
		}
	}
	if ks.prev != nil && now.After(ks.prev.cert.NotAfter) {
		return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `UPDATE plugin_shib_sp SET prev_key_id=NULL, changed_at=now() WHERE id=1 AND prev_key_id=$1`, ks.prev.keyID)
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
			return ko.Delete(ctx, tx, ks.prev.keyID)
		})
	}
	return nil
}

func isConflict(err error) bool {
	var ae *apperr.Error
	return errors.As(err, &ae) && ae.Status == 409
}

// fingerprintDER is the SHA-256 of a certificate in DER (hex).
func fingerprintDER(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// spMetadata adds the prepared successor to the metadata of the service
// provider: identity providers learn its certificate before it is used
// (the key descriptors are made by the library, as for the current pair).
func spMetadata(sp *saml.ServiceProvider, next *spPair) *saml.EntityDescriptor {
	md := sp.Metadata()
	if next == nil {
		return md
	}
	other := *sp
	other.Key, other.Certificate = next.key, next.cert
	extra := other.Metadata()
	for i := range md.SPSSODescriptors {
		if i < len(extra.SPSSODescriptors) {
			md.SPSSODescriptors[i].KeyDescriptors = append(md.SPSSODescriptors[i].KeyDescriptors, extra.SPSSODescriptors[i].KeyDescriptors...)
		}
	}
	return md
}
