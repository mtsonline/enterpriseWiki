package app

import (
	"context"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/keys"
	"github.com/mtsonline/enterprisewiki/internal/notify"
)

// Warnings before keys and certificates expire (key management K2b):
// every entry of the inventory with an end date that still signs or
// decrypts is announced 60, 30 and 7 days before its end and when it has
// ended, to everybody who manages keys (core.keys.manage, administrators),
// in the wiki and by e-mail. Each warning is claimed in the transaction
// that stores the notifications (table key_warnings), so several nodes or
// a repeated run never send it twice, and nothing is lost on a crash.

// keyWarnDays are the days before the end with a warning.
var keyWarnDays = []int{60, 30, 7}

// keyExpiryKind is the kind of the notifications (e-mails can be switched
// off in the profile like for every kind).
const keyExpiryKind = "keys_expiry"

func init() { notify.RegisterKind(keyExpiryKind, "") }

// keyThreshold returns the warning an entry has reached: 0 when it has
// ended, the smallest of keyWarnDays at or above daysLeft, -1 for none yet.
func keyThreshold(daysLeft int) int {
	if daysLeft <= 0 {
		return 0
	}
	t := -1
	for _, d := range keyWarnDays {
		if daysLeft <= d {
			t = d
		}
	}
	return t
}

// ownWarnings are owners that warn about their entries themselves (S/MIME:
// the organisation's certificates to the administrators, personal ones to
// their person), so the core does not warn twice.
var ownWarnings = map[string]bool{"signature.smime": true}

// checkKeyExpiry sends the warnings that are due.
func (a *App) checkKeyExpiry(ctx context.Context) error {
	items, err := a.Keys.Inventory(ctx)
	if err != nil {
		return err
	}
	now := time.Now()
	due := func(it keys.Item) bool {
		return it.Expires != nil && it.Retired == nil && !ownWarnings[it.Owner] && (it.Kind == "key" || it.Kind == "certificate")
	}
	// a key with a newer version that lasts longer is renewed already (the
	// SAML key keeps its previous pair until it ends): only the last one counts
	latest := map[string]time.Time{}
	for _, it := range items {
		if due(it) {
			name, _, _ := strings.Cut(it.ID, "@")
			if it.Expires.After(latest[name]) {
				latest[name] = *it.Expires
			}
		}
	}
	for _, it := range items {
		if !due(it) {
			continue
		}
		if name, _, _ := strings.Cut(it.ID, "@"); it.Expires.Before(latest[name]) {
			continue
		}
		days := int(math.Ceil(it.Expires.Sub(now).Hours() / 24))
		t := keyThreshold(days)
		if t < 0 {
			continue
		}
		if err := a.warnKey(ctx, it, *it.Expires, t, days); err != nil {
			return err
		}
	}
	return nil
}

// warnKey claims and sends one warning (nothing when it was sent before).
func (a *App) warnKey(ctx context.Context, it keys.Item, expires time.Time, threshold, days int) error {
	return db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO key_warnings(item, expires, threshold) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, it.ID, expires, threshold)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if err := keys.AppendLog(ctx, tx, keys.EventWarning, it.ID, map[string]any{"expires": expires, "days": threshold}); err != nil {
			return err
		}
		// who manages keys: administrators and roles with core.keys.manage,
		// directly or through a group
		rows, err := tx.Query(ctx, `SELECT DISTINCT u.id FROM users u
			WHERE NOT u.disabled AND (
				EXISTS (SELECT 1 FROM user_roles ur JOIN roles r ON r.id = ur.role_id
					WHERE ur.user_id = u.id AND (r.is_admin OR 'core.keys.manage' = ANY(r.permissions)))
				OR EXISTS (SELECT 1 FROM user_groups ug JOIN group_roles gr ON gr.group_id = ug.group_id JOIN roles r ON r.id = gr.role_id
					WHERE ug.user_id = u.id AND (r.is_admin OR 'core.keys.manage' = ANY(r.permissions))))`)
		if err != nil {
			return err
		}
		to, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil || len(to) == 0 {
			return err
		}
		key := "keys.expiry_soon"
		if threshold == 0 {
			key = "keys.expired_note"
		}
		params := map[string]string{"key": it.ID, "date": expires.UTC().Format("2006-01-02"), "days": strconv.Itoa(days)}
		_, err = a.Notify.SendQ(ctx, tx, to, notify.Message{Kind: keyExpiryKind, EntityType: "key", Link: "/app/admin/keys",
			Text: func(lang string) (string, string) {
				params["purpose"] = a.I18n.T(ctx, lang, it.Purpose, nil)
				return a.I18n.T(ctx, lang, key+"_title", params), a.I18n.T(ctx, lang, key+"_body", params)
			}})
		return err
	})
}
