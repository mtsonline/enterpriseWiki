package app

import (
	"context"
	"crypto/x509"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/keys"
	"github.com/mtsonline/enterprisewiki/internal/tlsutil"
)

// setUpKeyStores sets up the external key stores named in config.yaml
// (secrets.pkcs11, secrets.openbao) and the choice of the store for new keys
// (secrets.key_store).
//
// The server of OpenBao is checked against its own trust list, changed
// only through requests like every trust list. While the list is empty, a
// CA of config.yaml counts (shown as not approved), so a new wiki can make
// its seal in OpenBao before any request can be signed. A change of the
// list takes effect only if the server is still trusted afterwards: every
// vote is sealed, so a list that cut the wiki off from OpenBao could not be
// changed back.
func (a *App) setUpKeyStores(cfg *config.Store) {
	a.KeyStore.MakeIn(func() string { return cfg.Get().Secrets.KeyStore })
	if cfg.Get().Secrets.PKCS11.Socket != "" {
		a.KeyStore.AddDriver(keys.NewPKCS11Driver(func() config.PKCS11 { return cfg.Get().Secrets.PKCS11 }))
	}
	if cfg.Get().Secrets.OpenBao.Address == "" {
		return
	}
	bao := keys.NewOpenBaoDriver(
		func() config.OpenBao { return cfg.Get().Secrets.OpenBao },
		func(ctx context.Context) (*x509.CertPool, error) {
			pool, err := keys.TrustPool(ctx, a.DB, keys.TrustOpenBao)
			if err != nil || pool != nil {
				return pool, err
			}
			return openBaoConfigCA(cfg.Get().Secrets.OpenBao)
		})
	a.KeyStore.AddDriver(bao)
	_ = a.Keys.RegisterTrustPurpose(keys.TrustPurpose{ID: keys.TrustOpenBao, Owner: "core", Label: "keys.trust.core.keys.openbao",
		OnChange: func(ctx context.Context, _ pgx.Tx, pool *x509.CertPool) error {
			if pool == nil {
				ca, err := openBaoConfigCA(cfg.Get().Secrets.OpenBao)
				if err != nil {
					return err
				}
				pool = ca
			}
			return bao.CheckTrust(ctx, pool)
		}})
}

// openBaoConfigCA is the pool of the CA in config.yaml (with the system
// certificates), or nil (the system certificates only).
func openBaoConfigCA(c config.OpenBao) (*x509.CertPool, error) {
	if c.CA == "" {
		return nil, nil
	}
	return tlsutil.Pool(c.CA)
}
