package app

// The revocation list of the project in the wiki (plan P5b, part 3): the
// administration takes a list the project signed (as a file; fetching it
// comes with the release process), the wiki keeps the newest and checks
// every package against it when it reads one (sdkplugins.PackageTrust).
// Installed plugins on the list are switched off in the same transaction;
// their data stays, and they cannot be switched on while revoked.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	"github.com/mtsonline/enterprisewiki/sdk/pkg"
)

// SDKRevocations is the revocation list the wiki has.
type SDKRevocations struct {
	// Serial 0: the wiki has no list yet.
	Serial  int64            `json:"serial"`
	Issued  *time.Time       `json:"issued,omitempty"`
	TakenAt *time.Time       `json:"taken_at,omitempty"`
	Entries []pkg.Revocation `json:"entries"`
	// SwitchedOff: the installed plugins taking this list switched off
	// (only in the answer to taking it).
	SwitchedOff []string `json:"switched_off,omitempty"`
}

// SDKRevocationList returns the revocation list the wiki has.
func (a *App) SDKRevocationList(ctx context.Context) (*SDKRevocations, error) {
	if a.Site != "main" || a.Instance == nil {
		return nil, apperr.Forbidden("packages of SDK plugins are installed on the main site")
	}
	r, err := sdkplugins.Revocations(ctx, a.Instance.Shared)
	if err != nil || r == nil {
		return &SDKRevocations{Entries: []pkg.Revocation{}}, err
	}
	out := &SDKRevocations{Serial: r.Serial, Issued: &r.Issued, Entries: r.Entries}
	var taken time.Time
	if err := a.Instance.Shared.QueryRow(ctx, `SELECT taken_at FROM sdk_revocations WHERE id = 1`).Scan(&taken); err != nil {
		return nil, err
	}
	out.TakenAt = &taken
	return out, nil
}

// TakeSDKRevocations takes the revocation list data: signed with a key of
// the project and newer than the one the wiki has. Installed plugins it
// revokes are switched off in the same transaction (on every node of a
// cluster through the notification, here at once).
func (a *App) TakeSDKRevocations(ctx context.Context, data []byte) (*SDKRevocations, error) {
	if a.Site != "main" || a.Instance == nil || a.Instance.SDK == nil {
		return nil, apperr.Forbidden("packages of SDK plugins are installed on the main site")
	}
	r, err := pkg.ParseRevocations(data, sdkplugins.OfficialPackageKeys)
	if err != nil {
		return nil, apperr.BadRequest("%s", err.Error())
	}
	var by *int64
	if id := identity.From(ctx).ID(); id > 0 {
		by = &id
	}
	var off []string
	a.Instance.sdkSyncMu.Lock()
	// the main site's pool: the list and the packages in the shared schema,
	// the audit entry in the site's
	err = pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		off = nil
		var have int64
		err := tx.QueryRow(ctx, `SELECT serial FROM sdk_revocations WHERE id = 1 FOR UPDATE`).Scan(&have)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if r.Serial <= have {
			return apperr.Conflict("the wiki has the revocation list %d already; this one is %d (a list never goes back)", have, r.Serial)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO sdk_revocations (id, serial, issued, list, taken_by) VALUES (1, $1, $2, $3, $4)
			ON CONFLICT (id) DO UPDATE SET serial = EXCLUDED.serial, issued = EXCLUDED.issued, list = EXCLUDED.list,
				taken_at = now(), taken_by = EXCLUDED.taken_by`, r.Serial, r.Issued, data, by); err != nil {
			return err
		}
		off, err = switchOffRevoked(ctx, tx, r)
		if err != nil {
			return err
		}
		return audit.Log(ctx, tx, "plugin.sdk.revocations", "sdk_revocations", r.Serial, nil,
			map[string]any{"serial": r.Serial, "issued": r.Issued, "entries": len(r.Entries), "switched_off": off})
	})
	a.Instance.sdkSyncMu.Unlock()
	if err != nil {
		return nil, err
	}
	// this process at once; the others follow the notification
	if err := a.Instance.syncSDKNow(ctx); err != nil {
		a.Log.Error("SDK plugins: following the revocation list", "err", err)
	}
	out, err := a.SDKRevocationList(ctx)
	if err != nil {
		return nil, err
	}
	out.SwitchedOff = off
	return out, nil
}

// switchOffRevoked switches off the active installed plugins the list r
// revokes (their version, the plugin, or the key that signed them), with
// the reason, and tells every process.
func switchOffRevoked(ctx context.Context, tx pgx.Tx, r *pkg.Revocations) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT id, plugin_id, version, COALESCE(view->'signature'->>'key', '')
		FROM sdk_packages WHERE state = 'active' FOR UPDATE`)
	if err != nil {
		return nil, err
	}
	type hit struct {
		id     int64
		plugin string
		why    string
	}
	var hits []hit
	for rows.Next() {
		var id int64
		var plugin, version, key string
		if err := rows.Scan(&id, &plugin, &version, &key); err != nil {
			rows.Close()
			return nil, err
		}
		keys := []string{}
		if key != "" {
			keys = append(keys, key)
		}
		if why := r.Reason(plugin, version, keys...); why != "" {
			hits = append(hits, hit{id, plugin, why})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	off := make([]string, 0, len(hits))
	for _, h := range hits {
		if _, err := tx.Exec(ctx, `UPDATE sdk_packages SET state = 'disabled', reason = $2 WHERE id = $1`,
			h.id, fmt.Sprintf("revoked by the project: %s", h.why)); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, sdkPackagesChannel, h.plugin); err != nil {
			return nil, err
		}
		off = append(off, h.plugin)
	}
	return off, nil
}
