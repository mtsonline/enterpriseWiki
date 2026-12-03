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
		var created time.Time
		// acl: administrative inventory (core.keys.view), facts only, no key
		err := host.DB.QueryRow(ctx, `SELECT key_pem, cert_pem, created_at FROM plugin_shib_sp WHERE id=1`).Scan(&keyPEM, &certPEM, &created)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil // made with the first sign-in
		}
		if err != nil {
			return nil, err
		}
		it := keys.Item{ID: "auth.shib/sp", Kind: "key", Purpose: "auth.shib.keys_sp", Algorithm: "?", Store: keys.StoreDatabase,
			Protected: secrets.Sealed([]byte(keyPEM)), Created: &created, Light: keys.Red, Advice: "auth.shib.keys_sp_advice"}
		if b, _ := pem.Decode([]byte(certPEM)); b != nil {
			if c, err := x509.ParseCertificate(b.Bytes); err == nil {
				it.Algorithm, it.Light = keys.CertificateFacts(c, true, time.Now())
				it.Expires = &c.NotAfter
			}
		}
		return []keys.Item{it}, nil
	}
}
