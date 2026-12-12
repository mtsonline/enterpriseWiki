package plugindb

// Looking after an SDK plugin's outbox: the administrator sees waiting
// and failed entries, tries a failed one again or discards it. All of it
// runs as the wiki's user in the plugin's database (ConnectAsWiki).

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNoDatabase: the plugin has no database (yet).
var ErrNoDatabase = errors.New("the plugin has no database")

// ErrNoEntry: no failed entry with that uid.
var ErrNoEntry = errors.New("no failed entry with this uid")

// Lookup returns the account of the plugin's database (without its
// password: the wiki connects as itself) once the database is ready.
func Lookup(ctx context.Context, pool *pgxpool.Pool, pluginID string) (Account, error) {
	acct := Account{PluginID: pluginID}
	err := pool.QueryRow(ctx, `SELECT role_name FROM sdk_plugin_db WHERE plugin_id = $1 AND ready`, pluginID).Scan(&acct.Role)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return acct, ErrNoDatabase
	case err != nil:
		return acct, err
	case !roleRe.MatchString(acct.Role):
		return acct, fmt.Errorf("%w: unexpected role name %q", ErrRefused, acct.Role)
	}
	return acct, nil
}

// OutboxView is what an administrator sees of an outbox: the number of
// entries in each state and the newest entries of one state.
type OutboxView struct {
	Open    int     `json:"open"`
	Failed  int     `json:"failed"`
	Done    int     `json:"done"`
	Entries []Entry `json:"entries"`
}

// ListOutbox returns the counts and at most limit entries of the state
// (open or failed), newest first.
func ListOutbox(ctx context.Context, c *pgx.Conn, state string, limit int) (OutboxView, error) {
	v := OutboxView{Entries: []Entry{}}
	if state != "open" && state != "failed" {
		return v, fmt.Errorf("%w: state %q", ErrInvalid, state)
	}
	if err := c.QueryRow(ctx, `SELECT count(*) FILTER (WHERE state = 'open'), count(*) FILTER (WHERE state = 'failed'), count(*) FILTER (WHERE state = 'done')
		FROM ewiki_outbox.entries`).Scan(&v.Open, &v.Failed, &v.Done); err != nil {
		return v, err
	}
	rows, err := c.Query(ctx, `SELECT uid::text, kind, body, attempts, created_at, state, last_error FROM ewiki_outbox.entries
		WHERE state = $1 ORDER BY id DESC LIMIT $2`, state, limit)
	if err != nil {
		return v, err
	}
	v.Entries, err = pgx.CollectRows(rows, scanEntry)
	return v, err
}

func scanEntry(row pgx.CollectableRow) (Entry, error) {
	var e Entry
	err := row.Scan(&e.UID, &e.Kind, &e.Body, &e.Attempts, &e.Created, &e.State, &e.Error)
	return e, err
}

const entryColumns = `uid::text, kind, body, attempts, created_at, state, last_error`

// RetryOutbox makes a failed entry wait again, with its attempts from
// zero, and wakes the worker. record (the administrator's audit entry)
// runs before the change is committed: if it fails, the entry stays
// failed.
func RetryOutbox(ctx context.Context, c *pgx.Conn, uid string, record func(Entry) error) (Entry, error) {
	return changeFailed(ctx, c, `UPDATE ewiki_outbox.entries SET state = 'open', attempts = 0, next_at = now(), last_error = ''
		WHERE uid = $1::uuid AND state = 'failed' RETURNING `+entryColumns+`, pg_notify('ewiki_outbox', '') IS NULL`, uid, record)
}

// DiscardOutbox deletes a failed entry. record (the audit entry with the
// entry's content) runs before the deletion is committed: if it fails,
// the entry stays. Should the commit fail after record, the audit log
// names a discard that did not happen, but the entry is still listed:
// nothing is lost.
func DiscardOutbox(ctx context.Context, c *pgx.Conn, uid string, record func(Entry) error) (Entry, error) {
	return changeFailed(ctx, c, `DELETE FROM ewiki_outbox.entries WHERE uid = $1::uuid AND state = 'failed'
		RETURNING `+entryColumns+`, true`, uid, record)
}

// changeFailed runs the change of one failed entry and record in one
// transaction of the plugin's database.
func changeFailed(ctx context.Context, c *pgx.Conn, sql, uid string, record func(Entry) error) (Entry, error) {
	var e Entry
	if !uuidRe.MatchString(uid) {
		return e, ErrNoEntry
	}
	err := pgx.BeginFunc(ctx, c, func(tx pgx.Tx) error {
		var ignored bool
		err := tx.QueryRow(ctx, sql, uid).Scan(&e.UID, &e.Kind, &e.Body, &e.Attempts, &e.Created, &e.State, &e.Error, &ignored)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoEntry
		}
		if err != nil {
			return err
		}
		return record(e)
	})
	return e, err
}

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// SetMailOptions writes the administrator's switches for e-mails into the
// outbox of a running plugin's database at once (else they reach it with
// its next start); the wiki checks every entry against them again anyway.
func SetMailOptions(ctx context.Context, c *pgx.Conn, acct Account, out Outbound) error {
	owner := pgx.Identifier{outboxRoleName(acct.Role)}.Sanitize()
	return pgx.BeginFunc(ctx, c, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL ROLE `+owner); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE ewiki_outbox.config SET mail_external = $1, mail_html = $2, mail_attachments = $3, mail_bulk = $4`,
			out.MailExternal, out.MailHTML, out.MailAttachments, out.MailBulk)
		return err
	})
}
