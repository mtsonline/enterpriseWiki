package content_newsletter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/mail"
	"github.com/mtsonline/enterprisewiki/internal/perm"
	"github.com/mtsonline/enterprisewiki/plugins/core_html"
)

// Issue is an issue of a newsletter.
type Issue struct {
	ID         int64          `json:"id"`
	ListID     int64          `json:"list_id"`
	Subject    string         `json:"subject"`
	Body       core_html.Body `json:"body"`
	Status     string         `json:"status"` // draft | sending | sent
	Recipients int            `json:"recipients"`
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
	SentAt     *time.Time     `json:"sent_at,omitempty"`
}

// maxBody is the most characters of an issue.
const maxBody = 200_000

// checkIssue validates subject and body; the body is sanitized (HTML
// becomes Markdown, as on every page).
func checkIssue(subject string, body core_html.Body) (string, core_html.Body, error) {
	subject = strings.TrimSpace(subject)
	if subject == "" || utf8.RuneCountInString(subject) > 200 || strings.ContainsAny(subject, "\r\n\x00") {
		return "", body, apperr.BadRequest("an issue needs a subject (at most 200 characters)")
	}
	if body.Format == "" {
		body.Format = "markdown"
	}
	if utf8.RuneCountInString(body.Source) > maxBody {
		return "", body, apperr.BadRequest("the issue is too long (at most %d characters)", maxBody)
	}
	raw, _ := json.Marshal(body)
	clean, err := (&core_html.Type{}).Normalize(raw)
	if err != nil {
		return "", body, apperr.BadRequest("invalid text of the issue: %v", err)
	}
	var out core_html.Body
	if err := json.Unmarshal(clean, &out); err != nil {
		return "", body, err
	}
	return subject, out, nil
}

const issueCols = `id, list_id, subject, body, status, recipients, created_at, updated_at, sent_at`

func scanIssue(r pgx.CollectableRow) (Issue, error) {
	var x Issue
	var body []byte
	if err := r.Scan(&x.ID, &x.ListID, &x.Subject, &body, &x.Status, &x.Recipients, &x.CreatedAt, &x.UpdatedAt, &x.SentAt); err != nil {
		return x, err
	}
	return x, json.Unmarshal(body, &x.Body)
}

func (s *site) issue(ctx context.Context, q db.Querier, issueID int64, lock bool) (*Issue, error) {
	sql := `SELECT ` + issueCols + ` FROM plugin_newsletter_issues WHERE id=$1`
	if lock {
		sql += ` FOR UPDATE`
	}
	// acl: checked by the callers (permissions of the plugin)
	rows, err := q.Query(ctx, sql, issueID)
	if err != nil {
		return nil, err
	}
	x, err := pgx.CollectExactlyOneRow(rows, scanIssue)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.NotFound("issue")
	}
	if err != nil {
		return nil, err
	}
	return &x, nil
}

