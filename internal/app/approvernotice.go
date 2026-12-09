package app

import (
	"context"
	"strconv"

	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/notify"
)

// The approvers of key actions learn when an administrator changes the
// account of one of them (its password, addresses, sign-ins, second
// factor or sessions): such a change could give one person two votes
// (decision of the project owner, 09.12.2026, security review R3). The
// notice is stored with the change (or before it, see auth.noticeApprover)
// and sent in the wiki and by e-mail.

// approverAccountKind is the kind of the notifications.
const approverAccountKind = "keys_approver_account"

func init() { notify.RegisterKind(approverAccountKind, "") }

// noticeApprovers is the auth.ApproverNotice of the wiki.
func (a *App) noticeApprovers(ctx context.Context, q db.Querier, target int64, others []int64) error {
	if len(others) == 0 {
		return nil
	}
	name := func(id int64) string {
		var n string
		if err := q.QueryRow(ctx, `SELECT COALESCE(NULLIF(display_name, ''), username) FROM users WHERE id=$1`, id).Scan(&n); err != nil || n == "" {
			return "#" + strconv.FormatInt(id, 10)
		}
		return n
	}
	params := map[string]string{"account": name(target), "admin": name(identity.From(ctx).ID())}
	_, err := a.Notify.SendQ(ctx, q, others, notify.Message{Kind: approverAccountKind, EntityType: "user", EntityID: target,
		Link: "/app/people/" + strconv.FormatInt(target, 10),
		Text: func(lang string) (string, string) {
			return a.I18n.T(ctx, lang, "keys.approver_account_title", params), a.I18n.T(ctx, lang, "keys.approver_account_body", params)
		}})
	return err
}
