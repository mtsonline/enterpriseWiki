// Package core_share shares pages and categories with users, groups and
// roles. The recipients get a notification in the wiki and by e-mail
// (unless switched off in their profile). Sharing never changes
// permissions: whoever may not see the target is listed and skipped.
package core_share

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	"github.com/mtsonline/enterprisewiki/internal/db"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/notify"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

//go:embed plugin.json
var manifest []byte

//go:embed locales/*.json
var locales embed.FS

// Plugin is the share plugin.
type Plugin struct{ host *coreplugin.Host }

// Limits of sharing (expert settings, declared in plugin.json).
const (
	limitRecipients = "core.share.max_recipients" // people of one share
	limitPerHour    = "core.share.recipients_per_hour"
)

func init() { coreplugin.Register(&Plugin{}) }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// Input names the target and the recipients.
type Input struct {
	TargetType string  `json:"target_type"` // element | category
	TargetID   int64   `json:"target_id"`
	Users      []int64 `json:"users"`
	Groups     []int64 `json:"groups"`
	Roles      []int64 `json:"roles"`
	Message    string  `json:"message"`
}

// Result says who was (or would be) notified.
type Result struct {
	Recipients    int      `json:"recipients"`
	WithoutAccess []string `json:"without_access"` // may not see the target, not notified
	Sent          bool     `json:"sent"`
}

type target struct {
	category int64
	title    string
	link     string
	element  int64 // 0 for a category
}

// Setup implements coreplugin.SetupPlugin.
func (p *Plugin) Setup(host *coreplugin.Host) error {
	p.host = host
	notify.RegisterKind("share", "core.share.kind")
	// POST /check – who would be notified (without sending)
	// action: core.share.check
	host.Handle("POST", "/check", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in Input
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return p.share(r.Context(), in, false)
	})
	// POST /share – notify the recipients
	// action: core.share.send
	host.Handle("POST", "/share", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in Input
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return p.share(r.Context(), in, true)
	})
	return nil
}

func (p *Plugin) target(ctx context.Context, in Input) (*target, error) {
	lang := p.host.Config.Get().I18n.DefaultLanguage
	switch in.TargetType {
	case "element":
		cat, err := p.host.Content.ElementCategory(ctx, in.TargetID, acl.View)
		if err != nil {
			return nil, err
		}
		v, err := p.host.Content.GetElement(ctx, in.TargetID, lang, false)
		if err != nil {
			return nil, err
		}
		return &target{cat, v.Title, fmt.Sprintf("/e/%d", in.TargetID), in.TargetID}, nil
	case "category":
		if err := p.host.Content.Require(ctx, in.TargetID, acl.View); err != nil {
			return nil, err
		}
		c, err := p.host.Content.GetCategory(ctx, in.TargetID)
		if err != nil {
			return nil, err
		}
		title := c.Titles[lang]
		for _, t := range c.Titles {
			if title == "" {
				title = t
			}
		}
		return &target{in.TargetID, title, fmt.Sprintf("/c/%d", in.TargetID), 0}, nil
	}
	return nil, apperr.BadRequest("target_type must be element or category")
}

func (p *Plugin) share(ctx context.Context, in Input, send bool) (*Result, error) {
	if err := perm.Require(ctx, "core.share.use"); err != nil {
		return nil, err
	}
	if utf8.RuneCountInString(in.Message) > 2000 {
		return nil, apperr.BadRequest("message too long (max. 2000 characters)")
	}
	t, err := p.target(ctx, in)
	if err != nil {
		return nil, err
	}
	// groups of a category only where they apply (the page or category
	// shared lies there); all others: only people, groups and roles the
	// caller may list (no probing of others)
	site, err := p.host.Content.SiteGroupsAt(ctx, t.category, in.Groups)
	if err != nil {
		return nil, err
	}
	if err := p.host.Auth.SubjectsVisible(ctx, in.Users, site, in.Roles); err != nil {
		return nil, err
	}
	ids, err := p.host.Members(ctx, in.Users, in.Groups, in.Roles)
	if err != nil {
		return nil, err
	}
	if max := p.host.Limit(limitRecipients); int64(len(ids)) > max {
		return nil, apperr.BadRequest("too many recipients (max. %d)", max)
	}
	me := identity.From(ctx)
	res := &Result{WithoutAccess: []string{}}
	var ok []int64
	for _, id := range ids {
		if id == me.ID() {
			continue
		}
		if (t.element == 0 && p.host.UserCan(ctx, id, t.category, acl.View)) || (t.element != 0 && p.host.UserCanElement(ctx, id, t.element, t.category, acl.View)) {
			ok = append(ok, id)
			continue
		}
		var name string
		_ = p.host.DB.QueryRow(ctx, `SELECT COALESCE(NULLIF(display_name, ''), username) FROM users WHERE id=$1`, id).Scan(&name)
		res.WithoutAccess = append(res.WithoutAccess, name)
	}
	res.Recipients = len(ok)
	if !send || len(ok) == 0 {
		return res, nil
	}
	by := me.DisplayName
	if by == "" {
		by = me.Handle()
	}
	msg := strings.TrimSpace(in.Message)
	var n int
	// the notifications, their e-mails, the audit entry and the count per
	// hour go together (security review R7: no budget per person before);
	// the lock keeps two shares of one person from both passing the budget
	err = db.Tx(ctx, p.host.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('core.share.hour'), $1::int)`, int32(me.ID()%(1<<31))); err != nil { // #nosec G115 -- a lock key, collisions only wait
			return err
		}
		var sent int64
		if err := tx.QueryRow(ctx, `SELECT COALESCE(sum((after->>'recipients')::bigint), 0) FROM audit_log
			WHERE user_id=$1 AND action='share.send' AND at > now() - interval '1 hour'`, me.ID()).Scan(&sent); err != nil {
			return err
		}
		if per := p.host.Limit(limitPerHour); sent+int64(len(ok)) > per {
			return apperr.TooMany("you shared with too many people in the last hour (max. %d)", per)
		}
		var err error
		n, err = p.host.Notify.SendQ(ctx, tx, ok, notify.Message{Kind: "share", EntityType: in.TargetType, EntityID: in.TargetID, Link: t.link,
			Text: func(lang string) (string, string) {
				params := map[string]string{"by": by, "title": t.title, "message": msg}
				body := p.host.T(ctx, lang, "core.share.mail_body", params)
				if msg != "" {
					body += "\n\n" + p.host.T(ctx, lang, "core.share.mail_message", params)
				}
				return p.host.T(ctx, lang, "core.share.mail_subject", params), body
			}})
		if err != nil {
			return err
		}
		return audit.Log(ctx, tx, "share.send", in.TargetType, in.TargetID, nil, map[string]any{"users": in.Users, "groups": in.Groups, "roles": in.Roles, "recipients": n, "without_access": len(res.WithoutAccess)})
	})
	if err != nil {
		return nil, err
	}
	res.Recipients, res.Sent = n, true
	return res, nil
}
