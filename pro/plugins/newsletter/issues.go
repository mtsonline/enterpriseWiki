package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// sendPortion is how many contacts one outbox entry of list mail names;
// the wiki's limit core.plugins.sdk_bulk_portion is 200 by default.
const sendPortion = 100

// recipientsLimit is the key of the plugin's limit of recipients of an
// issue (plugin.yaml, limits).
const recipientsLimit = "pro.newsletter.recipients"

// issue is an issue as the actions show it.
type issue struct {
	ID         int64  `json:"id"`
	Subject    string `json:"subject"`
	Body       string `json:"body"`
	State      string `json:"state"`
	UpdatedAt  string `json:"updated_at"`
	SentAt     string `json:"sent_at,omitempty"`
	Recipients int    `json:"recipients,omitempty"`
}

// issueInput is the body of a new or changed draft.
type issueInput struct {
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

// errNotDraft: the issue was sent and stays as it is.
var errNotDraft = errors.New("the issue was sent and cannot change")

// listIssues lists the latest 100 issues of a newsletter, newest first.
func listIssues(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	rows, err := db.QueryContext(r.Context(), `SELECT id, subject, body, state,
		to_char(updated_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
		COALESCE(to_char(sent_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''), COALESCE(recipients, 0)
		FROM issues WHERE site = $2 AND newsletter = $1 ORDER BY id DESC LIMIT 100`, nl, siteOf(r))
	if err != nil {
		dbError(w)
		return
	}
	defer func() { _ = rows.Close() }()
	out := []issue{}
	for rows.Next() {
		var x issue
		if err := rows.Scan(&x.ID, &x.Subject, &x.Body, &x.State, &x.UpdatedAt, &x.SentAt, &x.Recipients); err != nil {
			dbError(w)
			return
		}
		out = append(out, x)
	}
	if rows.Err() != nil {
		dbError(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"issues": out})
}

// addIssue writes a new draft.
func addIssue(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	var in issueInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	var id int64
	if err := db.QueryRowContext(r.Context(), `INSERT INTO issues (site, newsletter, subject, body, created_by) VALUES ($5, $1, $2, $3, $4) RETURNING id`,
		nl, in.Subject, in.Body, personID(plugin.Call(r.Context())), siteOf(r)).Scan(&id); err != nil {
		dbError(w)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

// updateIssue changes a draft; a sent issue stays as it was sent (409).
func updateIssue(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, id, ok := issuePath(w, r)
	if !ok {
		return
	}
	var in issueInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	err := inTx(r.Context(), db, func(tx *sql.Tx) error {
		if err := lockDraft(r.Context(), tx, siteOf(r), nl, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(r.Context(), `UPDATE issues SET subject = $2, body = $3, updated_at = now() WHERE id = $1`, id, in.Subject, in.Body)
		return err
	})
	answerChange(w, err)
}

// removeIssue deletes a draft; a sent issue is kept (409).
func removeIssue(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, id, ok := issuePath(w, r)
	if !ok {
		return
	}
	err := inTx(r.Context(), db, func(tx *sql.Tx) error {
		if err := lockDraft(r.Context(), tx, siteOf(r), nl, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(r.Context(), `DELETE FROM issues WHERE id = $1`, id)
		return err
	})
	answerChange(w, err)
}

// testIssue sends the issue to the person who asks, through the outbox to
// their account (the wiki finds the address), marked as a test.
func testIssue(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, id, ok := issuePath(w, r)
	if !ok {
		return
	}
	call := plugin.Call(r.Context())
	me := personID(call)
	if me == 0 {
		http.Error(w, "only a person can receive a test", http.StatusForbidden)
		return
	}
	err := inTx(r.Context(), db, func(tx *sql.Tx) error {
		var subject, body string
		err := tx.QueryRowContext(r.Context(), `SELECT subject, body FROM issues WHERE id = $1 AND site = $3 AND newsletter = $2`, id, nl, site(call)).Scan(&subject, &body)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		footer, err := footerOf(r.Context(), tx, site(call), nl)
		if err != nil {
			return err
		}
		subj, _ := json.Marshal(map[string]string{"en": "[Test] " + subject, "de": "[Test] " + subject})
		text, _ := json.Marshal(map[string]string{"en": body + footer, "de": body + footer})
		ids, _ := json.Marshal([]int64{me})
		_, err = tx.ExecContext(r.Context(), `SELECT ewiki_outbox.mail($1, ARRAY(SELECT jsonb_array_elements_text($2::jsonb)::bigint), NULL, $3::jsonb, $4::jsonb)`,
			site(call), string(ids), string(subj), string(text))
		return err
	})
	answerChange(w, err)
}

// sendIssue sends a draft to every active contact as list mail, in
// portions, and keeps it as sent: everything in one transaction, so the
// issue is either sent to all of them and marked, or not at all. A
// newsletter with more contacts than the plugin's limit is refused before
// anything is queued.
func (n *newsletter) sendIssue(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, id, ok := issuePath(w, r)
	if !ok {
		return
	}
	call := plugin.Call(r.Context())
	limit, err := n.limit(r.Context(), recipientsLimit)
	if err != nil {
		http.Error(w, "the host did not answer", http.StatusBadGateway)
		return
	}
	// the people and groups of the wiki, as the sender may see them (asked
	// before the transaction: the host is not part of it)
	wiki, err := n.audienceAddresses(plugin.ForCall(r.Context()), db, site(call), nl, limit)
	switch {
	case errors.Is(err, errAudienceTooLarge):
		http.Error(w, "the newsletter has more recipients than an issue may reach (limit "+recipientsLimit+")", http.StatusConflict)
		return
	case err != nil:
		peopleError(w, err)
		return
	}
	sent := 0
	err = inTx(r.Context(), db, func(tx *sql.Tx) error {
		if err := lockDraft(r.Context(), tx, siteOf(r), nl, id); err != nil {
			return err
		}
		if err := addWikiContacts(r.Context(), tx, site(call), nl, wiki, personID(call)); err != nil {
			return err
		}
		var subject, body string
		if err := tx.QueryRowContext(r.Context(), `SELECT subject, body FROM issues WHERE id = $1`, id).Scan(&subject, &body); err != nil {
			return err
		}
		var count int64
		if err := tx.QueryRowContext(r.Context(), `SELECT count(*) FROM contacts WHERE site = $2 AND newsletter = $1 AND state = 'active'`, nl, site(call)).Scan(&count); err != nil {
			return err
		}
		if count > limit {
			return errTooMany
		}
		footer, err := footerOf(r.Context(), tx, site(call), nl)
		if err != nil {
			return err
		}
		subj, _ := json.Marshal(map[string]string{"en": subject, "de": subject})
		text, _ := json.Marshal(map[string]string{
			"en": body + footer + "\n\n--\nTo receive this newsletter no more: {{unsubscribe_url}}",
			"de": body + footer + "\n\n--\nUm diesen Newsletter nicht mehr zu erhalten: {{unsubscribe_url}}"})
		after := int64(0)
		for {
			portion, last, err := contactPortion(r.Context(), tx, site(call), nl, after)
			if err != nil {
				return err
			}
			if len(portion) == 0 {
				break
			}
			b, _ := json.Marshal(portion)
			if _, err := tx.ExecContext(r.Context(), `SELECT ewiki_outbox.bulk_mail($1, $2::jsonb, $3::jsonb, $4::jsonb)`,
				site(call), string(b), string(subj), string(text)); err != nil {
				return err
			}
			sent += len(portion)
			after = last
		}
		if _, err := tx.ExecContext(r.Context(), `UPDATE issues SET state = 'sent', sent_at = now(), sent_by = $2, recipients = $3 WHERE id = $1`,
			id, personID(call), sent); err != nil {
			return err
		}
		return audit(r.Context(), tx, call.GetSite(), "pro.newsletter.issue.send", nl, map[string]any{"issue": id, "recipients": sent})
	})
	var pgErr *pgconn.PgError
	switch {
	case errors.As(err, &pgErr) && pgErr.Code == "42501":
		// the administration did not allow list mail for the plugin
		http.Error(w, pgErr.Message, http.StatusForbidden)
	case errors.Is(err, errTooMany):
		http.Error(w, "the newsletter has more contacts than an issue may reach (limit "+recipientsLimit+")", http.StatusConflict)
	case err != nil:
		answerChange(w, err)
	default:
		writeJSON(w, http.StatusOK, map[string]any{"sent": sent})
	}
}

// errTooMany: more contacts than the limit of recipients allows.
var errTooMany = errors.New("too many recipients")

// contactPortion returns the next sendPortion active contacts after the id
// after, as recipients of list mail, and the last id.
func contactPortion(ctx context.Context, tx *sql.Tx, st string, nl, after int64) ([]map[string]any, int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, address FROM contacts WHERE site = $4 AND newsletter = $1 AND state = 'active' AND id > $2 ORDER BY id LIMIT $3`,
		nl, after, sendPortion, st)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	var out []map[string]any
	last := after
	for rows.Next() {
		var id int64
		var addr string
		if err := rows.Scan(&id, &addr); err != nil {
			return nil, 0, err
		}
		out = append(out, map[string]any{"address": addr, "subscription": id})
		last = id
	}
	return out, last, rows.Err()
}

// lockDraft locks the issue of the newsletter of the site for a change:
// errNotFound if there is none, errNotDraft if it was sent.
func lockDraft(ctx context.Context, tx *sql.Tx, st string, nl, id int64) error {
	var state string
	err := tx.QueryRowContext(ctx, `SELECT state FROM issues WHERE id = $1 AND site = $3 AND newsletter = $2 FOR UPDATE`, id, nl, st).Scan(&state)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return errNotFound
	case err != nil:
		return err
	case state != "draft":
		return errNotDraft
	}
	return nil
}

// issuePath reads the newsletter and the issue of the path.
func issuePath(w http.ResponseWriter, r *http.Request) (nl, id int64, ok bool) {
	if nl, ok = pathID(w, r, "newsletter"); !ok {
		return 0, 0, false
	}
	id, ok = pathID(w, r, "issue")
	return nl, id, ok
}

// limit reads a limit of the plugin as the administration set it.
func (n *newsletter) limit(ctx context.Context, key string) (int64, error) {
	res, err := n.host.GetSettings(ctx, &pluginv1.GetSettingsRequest{})
	if err != nil {
		return 0, err
	}
	if v, ok := res.GetLimits()[key]; ok {
		return v, nil
	}
	return 0, errors.New("unknown limit " + strconv.Quote(key))
}

// footerOf is the footer of the newsletter (for example the imprint) as
// it ends an e-mail, or "" when none is set.
func footerOf(ctx context.Context, tx *sql.Tx, st string, nl int64) (string, error) {
	var footer string
	err := tx.QueryRowContext(ctx, `SELECT footer FROM newsletters WHERE site = $1 AND id = $2`, st, nl).Scan(&footer)
	if errors.Is(err, sql.ErrNoRows) || footer == "" {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return "\n\n--\n" + footer, nil
}

// settingsInput is the body of the settings of a newsletter.
type settingsInput struct {
	Footer string `json:"footer"`
}

// getSettings answers the settings of a newsletter.
func getSettings(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	var footer string
	if err := db.QueryRowContext(r.Context(), `SELECT footer FROM newsletters WHERE site = $1 AND id = $2`, siteOf(r), nl).Scan(&footer); err != nil {
		dbError(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": nl, "footer": footer})
}

// putSettings changes the settings of a newsletter (who manages it).
func putSettings(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	var in settingsInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	call := plugin.Call(r.Context())
	err := inTx(r.Context(), db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(r.Context(), `UPDATE newsletters SET footer = $3 WHERE site = $1 AND id = $2`, site(call), nl, strings.TrimSpace(in.Footer)); err != nil {
			return err
		}
		return audit(r.Context(), tx, call.GetSite(), "pro.newsletter.settings", nl, map[string]any{"footer": in.Footer != ""})
	})
	if err != nil {
		dbError(w)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
