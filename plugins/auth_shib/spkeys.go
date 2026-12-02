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
	"github.com/mtsonline/enterprisewiki/internal/secrets"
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

func init() {
	// the successor and the predecessor are sealed like the current key
	secrets.Register(secrets.Column{Table: "plugin_shib_sp", Key: "id::text || ':next'", Value: "next_key_pem", Text: true, OwnEntry: true})
	secrets.Register(secrets.Column{Table: "plugin_shib_sp", Key: "id::text || ':prev'", Value: "prev_key_pem", Text: true, OwnEntry: true})
}

var (
	spNextAAD = secrets.AAD("plugin_shib_sp", "1:next")
	spPrevAAD = secrets.AAD("plugin_shib_sp", "1:prev")
)

// spPair is one key pair with its self-signed certificate.
type spPair struct {
	key     *rsa.PrivateKey
	cert    *x509.Certificate
	created time.Time
}

// spKeys are the current pair, a prepared successor and the predecessor.
type spKeys struct {
	current, next, prev *spPair
	loaded              time.Time
}

// newSPPair makes a key pair and a self-signed certificate valid from now.
func newSPPair(now time.Time) (keyPEM, certPEM string, err error) {
	key, err := rsa.GenerateKey(rand.Reader, spKeyBits)
	if err != nil {
		return "", "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return "", "", err
	}
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "Enterprise Wiki SAML SP"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(spKeyValidity),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return "", "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})),
		string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), nil
}

// parseSPPair opens a sealed key and parses the pair.
func parseSPPair(box *secrets.Box, keyPEM, certPEM, aad string, created time.Time) (*spPair, error) {
	plain, err := box.OpenString(keyPEM, aad)
	if err != nil {
		return nil, fmt.Errorf("SAML key pair: %w", err)
	}
	kb, _ := pem.Decode([]byte(plain))
	cb, _ := pem.Decode([]byte(certPEM))
	if kb == nil || cb == nil {
		return nil, errors.New("stored SAML key pair is invalid")
	}
	key, err := x509.ParsePKCS1PrivateKey(kb.Bytes)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(cb.Bytes)
	if err != nil {
		return nil, err
	}
	return &spPair{key: key, cert: cert, created: created}, nil
}

