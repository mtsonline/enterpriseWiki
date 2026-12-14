package app

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/notify"
)

// Requests to delete one's data (Art. 17 GDPR; plan "Datenschutz-Löschen",
// part A, approved on 13.12.2026): a person asks, with a reason; someone
// with core.users.manage confirms or rejects it (with a reason for the
// person), never their own request. A confirmed request is carried out by
// the guided deletion (part B), which sets it done. Every step tells the
// person, a new request tells those who manage accounts; each notification
// is stored with its step in one transaction. The audit log records the
// steps without the reasons (they are personal).

const (
	// privacyEraseKind tells the person about their request.
	privacyEraseKind = "privacy_erase"
	// privacyEraseNewKind tells those who manage accounts about a new request.
	privacyEraseNewKind = "privacy_erase_request"
	// eraseManagePerm may decide requests (deleting accounts needs it too).
	eraseManagePerm = "core.users.manage"
	// eraseTextMax is the length of a reason in characters.
	eraseTextMax = 2000
)

func init() {
	notify.RegisterKind(privacyEraseKind, "")
	notify.RegisterKind(privacyEraseNewKind, "")
}

// EraseRequest is a request to delete one's data.
type EraseRequest struct {
	ID           int64      `json:"id"`
	UserID       int64      `json:"user_id"`
	Handle       string     `json:"handle,omitempty"`       // for the administration
	DisplayName  string     `json:"display_name,omitempty"` // for the administration
	Status       string     `json:"status"`
	Reason       string     `json:"reason"`
	RequestedAt  time.Time  `json:"requested_at"`
	DecidedBy    string     `json:"decided_by,omitempty"` // handle, for the administration
	DecidedAt    *time.Time `json:"decided_at,omitempty"`
	DecisionNote string     `json:"decision_note,omitempty"`
	DoneAt       *time.Time `json:"done_at,omitempty"`
}

// eraseText checks a reason: trimmed, 1 to eraseTextMax characters.
func eraseText(field, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || utf8.RuneCountInString(s) > eraseTextMax || !utf8.ValidString(s) {
		return "", apperr.BadRequest("%s: a text of 1 to %d characters", field, eraseTextMax)
	}
	return s, nil
}

// RequestErase records the request of the person uid to delete their data
// and tells them and those who manage accounts. One request is open at a
// time.
func (a *App) RequestErase(ctx context.Context, uid int64, reason string) (EraseRequest, error) {
	reason, err := eraseText("reason", reason)
	if err != nil {
		return EraseRequest{}, err
	}
	var e EraseRequest
	err = db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `INSERT INTO privacy_erase_requests (user_id, reason) VALUES ($1, $2) ON CONFLICT DO NOTHING
			RETURNING id, user_id, status, reason, requested_at`, uid, reason).Scan(&e.ID, &e.UserID, &e.Status, &e.Reason, &e.RequestedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.Conflict("a request to delete your data is open already")
		}
		if err != nil {
			return err
		}
		if err := audit.Log(ctx, tx, "privacy.erase.request", "privacy_erase_request", e.ID, nil, nil); err != nil {
			return err
		}
		if err := a.tellEraser(ctx, tx, e.ID, uid, "privacy.erase_received"); err != nil {
			return err
		}
		managers, err := holdersOf(ctx, tx, eraseManagePerm)
		if err != nil {
			return err
		}
		managers = slicesWithout(managers, uid) // never one's own request
		_, err = a.Notify.SendQ(ctx, tx, managers, notify.Message{Kind: privacyEraseNewKind, EntityType: "privacy_erase_request", EntityID: e.ID,
			Link: "/app/admin/erasure", Text: func(l string) (string, string) {
				return a.I18n.T(ctx, l, "privacy.erase_new_title", nil), a.I18n.T(ctx, l, "privacy.erase_new_body", nil)
			}})
		return err
	})
	return e, err
}

// MyEraseRequests lists the requests of the person uid, newest first.
func (a *App) MyEraseRequests(ctx context.Context, uid int64) ([]EraseRequest, error) {
	return a.eraseRequests(ctx, `r.user_id = $1`, uid)
}

// EraseRequests lists the requests for the administration: the open and
// confirmed ones first, then the others, newest first; status filters.
func (a *App) EraseRequests(ctx context.Context, status string) ([]EraseRequest, error) {
	switch status {
	case "":
		return a.eraseRequests(ctx, `true`)
	case "open", "confirmed", "rejected", "withdrawn", "done":
		return a.eraseRequests(ctx, `r.status = $1`, status)
	}
	return nil, apperr.BadRequest("status is open, confirmed, rejected, withdrawn or done")
}

