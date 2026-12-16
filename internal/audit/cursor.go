package audit

import (
	"context"

	"github.com/mtsonline/enterprisewiki/internal/db"
)

// Reading the audit log in order for other systems without ever skipping
// an entry (decision of the project owner of 16.12.2026: "es darf nie
// etwas verloren gehen").
//
// The id of an entry is taken when it is written, but the entry becomes
// visible only when its transaction commits. A transaction that took id 7
// may commit after one that took id 8; a reader that moved past 8 would
// never see 7. So every entry carries the id of its transaction (xid, a
// 64-bit transaction id that never wraps), and a reader takes only
// entries whose transaction is older than the oldest one still running
// (pg_snapshot_xmin): those are finished for good, and no new entry can
// ever get such an old transaction id. It reads them in the order (xid,
// id) and keeps that pair as its place. An entry of a long transaction
// waits until it ends; nothing is lost and nothing is sent twice.

// Cursor is the place of a reader: the last (xid, id) it took.
type Cursor struct {
	XID int64 `json:"xid"`
	ID  int64 `json:"id"`
}

// StartCursor is the place of a new reader: everything of transactions
// that are finished now counts as before it (the reader starts with what
// is written from now on; an entry of a transaction still running is
// taken, never skipped).
func StartCursor(ctx context.Context, q db.Querier) (Cursor, error) {
	var c Cursor
	err := q.QueryRow(ctx, `SELECT pg_snapshot_xmin(pg_current_snapshot())::text::bigint`).Scan(&c.XID)
	return c, err // id 0: the entries of the oldest running transaction come after the place
}

// Next returns at most limit entries after c whose transactions are
// finished, in the order (xid, id), and the place after the last of them
// (c when there are none).
func Next(ctx context.Context, q db.Querier, c Cursor, limit int) ([]Entry, Cursor, error) {
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	rows, err := q.Query(ctx, `SELECT xid::text::bigint, `+cols+` FROM audit_log
		WHERE (xid, id) > ($1::bigint::text::xid8, $2) AND xid < pg_snapshot_xmin(pg_current_snapshot())
		ORDER BY xid, id LIMIT $3`, c.XID, c.ID, limit)
	if err != nil {
		return nil, c, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.XID, &e.ID, &e.At, &e.UserID, &e.Actor, &e.Action, &e.EntityType, &e.EntityID, &e.Before, &e.After, &e.IP, &e.UserAgent, &e.Via); err != nil {
			return nil, c, err
		}
		out = append(out, e)
		c = e.Cursor()
	}
	return out, c, rows.Err()
}

// Cursor is the place right after e (e from Next).
func (e Entry) Cursor() Cursor { return Cursor{XID: e.XID, ID: e.ID} }

// Pending counts the entries after c (also those of transactions still
// running, as far as they are visible: none).
func Pending(ctx context.Context, q db.Querier, c Cursor) (int64, error) {
	var n int64
	err := q.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE (xid, id) > ($1::bigint::text::xid8, $2)`, c.XID, c.ID).Scan(&n)
	return n, err
}
