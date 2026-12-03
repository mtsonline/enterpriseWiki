package signature_smime

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/keys"
	"github.com/mtsonline/enterprisewiki/internal/secrets"
)

// inventory names the certificates in the inventory of keys: each one of
// the organisation, the personal ones counted. Their keys only sign (mail
// and evidence), so RSA or ECDSA is yellow; expired or weak is red.
func (p *Plugin) inventory(ctx context.Context) ([]keys.Item, error) {
	// acl: administrative inventory (core.keys.view), facts only, no key
	rows, err := p.host.DB.Query(ctx, `SELECT id, user_id IS NULL, chain, key, created_at, not_after FROM plugin_smime_certs ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := p.now()
	out := []keys.Item{}
	personal := 0
	sealed := true
	var soonest *time.Time
	light := keys.Yellow
	for rows.Next() {
		var id int64
		var org bool
		var chain string
		var key []byte
		var created, notAfter time.Time
		if err := rows.Scan(&id, &org, &chain, &key, &created, &notAfter); err != nil {
			return nil, err
		}
		algorithm, l := "?", keys.Red
		if b, _ := pem.Decode([]byte(chain)); b != nil {
			if c, err := x509.ParseCertificate(b.Bytes); err == nil {
				algorithm, l = keys.CertificateFacts(c, false, now)
			}
		}
		if !org {
			personal++
			sealed = sealed && secrets.Sealed(key)
			if soonest == nil || notAfter.Before(*soonest) {
				soonest = &notAfter
			}
			if l == keys.Red {
				light = keys.Red
			}
			continue
		}
		it := keys.Item{ID: fmt.Sprintf("%s/org@%d", ID, id), Kind: "certificate", Purpose: "signature.smime.keys_org", Algorithm: algorithm,
			Store: keys.StoreDatabase, Protected: secrets.Sealed(key), Created: &created, Expires: &notAfter, Light: l}
		if keys.Expired(&notAfter, now) {
			it.Advice = "signature.smime.keys_renew"
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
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
