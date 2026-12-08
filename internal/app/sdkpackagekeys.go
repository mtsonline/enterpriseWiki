package app

// The keys of the organization for packages of SDK plugins (plan P5b,
// level organization). They hold for the whole instance, so only an
// instance administrator on the main site may ask to change them, and
// only through a request under the policy of the action (k of n or a
// fixed order, keys/approvals.go): nobody adds a key alone. Every change
// goes into the key log.

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/keys"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	"github.com/mtsonline/enterprisewiki/sdk/pkg"
)

// ActionSDKPackageKeys is the critical action that adds or removes a key
// of the organization for packages.
const ActionSDKPackageKeys = "core.plugins.sdk.keys"

// packageKeyParams are the parameters of a change: add the key (base64)
// with a name, or remove the one with the key id.
type packageKeyParams struct {
	Add    string `json:"add,omitempty"`
	Name   string `json:"name,omitempty"`
	KeyID  string `json:"key_id,omitempty"` // of Add, filled in by Check
	Remove string `json:"remove,omitempty"`
}

// registerSDKPackageKeys makes the action known on the main site only (the
// keys hold for the whole instance).
func (a *App) registerSDKPackageKeys() {
	if a.Site != "main" {
		return
	}
	a.Keys.RegisterAction(ActionSDKPackageKeys, keys.Action{
		Check: func(ctx context.Context, q db.Querier, raw json.RawMessage) (json.RawMessage, error) {
			if a.Site != "main" || !identity.From(ctx).Instance() {
				return nil, apperr.Forbidden("only instance administrators on the main site can change the keys for plugin packages")
			}
			var in packageKeyParams
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, apperr.BadRequest("invalid parameters")
			}
			switch {
			case in.Add != "" && in.Remove == "":
				k, err := pkg.ParsePublicKey(in.Add)
				if err != nil {
					return nil, apperr.BadRequest("%s", err.Error())
				}
				name := strings.TrimSpace(in.Name)
				if name == "" || len([]rune(name)) > 200 || strings.ContainsFunc(name, unicode.IsControl) {
					return nil, apperr.BadRequest("give the key a name of 1 to 200 characters on one line")
				}
				if slices.ContainsFunc(sdkplugins.OfficialPackageKeys, func(o pkg.PublicKey) bool { return bytes.Equal(o, k) }) {
					return nil, apperr.BadRequest("this is a key of the project; the wiki trusts it already")
				}
				return json.Marshal(packageKeyParams{Add: k.String(), Name: name, KeyID: k.ID()})
			case in.Remove != "" && in.Add == "":
				var exists bool
				if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sdk_package_keys WHERE key_id=$1)`, in.Remove).Scan(&exists); err != nil {
					return nil, err
				}
				if !exists {
					return nil, apperr.NotFound("key")
				}
				return json.Marshal(packageKeyParams{Remove: in.Remove})
			}
			return nil, apperr.BadRequest("add a key or remove one")
		},
		Run: func(ctx context.Context, tx pgx.Tx, req *keys.Request) error {
			var in packageKeyParams
			if err := json.Unmarshal(req.Params, &in); err != nil {
				return err
			}
			if in.Remove != "" {
				if _, err := tx.Exec(ctx, `DELETE FROM sdk_package_keys WHERE key_id=$1`, in.Remove); err != nil {
					return err
				}
				return keys.AppendLog(ctx, tx, keys.EventTrust, ActionSDKPackageKeys, map[string]any{"request": req.ID, "removed": in.Remove})
			}
			k, err := pkg.ParsePublicKey(in.Add) // checked again: the parameters waited in the database
			if err != nil || k.ID() != in.KeyID {
				return apperr.BadRequest("the key of the request cannot be read")
			}
			if _, err := tx.Exec(ctx, `INSERT INTO sdk_package_keys(key_id, public_key, name, added_by, request_id)
				VALUES ($1,$2,$3,$4,$5) ON CONFLICT (key_id) DO NOTHING`, k.ID(), k.String(), in.Name, req.RequestedBy, req.ID); err != nil {
				return err
			}
			return keys.AppendLog(ctx, tx, keys.EventTrust, ActionSDKPackageKeys, map[string]any{"request": req.ID, "added": k.ID(), "name": in.Name})
		},
	})
}

// sdkPackageKeyItems are the keys for plugin packages in the inventory:
// the project's, built into the program, and the organization's (public
// keys only: nothing secret is kept here).
func (a *App) sdkPackageKeyItems(ctx context.Context) ([]keys.Item, error) {
	var out []keys.Item
	for _, k := range sdkplugins.OfficialPackageKeys {
		out = append(out, keys.Item{ID: "core/sdk-package-official:" + k.ID()[:16], Kind: "key", Purpose: "keys.purpose.sdk_package_official",
			Algorithm: "Ed25519 + ML-DSA-65", Store: keys.StoreProgram, Protected: true, Light: keys.Green})
	}
	ks, err := sdkplugins.PackageKeys(ctx, a.DB)
	if err != nil {
		return nil, err
	}
	for _, k := range ks {
		added := k.AddedAt
		out = append(out, keys.Item{ID: "core/sdk-package-key:" + k.KeyID[:16], Kind: "key", Purpose: "keys.purpose.sdk_package",
			Algorithm: "Ed25519 + ML-DSA-65", Store: keys.StoreNone, Protected: true, Created: &added, Light: keys.Green})
	}
	return out, nil
}
