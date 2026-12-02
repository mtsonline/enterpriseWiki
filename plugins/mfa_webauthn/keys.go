package mfa_webauthn

import (
	"context"

	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	"github.com/mtsonline/enterprisewiki/internal/keys"
)

// passkeyInventory counts the passkeys and security keys of the users in
// the inventory of keys, for information: the wiki keeps only their public
// keys.
func passkeyInventory(host *coreplugin.Host) keys.Source {
	return func(ctx context.Context) ([]keys.Item, error) {
		n := 0
		// acl: administrative inventory (core.keys.view), a count only
		if err := host.DB.QueryRow(ctx, `SELECT count(*) FROM plugin_webauthn_credentials`).Scan(&n); err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, nil
		}
		return []keys.Item{{ID: "mfa.webauthn/credentials", Kind: "public", Purpose: "mfa.webauthn.keys_purpose", Algorithm: "WebAuthn (ES256 / EdDSA / RS256)",
			Store: keys.StoreNone, Protected: true, Count: &n}}, nil
	}
}