// routesIssues registers the routes of issues.
func (s *site) routesIssues() {
	host := s.host

	// GET /lists/{id}/issues – the issues of a newsletter, newest first
	// action: content.newsletter.issues.list
	host.Handle("GET", "/lists/{id}/issues", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		if !mayUse(ctx) {
			return nil, perm.Require(ctx, permWrite)
		}
		lid, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		l, err := s.list(ctx, lid)
		if err != nil {
			return nil, err
		}
		// acl: checked above (permissions of the plugin)
		rows, err := host.DB.Query(ctx, `SELECT `+issueCols+` FROM plugin_newsletter_issues WHERE list_id=$1 ORDER BY created_at DESC, id DESC LIMIT 200`, lid)
		if err != nil {
			return nil, err
		}
		out, err := pgx.CollectRows(rows, scanIssue)
		if err != nil {
			return nil, err
		}
		n, err := s.countRecipients(ctx, l)
		if err != nil {
			return nil, err
		}
		return map[string]any{"list": l, "issues": out, "recipients": n}, nil
	})

	// POST /lists/{id}/issues – a new draft
	// action: content.newsletter.issues.create
	host.Handle("POST", "/lists/{id}/issues", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := host.RequirePerm(r, permWrite); err != nil {
			return nil, err
		}
		lid, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Subject string         `json:"subject"`
			Body    core_html.Body `json:"body"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		subject, body, err := checkIssue(in.Subject, in.Body)
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		if _, err := s.list(ctx, lid); err != nil {
			return nil, err
		}
		var iid int64
		err = db.Tx(ctx, host.DB, func(tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `INSERT INTO plugin_newsletter_issues(list_id, subject, body, created_by) VALUES ($1,$2,$3,$4) RETURNING id`,
				lid, subject, body, userID(ctx)).Scan(&iid); err != nil {
				return err
			}
			return audit.Log(ctx, tx, id+".issue_create", "newsletter_issue", iid, nil, map[string]any{"list": lid, "subject": subject})
		})
		if err != nil {
			return nil, err
		}
		x, err := s.issue(ctx, host.DB, iid, false)
		if err != nil {
			return nil, err
		}
		return h.Created{V: x}, nil
	})

	// PUT /issues/{id} – change a draft
	// action: content.newsletter.issues.update
	host.Handle("PUT", "/issues/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := host.RequirePerm(r, permWrite); err != nil {
			return nil, err
		}
		iid, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Subject string         `json:"subject"`
			Body    core_html.Body `json:"body"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		subject, body, err := checkIssue(in.Subject, in.Body)
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		err = db.Tx(ctx, host.DB, func(tx pgx.Tx) error {
			old, err := s.issue(ctx, tx, iid, true)
			if err != nil {
				return err
			}
			if old.Status != "draft" {
				return apperr.Conflict("the issue was sent already and cannot be changed")
			}
			if _, err := tx.Exec(ctx, `UPDATE plugin_newsletter_issues SET subject=$2, body=$3, updated_at=now() WHERE id=$1`, iid, subject, body); err != nil {
				return err
			}
			return audit.Log(ctx, tx, id+".issue_update", "newsletter_issue", iid, map[string]string{"subject": old.Subject}, map[string]string{"subject": subject})
		})
		if err != nil {
			return nil, err
		}
		return s.issue(ctx, host.DB, iid, false)
	})

	// DELETE /issues/{id} – delete a draft
	// action: content.newsletter.issues.delete
	host.Handle("DELETE", "/issues/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := host.RequirePerm(r, permWrite); err != nil {
			return nil, err
		}
		iid, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		err = db.Tx(ctx, host.DB, func(tx pgx.Tx) error {
			old, err := s.issue(ctx, tx, iid, true)
			if err != nil {
				return err
			}
			if old.Status != "draft" {
				// what was sent stays: it is the record of what people got
				return apperr.Conflict("a sent issue is kept")
			}
			if _, err := tx.Exec(ctx, `DELETE FROM plugin_newsletter_issues WHERE id=$1`, iid); err != nil {
				return err
			}
			return audit.Log(ctx, tx, id+".issue_delete", "newsletter_issue", iid, map[string]string{"subject": old.Subject}, nil)
		})
		if err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})

	// POST /issues/{id}/test – send the issue to oneself
	// action: content.newsletter.issues.test
	host.Handle("POST", "/issues/{id}/test", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := host.RequirePerm(r, permWrite); err != nil {
			return nil, err
		}
		iid, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		pr := identity.From(ctx)
		if pr == nil || strings.TrimSpace(pr.Email) == "" {
			return nil, apperr.Conflict("your account has no e-mail address")
		}
		err = db.Tx(ctx, host.DB, func(tx pgx.Tx) error {
			x, err := s.issue(ctx, tx, iid, false)
			if err != nil {
				return err
			}
			l, key, err := s.listKey(ctx, tx, x.ListID)
			if err != nil {
				return err
			}
			m := s.message(ctx, l, key, x, pr.Email, s.lang(pr.Language))
			m.Subject = "[" + s.tr(ctx, s.lang(pr.Language), "content.newsletter.test_mark", nil) + "] " + m.Subject
			m.Owner = -1
			m.Ref = fmt.Sprintf("newsletter-test:%d", x.ID)
			_, err = host.Mail.Enqueue(ctx, tx, m)
			return err
		})
		if err != nil {
			return nil, err
		}
		return h.Accepted{V: map[string]string{"to": pr.Email}}, nil
	})

	// POST /issues/{id}/send – send the issue to all recipients (the
	// worker hands the messages to the mail queue in batches)
	// action: content.newsletter.issues.send
	host.Handle("POST", "/issues/{id}/send", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := host.RequirePerm(r, permSend); err != nil {
			return nil, err
		}
		iid, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		err = db.Tx(ctx, host.DB, func(tx pgx.Tx) error {
			x, err := s.issue(ctx, tx, iid, true)
			if err != nil {
				return err
			}
			if x.Status != "draft" {
				return apperr.Conflict("the issue was sent already")
			}
			l, err := s.list(ctx, x.ListID)
			if err != nil {
				return err
			}
			n, err := s.countRecipients(ctx, l)
			if err != nil {
				return err
			}
			if n == 0 {
				return apperr.Conflict("the newsletter has no recipients")
			}
			if int64(n) > host.Limit(id+".max_recipients") {
				return apperr.BadRequest("the newsletter has %d recipients, more than the limit of %d", n, host.Limit(id+".max_recipients"))
			}
			if _, err := tx.Exec(ctx, `UPDATE plugin_newsletter_issues SET status='sending', sent_by=$2, sent_at=now() WHERE id=$1`, iid, userID(ctx)); err != nil {
				return err
			}
			return audit.Log(ctx, tx, id+".issue_send", "newsletter_issue", iid, nil, map[string]any{"list": x.ListID, "subject": x.Subject, "recipients": n})
		})
		if err != nil {
			return nil, err
		}
		x, err := s.issue(ctx, host.DB, iid, false)
		if err != nil {
			return nil, err
		}
		return h.Accepted{V: x}, nil
	})
}

