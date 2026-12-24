package app

import (
	"context"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/mail"
	"github.com/mtsonline/enterprisewiki/internal/notify"
)

// The administration of the limits of sending is told when a limit warns
// or holds e-mail back (internal/mail/limits.go): once per period, in the
// transaction that counted it, with an entry in the audit log.

// mailLimitKind is the kind of these notifications.
const mailLimitKind = "mail_limits"

func init() { notify.RegisterKind(mailLimitKind, "") }

// tellMailLimit notifies the people who manage e-mail (administrators and
// roles with core.mail.manage, directly or through a group).
func (a *App) tellMailLimit(ctx context.Context, tx pgx.Tx, ev mail.LimitEvent) error {
	event := "mail.limit.warning"
	if ev.Reached {
		event = "mail.limit.reached"
	}
	if err := audit.Log(ctx, tx, event, "mail_limit", ev.Limit.ID, nil, map[string]any{
		"scope": ev.Limit.Scope, "key": ev.Key, "count": ev.Count, "max": ev.Limit.Max, "until": ev.WindowEnd}); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT u.id FROM users u
		WHERE NOT u.disabled AND (
			EXISTS (SELECT 1 FROM user_roles ur JOIN roles r ON r.id = ur.role_id
				WHERE ur.user_id = u.id AND (r.is_admin OR 'core.mail.manage' = ANY(r.permissions)))
			OR EXISTS (SELECT 1 FROM user_groups ug JOIN group_roles gr ON gr.group_id = ug.group_id JOIN roles r ON r.id = gr.role_id
				WHERE ug.user_id = u.id AND (r.is_admin OR 'core.mail.manage' = ANY(r.permissions))))`)
	if err != nil {
		return err
	}
	to, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil || len(to) == 0 {
		return err
	}
	key := "mail.limit_warning"
	if ev.Reached {
		key = "mail.limit_reached"
	}
	params := map[string]string{"id": strconv.FormatInt(ev.Limit.ID, 10), "count": strconv.Itoa(ev.Count), "max": strconv.Itoa(ev.Limit.Max),
		"key": ev.Key, "until": ev.WindowEnd.UTC().Format(time.RFC3339)}
	_, err = a.Notify.SendQ(ctx, tx, to, notify.Message{Kind: mailLimitKind, EntityType: "mail_limit", Link: "/app/admin/mail",
		Text: func(lang string) (string, string) {
			params["scope"] = a.I18n.T(ctx, lang, "mail.limit_scope_"+ev.Limit.Scope, nil)
			return a.I18n.T(ctx, lang, key+"_title", params), a.I18n.T(ctx, lang, key+"_body", params)
		}})
	return err
}
