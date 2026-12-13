package signature_smime

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/keys"
)

// inventory names the certificates in the inventory of keys: each one of
// the organisation, the personal ones counted. Their keys only sign (mail
// and evidence), so RSA or ECDSA is yellow; expired or weak is red.
func (p *Plugin) inventory(ctx context.Context) ([]keys.Item, error) {
	// acl: administrative inventory (core.keys.view), facts only, no key
	rows, err := p.host.DB.Query(ctx, `SELECT id, user_id IS NULL, chain, key_id, key_name, created_at, not_after, revocation = 'revoked' FROM plugin_smime_certs ORDER BY id`)
	if err != nil {
		return nil, err
	}
	type row struct {
		id, keyID         int64
		org               bool
		chain, keyName    string
		created, notAfter time.Time
		revoked           bool
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		return x, r.Scan(&x.id, &x.org, &x.chain, &x.keyID, &x.keyName, &x.created, &x.notAfter, &x.revoked)
	})
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(list))
	for i, x := range list {
		ids[i] = x.keyID
	}
	// whether the vault seals each secret part (the parts stay in the store)
	sealedKeys, err := p.host.OwnKeys().Sealed(ctx, p.host.DB, ids)
	if err != nil {
		return nil, err
	}
	now := p.now()
	out := []keys.Item{}
	personal := 0
	sealed := true
	var soonest *time.Time
	light := keys.Yellow
	for _, x := range list {
		algorithm, l := "?", keys.Red
		if b, _ := pem.Decode([]byte(x.chain)); b != nil {
			if c, err := x509.ParseCertificate(b.Bytes); err == nil {
				algorithm, l = keys.CertificateFacts(c, false, now)
			}
		}
		if x.revoked {
			l = keys.Red // taken back by its authority: it signs no more
		}
		if !x.org {
			personal++
			sealed = sealed && sealedKeys[x.keyID]
			if soonest == nil || x.notAfter.Before(*soonest) {
				soonest = &x.notAfter
			}
			if l == keys.Red {
				light = keys.Red
			}
			continue
		}
		created, notAfter := x.created, x.notAfter
		it := keys.Item{ID: fmt.Sprintf("%s#%d", x.keyName, x.id), Kind: "certificate", Purpose: "signature.smime.keys_org", Algorithm: algorithm,
			Store: keys.StoreDatabase, Protected: sealedKeys[x.keyID], Created: &created, Expires: &notAfter, Light: l}
		if keys.Expired(&notAfter, now) {
			it.Advice = "signature.smime.keys_renew"
		}
		if x.revoked {
			it.Advice = "signature.smime.keys_revoked"
		}
		out = append(out, it)
	}
	if personal > 0 {
		it := keys.Item{ID: ID + "/personal", Kind: "certificate", Purpose: "signature.smime.keys_personal", Algorithm: "RSA / ECDSA",
			Store: keys.StoreDatabase, Protected: sealed, Count: &personal, Expires: soonest, Light: light}
		if light == keys.Red {
			it.Advice = "signature.smime.keys_renew"
		}
		out = append(out, it)
	}
	return out, nil
}

// keyName is the name of the key store for a new certificate (decision of
// the project owner, 04.12.2026): a renewal (same holder, the same
// addresses) is the next version of the name of the certificate it renews;
// any other certificate gets a name of its own, org-<n> for the
// organisation, user-<id>-<n> for a person. The caller holds the lock of
// the names (upload), so two uploads never take the same new name.
func (p *Plugin) keyName(ctx context.Context, tx pgx.Tx, owner *int64, emails []string) (string, error) {
	var name string
	err := tx.QueryRow(ctx, `SELECT key_name FROM plugin_smime_certs WHERE user_id IS NOT DISTINCT FROM $1 AND emails @> $2 AND emails <@ $2
		ORDER BY not_before DESC, id DESC LIMIT 1`, owner, emails).Scan(&name)
	if err == nil {
		return name, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	prefix := ID + "/org-"
	if owner != nil {
		prefix = fmt.Sprintf("%s/user-%d-", ID, *owner)
	}
	var n int
	// the next number of the holder; numbers are not taken again while a
	// certificate with them exists
	if err := tx.QueryRow(ctx, `SELECT coalesce(max(substring(key_name FROM length($1) + 1)::int), 0) + 1 FROM plugin_smime_certs
		WHERE key_name LIKE $1 || '%' AND substring(key_name FROM length($1) + 1) ~ '^[0-9]+$'`, prefix).Scan(&n); err != nil {
		return "", err
	}
	return prefix + strconv.Itoa(n), nil
}