// listKey loads a list with the key of its unsubscribe links.
func (s *site) listKey(ctx context.Context, q db.Querier, listID int64) (*List, []byte, error) {
	l := &List{ID: listID}
	var key []byte
	// acl: internal – the list of an issue the caller may work with
	err := q.QueryRow(ctx, `SELECT name, from_name, reply_to, unsub_key FROM plugin_newsletter_lists WHERE id=$1`, listID).Scan(&l.Name, &l.FromName, &l.ReplyTo, &key)
	if err != nil {
		return nil, nil, apperr.NotFound("newsletter")
	}
	return l, key, nil
}

// message builds the message of issue x of list l for one recipient, with
// its own unsubscribe links.
func (s *site) message(ctx context.Context, l *List, key []byte, x *Issue, to, lang string) mail.Message {
	q := unsubQuery(l.ID, key, to)
	page := s.base() + "/app/newsletter/unsubscribe?" + q
	oneClick := s.base() + "/api/v1/x/" + id + "/unsubscribe?" + q
	footer := s.tr(ctx, lang, "content.newsletter.mail_footer", map[string]string{"newsletter": l.Name})
	unsub := s.tr(ctx, lang, "content.newsletter.mail_unsubscribe", nil)
	body := absolute(core_html.ToHTML(&x.Body), s.base())
	htmlPart := `<!DOCTYPE html><html><body style="font-family:Arial,Helvetica,sans-serif;font-size:15px;line-height:1.5;color:#172b4d">` + body +
		`<hr><p style="font-size:13px;color:#44546f">` + html.EscapeString(footer) + ` <a href="` + html.EscapeString(page) + `">` + html.EscapeString(unsub) + `</a></p></body></html>`
	text := x.Body.Source + "\n\n--\n" + footer + "\n" + unsub + ": " + page
	return mail.Message{To: []string{to}, Subject: x.Subject, Text: text, HTML: htmlPart, FromName: l.FromName, ReplyTo: l.ReplyTo,
		Source: id, Ref: fmt.Sprintf("newsletter-issue:%d", x.ID), ListUnsubscribe: oneClick, Priority: -1}
}

// absolute turns the links and images of the wiki in an issue into
// absolute addresses (a mail has no base).
func absolute(s, base string) string {
	for _, attr := range []string{`href="/`, `src="/`} {
		s = strings.ReplaceAll(s, attr, attr[:len(attr)-1]+base+"/")
	}
	return s
}
