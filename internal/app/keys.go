package app

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/keys"
	"github.com/mtsonline/enterprisewiki/internal/license"
	"github.com/mtsonline/enterprisewiki/internal/secrets"
	"github.com/mtsonline/enterprisewiki/internal/signature"
)

// registerCoreKeys names the keys and secrets of the core in the inventory
// (internal/keys): the keys of the key store (the seal of signatures), the vault, the columns of
// secrets registered by the core and plugins, the keys that check license
// keys and the SSH keys of the users (counted, for information).
func (a *App) registerCoreKeys(box *secrets.Box) {
	// the seal of signatures is renewed by a new version (K2a): it seals
	// from then on, the evidence sealed before keeps naming the old one,
	// which only verifies
	_ = a.Keys.RegisterRenewal("core", signature.SealKey, func(ctx context.Context, tx pgx.Tx) error {
		k, err := a.KeyStore.RotateHybrid(ctx, tx, "core", signature.SealKey)
		if err != nil {
			return err
		}
		return audit.Log(ctx, tx, "keys.renew", "key", k.ID, nil, map[string]any{"key": k.Ref()})
	})
	a.Keys.Register("core", func(ctx context.Context) ([]keys.Item, error) {
		// the key store: the seal key of signatures and, step by step,
		// the keys of the plugins (each listed under its owner)
		items, err := a.KeyStore.Inventory(ctx, a.DB)
		if err != nil {
			return nil, err
		}
		vault := vaultKey(box)
		// without a backup of these keys, the secrets are lost with the
		// key file (backups are made in the site main, as the key file
		// belongs to the instance)
		if box.HasKey() && a.Site == "main" {
			last, err := keys.LastBackup(ctx, a.DB)
			if err != nil {
				return nil, err
			}
			if last == nil || last.Fingerprint != box.Fingerprint() {
				vault.Advice = "keys.advice.vault_backup"
			}
		}
		items = append(items, vault)
		cols, err := secretColumns(ctx, a, box)
		if err != nil {
			return nil, err
		}
		items = append(items, cols...)
		for i, k := range license.PublicKeys {
			// hybrid (K3): green; the key of the test versions is yellow
			// with the note that the key of the release replaces it
			it := keys.Item{ID: fmt.Sprintf("core/license@%d", i+1), Kind: "key", Purpose: "keys.purpose.license",
				Algorithm: "Ed25519 + ML-DSA-65", Store: keys.StoreProgram, Protected: true, Light: keys.Green}
			if k.Test {
				it.Light, it.Advice = keys.Yellow, "keys.advice.license_test"
			}
			items = append(items, it)
		}
		ssh, err := a.sshKeys(ctx)
		if err != nil {
			return nil, err
		}
		items = append(items, ssh...)
		// the trust lists (K2d) and a CA of the mail settings outside them
		trusted, err := a.Keys.TrustItems(ctx, a.DB)
		if err != nil {
			return nil, err
		}
		items = append(items, trusted...)
		if a.Site == "main" {
			pk, err := a.sdkPackageKeyItems(ctx)
			if err != nil {
				return nil, err
			}
			items = append(items, pk...)
		}
		if m := a.Config.Get().Mail; m.SMTP.CA != "" || m.Bounce.CA != "" {
			pool, err := keys.TrustPool(ctx, a.DB, TrustMail)
			if err != nil {
				return nil, err
			}
			items = append(items, keys.ConfigCAItem("core/mail-ca", "keys.purpose.mail_ca", pool != nil))
		}
		if a.Config.Get().Secrets.OpenBao.CA != "" {
			pool, err := keys.TrustPool(ctx, a.DB, keys.TrustOpenBao)
			if err != nil {
				return nil, err
			}
			items = append(items, keys.ConfigCAItem("core/openbao-ca", "keys.purpose.openbao_ca", pool != nil))
		}
		return items, nil
	})
}

// vaultKey: the key of the vault (secrets.mode). In the mode plain there
// is none: the secrets are protected by the access to the database only,
// as chosen (encryption is offered, never required).
func vaultKey(box *secrets.Box) keys.Item {
	it := keys.Item{ID: "core/vault", Kind: "key", Purpose: "keys.purpose.vault", Store: keys.StoreKeyFile, Light: keys.Green}
	switch box.Mode() {
	case secrets.ModeAES:
		it.Algorithm = "AES-256-GCM"
	case secrets.ModePQ:
		it.Algorithm = "ML-KEM-1024 + X25519 + AES-256-GCM"
	default:
		return keys.Item{ID: "core/vault", Kind: "key", Purpose: "keys.purpose.vault", Algorithm: "plain", Store: keys.StoreUnsealed, Advice: "keys.advice.vault_plain"}
	}
	// the key file itself is wrapped with a password (Argon2id) and/or
	// bound to the TPM of the server, or neither
	it.Protected = box.Wrapped() || box.TPMBound()
	if box.TPMBound() {
		it.Store = keys.StoreTPM
	}
	if !it.Protected {
		it.Advice = "keys.advice.vault_password"
	}
	return it
}

// secretColumns: each registered column of secrets in use, with the number
// of values; protected when all of them are sealed.
func secretColumns(ctx context.Context, a *App, box *secrets.Box) ([]keys.Item, error) {
	out := []keys.Item{}
	for _, c := range secrets.Columns() {
		if c.OwnEntry {
			continue
		}
		st, err := secrets.CountColumn(ctx, a.DB, c)
		if err != nil {
			return nil, err
		}
		n := st.Plain + st.AES + st.PQ
		if n == 0 {
			continue
		}
		purpose := c.Purpose
		if purpose == "" {
			purpose = "keys.purpose.secrets"
		}
		it := keys.Item{ID: "core/secrets." + c.Table, Kind: "secrets", Purpose: purpose, Algorithm: "HMAC-SHA256 / TOTP",
			Store: keys.StoreDatabase, Protected: st.Plain == 0, Count: &n, Light: keys.Green}
		if st.Plain > 0 && box.Mode() != secrets.ModePlain {
			it.Advice = "keys.advice.rewrap"
		}
		out = append(out, it)
	}
	return out, nil
}

// sshKeys: the public SSH keys of the users, counted by type (for
// information: they let people in, the wiki holds no secret of them).
func (a *App) sshKeys(ctx context.Context) ([]keys.Item, error) {
	rows, err := a.DB.Query(ctx, `SELECT split_part(public_key, ' ', 1), count(*) FROM ssh_keys GROUP BY 1 ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []keys.Item{}
	for rows.Next() {
		var typ string
		var n int
		if err := rows.Scan(&typ, &n); err != nil {
			return nil, err
		}
		out = append(out, keys.Item{ID: "core/ssh." + typ, Kind: "public", Purpose: "keys.purpose.ssh", Algorithm: typ, Store: keys.StoreNone, Protected: true, Count: &n})
	}
	return out, rows.Err()
}