func (a *App) eraseRequests(ctx context.Context, where string, args ...any) ([]EraseRequest, error) {
	rows, err := a.DB.Query(ctx, `SELECT r.id, r.user_id, u.username || '@' || u.provider, u.display_name, r.status, r.reason, r.requested_at,
			COALESCE(d.username || '@' || d.provider, ''), r.decided_at, r.decision_note, r.done_at
		FROM privacy_erase_requests r JOIN users u ON u.id = r.user_id LEFT JOIN users d ON d.id = r.decided_by
		WHERE `+where+` ORDER BY (r.status IN ('open', 'confirmed')) DESC, r.requested_at DESC, r.id DESC LIMIT 200`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (EraseRequest, error) {
		var e EraseRequest
		err := r.Scan(&e.ID, &e.UserID, &e.Handle, &e.DisplayName, &e.Status, &e.Reason, &e.RequestedAt, &e.DecidedBy, &e.DecidedAt, &e.DecisionNote, &e.DoneAt)
		return e, err
	})
}

// WithdrawErase withdraws an open request of the person uid.
func (a *App) WithdrawErase(ctx context.Context, uid, id int64) error {
	return db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE privacy_erase_requests SET status = 'withdrawn', decided_at = now() WHERE id = $1 AND user_id = $2 AND status = 'open'`, id, uid)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return apperr.NotFound("open request to delete your data")
		}
		return audit.Log(ctx, tx, "privacy.erase.withdraw", "privacy_erase_request", id, nil, nil)
	})
}

// DecideErase confirms or rejects an open request; the decider (deciderID)
// never decides their own. A rejection needs a reason for the person.
func (a *App) DecideErase(ctx context.Context, deciderID, id int64, confirm bool, note string) (EraseRequest, error) {
	status, action, textKey := "confirmed", "privacy.erase.confirm", "privacy.erase_confirmed"
	if !confirm {
		var err error
		if note, err = eraseText("note", note); err != nil {
			return EraseRequest{}, err
		}
		status, action, textKey = "rejected", "privacy.erase.reject", "privacy.erase_rejected"
	} else if utf8.RuneCountInString(note) > eraseTextMax {
		return EraseRequest{}, apperr.BadRequest("note: at most %d characters", eraseTextMax)
	}
	var uid int64
	err := db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT user_id FROM privacy_erase_requests WHERE id = $1 AND status = 'open' FOR UPDATE`, id).Scan(&uid)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("open request to delete data")
		}
		if err != nil {
			return err
		}
		if uid == deciderID {
			return apperr.Forbidden("someone else decides your own request to delete your data")
		}
		if _, err := tx.Exec(ctx, `UPDATE privacy_erase_requests SET status = $2, decided_by = NULLIF($3, 0), decided_at = now(), decision_note = $4 WHERE id = $1`,
			id, status, deciderID, strings.TrimSpace(note)); err != nil {
			return err
		}
		if err := audit.Log(ctx, tx, action, "privacy_erase_request", id,
			map[string]any{"status": "open"}, map[string]any{"status": status, "user_id": uid}); err != nil {
			return err
		}
		return a.tellEraser(ctx, tx, id, uid, textKey)
	})
	if err != nil {
		return EraseRequest{}, err
	}
	list, err := a.eraseRequests(ctx, `r.id = $1`, id)
	if err != nil || len(list) == 0 {
		return EraseRequest{}, err
	}
	return list[0], nil
}

// tellEraser notifies the person uid about a step of their request, also
// about the one they took themselves (the receipt); the texts are
// <textKey>_title and <textKey>_body.
func (a *App) tellEraser(ctx context.Context, tx pgx.Tx, id, uid int64, textKey string) error {
	_, err := a.Notify.SendQ(ctx, tx, []int64{uid}, notify.Message{Kind: privacyEraseKind, EntityType: "privacy_erase_request", EntityID: id,
		Link: "/app/profile#privacy", ToActor: true, Text: func(l string) (string, string) {
			return a.I18n.T(ctx, l, textKey+"_title", nil), a.I18n.T(ctx, l, textKey+"_body", nil)
		}})
	return err
}

// holdersOf lists the active accounts that hold the global permission
// perm: administrators and roles with it, directly or through a group.
func holdersOf(ctx context.Context, q db.Querier, perm string) ([]int64, error) {
	rows, err := q.Query(ctx, `SELECT DISTINCT u.id FROM users u
		WHERE NOT u.disabled AND (
			EXISTS (SELECT 1 FROM user_roles ur JOIN roles r ON r.id = ur.role_id
				WHERE ur.user_id = u.id AND (r.is_admin OR $1 = ANY(r.permissions)))
			OR EXISTS (SELECT 1 FROM user_groups ug JOIN group_roles gr ON gr.group_id = ug.group_id JOIN roles r ON r.id = gr.role_id
				WHERE ug.user_id = u.id AND (r.is_admin OR $1 = ANY(r.permissions))))`, perm)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// slicesWithout returns ids without id.
func slicesWithout(ids []int64, id int64) []int64 {
	out := ids[:0:0]
	for _, x := range ids {
		if x != id {
			out = append(out, x)
		}
	}
	return out
}
