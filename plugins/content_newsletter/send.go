package content_newsletter

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
)

// recipient is one address an issue goes to.
type recipient struct {
	email, lang string
	hash        []byte
}

// recipients returns who gets an issue of list l: the active people of its
// audience with an address and its confirmed contacts, each address once,
// none who unsubscribed.
func (s *site) recipients(ctx context.Context, q db.Querier, l *List) ([]recipient, error) {
	var users, groups, roles []int64
	for _, a := range l.Audience {
		switch a.Type {
		case "user":
			users = append(users, a.ID)
		case "group":
			groups = append(groups, a.ID)
		case "role":
			roles = append(roles, a.ID)
		}
	}
	var members []int64
	if len(l.Audience) > 0 {
		var err error
		if members, err = s.host.Members(ctx, users, groups, roles); err != nil {
			return nil, err
		}
	}
	// acl: internal – the recipients of a newsletter (permissions of the plugin checked by the callers)
	rows, err := q.Query(ctx, `SELECT email, language FROM users WHERE id = ANY($1) AND NOT disabled AND email <> ''
		UNION ALL SELECT email, lang FROM plugin_newsletter_contacts WHERE list_id=$2 AND status='confirmed'`, members, l.ID)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (recipient, error) {
		var x recipient
		err := r.Scan(&x.email, &x.lang)
		x.hash = emailHash(x.email)
		return x, err
	})
	if err != nil {
		return nil, err
	}
	rows, err = q.Query(ctx, `SELECT email_hash FROM plugin_newsletter_optouts WHERE list_id=$1`, l.ID)
	if err != nil {
		return nil, err
	}
	optouts, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		return nil, err
	}
	skip := map[string]bool{}
	for _, h := range optouts {
		skip[string(h)] = true
	}
	out := make([]recipient, 0, len(all))
	for _, x := range all {
		if k := string(x.hash); !skip[k] && strings.Contains(x.email, "@") {
			skip[k] = true // each address once
			out = append(out, x)
		}
	}
	return out, nil
}

func (s *site) countRecipients(ctx context.Context, l *List) (int, error) {
	list, err := s.recipients(ctx, s.host.DB, l)
	return len(list), err
}

// sendDue hands the next messages of issues being sent to the mail queue.
func (s *site) sendDue(ctx context.Context) error {
	// acl: internal – a worker of the plugin
	rows, err := s.host.DB.Query(ctx, `SELECT id FROM plugin_newsletter_issues WHERE status='sending' ORDER BY id LIMIT 5`)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	for _, iid := range ids { // a few issues at a time, each a batch of its own
		if err := s.sendBatch(ctx, iid); err != nil {
			return err
		}
	}
	return nil
}

// sendBatch writes the next batch of messages of an issue, each with its
// delivery row, in one transaction that holds the issue: two nodes never
// write the same batch, a crash loses nothing and repeats nothing. With
// nobody left, the issue is sent.
func (s *site) sendBatch(ctx context.Context, issueID int64) error {
	host := s.host
	batch := int(host.Limit(id + ".batch"))
	return db.Tx(ctx, host.DB, func(tx pgx.Tx) error {
		var locked int64
		err := tx.QueryRow(ctx, `SELECT id FROM plugin_newsletter_issues WHERE id=$1 AND status='sending' FOR UPDATE SKIP LOCKED`, issueID).Scan(&locked)
		if err == pgx.ErrNoRows {
			return nil // another node is on it, or it is done
		}
		if err != nil {
			return err
		}
		x, err := s.issue(ctx, tx, issueID, false)
		if err != nil {
			return err
		}
		ls, err := s.loadLists(ctx, tx, []int64{x.ListID})
		if err != nil || len(ls) == 0 {
			return err
		}
		l := &ls[0]
		_, key, err := s.listKey(ctx, tx, l.ID)
		if err != nil {
			return err
		}
		all, err := s.recipients(ctx, tx, l)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT email_hash FROM plugin_newsletter_deliveries WHERE issue_id=$1`, issueID)
		if err != nil {
			return err
		}
		done, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
		if err != nil {
			return err
		}
		sent := map[string]bool{}
		for _, h := range done {
			sent[string(h)] = true
		}
		n := 0
		for _, r := range all {
			if sent[string(r.hash)] {
				continue
			}
			if n == batch {
				return nil // the next run goes on
			}
			m := s.message(ctx, l, key, x, r.email, s.lang(r.lang))
			m.Owner, m.NoReport = -1, true
			mid, err := host.Mail.Enqueue(ctx, tx, m)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO plugin_newsletter_deliveries(issue_id, email_hash, mail_id) VALUES ($1,$2,NULLIF($3,0))`, issueID, r.hash, mid); err != nil {
				return err
			}
			n++
		}
		var total int
		if err := tx.QueryRow(ctx, `UPDATE plugin_newsletter_issues SET status='sent', recipients=(SELECT count(*) FROM plugin_newsletter_deliveries WHERE issue_id=$1)
			WHERE id=$1 RETURNING recipients`, issueID).Scan(&total); err != nil {
			return err
		}
		return audit.Log(ctx, tx, id+".issue_sent", "newsletter_issue", issueID, nil, map[string]any{"recipients": total, "list": l.Name})
	})
}
