package auth_shib

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	"github.com/mtsonline/enterprisewiki/internal/keys"
	"github.com/mtsonline/enterprisewiki/internal/secrets"
)

// spInventory names the key pair of the service provider in the inventory
// of keys. It signs requests and decrypts the assertions of the identity
// provider (RSA key transport): recorded assertions could be decrypted by a
// quantum computer later, and SAML has no post-quantum method yet, so the
// light is red with that honest note.
func spInventory(host *coreplugin.Host) keys.Source {
	return func(ctx context.Context) ([]keys.Item, error) {
		var keyPEM, certPEM string
		var nextKey, nextCert, prevKey, prevCert *string
		var created time.Time
		var nextCreated *time.Time
		// acl: administrative inventory (core.keys.view), facts only, no key
		err := host.DB.QueryRow(ctx, `SELECT key_pem, cert_pem, created_at, next_key_pem, next_cert_pem, next_created_at, prev_key_pem, prev_cert_pem
			FROM plugin_shib_sp WHERE id=1`).Scan(&keyPEM, &certPEM, &created, &nextKey, &nextCert, &nextCreated, &prevKey, &prevCert)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil // made with the first sign-in
		}
		if err != nil {
			return nil, err
		}
		item := func(id, purpose, key, cert string, created *time.Time) keys.Item {
			it := keys.Item{ID: id, Kind: "key", Purpose: purpose, Algorithm: "?", Store: keys.StoreDatabase,
				Protected: secrets.Sealed([]byte(key)), Created: created, Light: keys.Red, Advice: "auth.shib.keys_sp_advice"}
			if b, _ := pem.Decode([]byte(cert)); b != nil {
				if c, err := x509.ParseCertificate(b.Bytes); err == nil {
					it.Algorithm, it.Light = keys.CertificateFacts(c, true, time.Now())
					it.Expires = &c.NotAfter
				}
			}
			return it
		}
		out := []keys.Item{item("auth.shib/sp", "auth.shib.keys_sp", keyPEM, certPEM, &created)}
		if nextKey != nil && nextCert != nil {
			out = append(out, item("auth.shib/sp-next", "auth.shib.keys_sp_next", *nextKey, *nextCert, nextCreated))
		}
		if prevKey != nil && prevCert != nil {
			out = append(out, item("auth.shib/sp-previous", "auth.shib.keys_sp_previous", *prevKey, *prevCert, nil))
		}
		return out, nil
	}
}
