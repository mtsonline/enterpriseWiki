package app

import (
	"context"
	"crypto/x509"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/keys"
)

// setUpKeyStores sets up the external key stores named in config.yaml
// (secrets.openbao) and the choice of the store for new keys
// (secrets.key_store). The server of OpenBao is checked against its own
// trust list, changed only through requests like every trust list.
func (a *App) setUpKeyStores(cfg *config.Store) {
	a.KeyStore.MakeIn(func() string { return cfg.Get().Secrets.KeyStore })
	if cfg.Get().Secrets.OpenBao.Address == "" {
		return
	}
	_ = a.Keys.RegisterTrustPurpose(keys.TrustPurpose{ID: keys.TrustOpenBao, Owner: "core", Label: "keys.trust.core.keys.openbao"})
	a.KeyStore.AddDriver(keys.NewOpenBaoDriver(
		func() config.OpenBao { return cfg.Get().Secrets.OpenBao },
		func(ctx context.Context) (*x509.CertPool, error) { return keys.TrustPool(ctx, a.DB, keys.TrustOpenBao) }))
}