// loadSPKeys reads the pairs, making the first one when there is none.
func loadSPKeys(ctx context.Context, pool *pgxpool.Pool, box *secrets.Box) (*spKeys, error) {
	var (
		keyPEM, certPEM            string
		nextKey, nextCert, prevKey *string
		prevCert                   *string
		created                    time.Time
		nextCreated                *time.Time
	)
	read := func() error {
		return pool.QueryRow(ctx, `SELECT key_pem, cert_pem, created_at, next_key_pem, next_cert_pem, next_created_at, prev_key_pem, prev_cert_pem
			FROM plugin_shib_sp WHERE id=1`).Scan(&keyPEM, &certPEM, &created, &nextKey, &nextCert, &nextCreated, &prevKey, &prevCert)
	}
	err := read()
	if errors.Is(err, pgx.ErrNoRows) {
		k, c, err := newSPPair(time.Now())
		if err != nil {
			return nil, err
		}
		sealed, err := box.SealString(k, spKeyAAD)
		if err != nil {
			return nil, err
		}
		// two nodes at once: the first one wins, both read it back
		if _, err := pool.Exec(ctx, `INSERT INTO plugin_shib_sp(id, key_pem, cert_pem) VALUES (1,$1,$2) ON CONFLICT (id) DO NOTHING`, sealed, c); err != nil {
			return nil, err
		}
		err = read()
		if err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	ks := &spKeys{loaded: time.Now()}
	if ks.current, err = parseSPPair(box, keyPEM, certPEM, spKeyAAD, created); err != nil {
		return nil, err
	}
	if nextKey != nil && nextCert != nil && nextCreated != nil {
		if ks.next, err = parseSPPair(box, *nextKey, *nextCert, spNextAAD, *nextCreated); err != nil {
			return nil, err
		}
	}
	if prevKey != nil && prevCert != nil {
		if ks.prev, err = parseSPPair(box, *prevKey, *prevCert, spPrevAAD, time.Time{}); err != nil {
			return nil, err
		}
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
	ks, err := loadSPKeys(ctx, p.pool, p.box)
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
// publication starts again). 409 without a current pair.
func prepareSPKey(ctx context.Context, pool *pgxpool.Pool, box *secrets.Box, now time.Time) error {
	k, c, err := newSPPair(now)
	if err != nil {
		return err
	}
	sealed, err := box.SealString(k, spNextAAD)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE plugin_shib_sp SET next_key_pem=$1, next_cert_pem=$2, next_created_at=$3, changed_at=now()
			WHERE id=1`, sealed, c, now)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return apperr.Conflict("there is no key pair yet")
		}
		return audit.Log(ctx, tx, "auth.shib.sp_prepare", "settings", 0, nil, map[string]any{"fingerprint": fingerprintPEM(c)})
	})
}

// switchSPKey makes the prepared successor the current pair; the current
// one becomes the previous pair (it still decrypts). Each sealed key is
// bound to its place, so the keys are opened and sealed again for their
// new places. 409 without a successor.
func switchSPKey(ctx context.Context, pool *pgxpool.Pool, box *secrets.Box) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var curKey, curCert string
		var nextKey, nextCert *string
		var nextCreated *time.Time
		err := tx.QueryRow(ctx, `SELECT key_pem, cert_pem, next_key_pem, next_cert_pem, next_created_at FROM plugin_shib_sp WHERE id=1 FOR UPDATE`).
			Scan(&curKey, &curCert, &nextKey, &nextCert, &nextCreated)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.Conflict("there is no key pair yet")
		}
		if err != nil {
			return err
		}
		if nextKey == nil || nextCert == nil || nextCreated == nil {
			return apperr.Conflict("no new key pair is prepared")
		}
		cur, err := box.OpenString(curKey, spKeyAAD)
		if err != nil {
			return err
		}
		nxt, err := box.OpenString(*nextKey, spNextAAD)
		if err != nil {
			return err
		}
		asPrev, err := box.SealString(cur, spPrevAAD)
		if err != nil {
			return err
		}
		asCur, err := box.SealString(nxt, spKeyAAD)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE plugin_shib_sp SET key_pem=$1, cert_pem=$2, created_at=$3, prev_key_pem=$4, prev_cert_pem=$5,
			next_key_pem=NULL, next_cert_pem=NULL, next_created_at=NULL, changed_at=now() WHERE id=1`, asCur, *nextCert, *nextCreated, asPrev, curCert); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "auth.shib.sp_switch", "settings", 0, map[string]any{"fingerprint": fingerprintPEM(curCert)}, map[string]any{"fingerprint": fingerprintPEM(*nextCert)})
	})
}

// renewSPKeys is the yearly renewal (worker): prepare a successor before
// the current pair expires, switch once it was published long enough, and
// drop the previous pair once its certificate has expired.
func renewSPKeys(ctx context.Context, pool *pgxpool.Pool, box *secrets.Box, now time.Time) error {
	// no key pair yet (SAML never used): nothing to renew, none is made here
	exists := false
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_shib_sp WHERE id=1)`).Scan(&exists); err != nil || !exists {
		return err
	}
	ks, err := loadSPKeys(ctx, pool, box)
	if err != nil {
		return err
	}
	expires := ks.current.cert.NotAfter
	switch {
	case ks.next == nil && now.Add(spPrepareBefore).After(expires):
		if err := prepareSPKey(ctx, pool, box, now); err != nil && !isConflict(err) {
			return err
		}
	case ks.next != nil && (now.Sub(ks.next.created) >= spPublishFor || now.Add(spSwitchBefore).After(expires)):
		if err := switchSPKey(ctx, pool, box); err != nil && !isConflict(err) {
			return err
		}
	}
	if ks.prev != nil && now.After(ks.prev.cert.NotAfter) {
		_, err := pool.Exec(ctx, `UPDATE plugin_shib_sp SET prev_key_pem=NULL, prev_cert_pem=NULL, changed_at=now() WHERE id=1`)
		return err
	}
	return nil
}

func isConflict(err error) bool {
	var ae *apperr.Error
	return errors.As(err, &ae) && ae.Status == 409
}

// fingerprintPEM is the SHA-256 of a certificate (hex), for the audit log.
func fingerprintPEM(certPEM string) string {
	b, _ := pem.Decode([]byte(certPEM))
	if b == nil {
		return ""
	}
	return fingerprintDER(b.Bytes)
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
