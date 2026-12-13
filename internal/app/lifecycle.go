package app

import (
	"context"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/notify"
)

// The expiry date of elements (content.RunLifecycle): every minute the
// notices ahead go out and the actions that are due run, each with the
// rights of the person who set the date. A notice is stored with the mark
// "told" in one transaction, so it is sent once and never lost.

// lifecycleKind is the kind of the notices (e-mails can be switched off in
// the profile like for every kind).
const lifecycleKind = "element_expiry"

func init() { notify.RegisterKind(lifecycleKind, "") }

// runLifecycle is the job of the expiry dates.
func (a *App) runLifecycle(ctx context.Context) error {
	_, err := a.Content.RunLifecycle(ctx, a.Auth.LoadPrincipal, func(ctx context.Context, tx pgx.Tx, title string, l content.Lifecycle, to []int64) error {
		_, err := a.Notify.SendQ(ctx, tx, to, notify.Message{Kind: lifecycleKind, EntityType: "element", EntityID: l.ElementID,
			Link: "/e/" + strconv.FormatInt(l.ElementID, 10),
			Text: func(lang string) (string, string) {
				params := map[string]string{"title": title, "date": l.DueAt.In(a.wikiLocation()).Format("2006-01-02 15:04"), "action": a.I18n.T(ctx, lang, "lifecycle.action_"+l.Action, nil), "tag": l.Tag}
				return a.I18n.T(ctx, lang, "lifecycle.notice_title", params), a.I18n.T(ctx, lang, "lifecycle.notice_body", params)
			}})
		return err
	})
	return err
}

// wikiLocation is the time zone of the wiki for dates in messages (the one
// of the e-mail digests).
func (a *App) wikiLocation() *time.Location {
	if loc := a.Config.Get().Mail.DigestLocation(); loc != nil {
		return loc
	}
	return time.UTC
}
