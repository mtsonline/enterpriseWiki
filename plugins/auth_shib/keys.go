package auth_shib

import (
	"context"
	"crypto/x509"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	"github.com/mtsonline/enterprisewiki/internal/keys"
)

// spInventory names the key pair of the service provider in the inventory
// of keys. It signs requests and decrypts the assertions of the identity
// provider (RSA key transport): recorded assertions could be decrypted by a
// quantum computer later, and SAML has no post-quantum method yet, so the
// light is red with that honest note.
func spInventory(host *coreplugin.Host) keys.Source {
	return func(ctx context.Context) ([]keys.Item, error) {
		// acl: administrative inventory (core.keys.view), facts only, no key
		r, err := readSPRow(ctx, host.DB, false)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil // made with the first sign-in
		}
		if err != nil {
			return nil, err
		}
		ko := host.OwnKeys()
		ids := []int64{r.current}
		if r.next != nil {
			ids = append(ids, *r.next)
		}
		if r.prev != nil {
			ids = append(ids, *r.prev)
		}
		sealed, err := ko.Sealed(ctx, host.DB, ids)
		if err != nil {
			return nil, err
		}
		item := func(id, purpose string, keyID int64, created *time.Time) (keys.Item, error) {
			it := keys.Item{ID: id, Kind: "key", Purpose: purpose, Algorithm: "?", Store: keys.StoreDatabase,
				Protected: sealed[keyID], Created: created, Light: keys.Red, Advice: "auth.shib.keys_sp_advice"}
			k, err := ko.Get(ctx, host.DB, keyID)
			if err != nil {
				return it, err
			}
			if c, err := x509.ParseCertificate(k.Public); err == nil {
				it.Algorithm, it.Light = keys.CertificateFacts(c, true, time.Now())
				it.Expires = &c.NotAfter
			}
			return it, nil
		}
		cur, err := item(spKeyName, "auth.shib.keys_sp", r.current, &r.createdAt)
		if err != nil {
			return nil, err
		}
		out := []keys.Item{cur}
		if r.next != nil {
			it, err := item(spKeyName+"-next", "auth.shib.keys_sp_next", *r.next, r.nextCreated)
			if err != nil {
				return nil, err
			}
			out = append(out, it)
		}
		if r.prev != nil {
			it, err := item(spKeyName+"-previous", "auth.shib.keys_sp_previous", *r.prev, nil)
			if err != nil {
				return nil, err
			}
			out = append(out, it)
		}
		return out, nil
	}
}
