package core_comments

// Moderation of comments (decision of the project owner, 04.12.2026):
// whether comments wait for approval before others see them is a setting
// on the whole site, on a category (for it and below) and on one page; the
// nearest one counts. Comments of guests always wait. A waiting comment is
// seen by its author and the moderators only; notifications, mentions and
// webhooks follow when it is approved, in the transaction of the approval.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
	"github.com/mtsonline/enterprisewiki/plugins/core_mentions"
)

// The states of a comment.
const (
	statusPublished = "published"
	statusPending   = "pending"
)

// LimitGuestPerHour bounds the comments of guests per network and hour
// (0: guests never comment, whatever the rules say).
const LimitGuestPerHour = "core.comments.guest_per_hour"

// permSettings changes the moderation of the whole site.
const permSettings = "core.comments.settings"

// canModerate reports whether the caller moderates the comments of an
// element (core.comments.moderate there).
func (p *Plugin) canModerate(ctx context.Context, elementID, cat int64) bool {
	return !isGuest(ctx) && p.host.CanElement(ctx, elementID, cat, permModerate)
}

// globalEnabled reports whether comments are on for the whole site (the
// setting "enabled", default on); off overrules every page and category.
func (p *Plugin) globalEnabled() bool {
	v, ok := p.host.Settings()["enabled"].(bool)
	return !ok || v
}

// switchedOn reports whether comments are on for an element (content.FeatureOn).
func (p *Plugin) switchedOn(ctx context.Context, elementID, cat int64) (bool, error) {
	on, _, err := p.host.Content.FeatureOn(ctx, p.host.Manifest.ID, elementID, cat)
	return on, err
}

// requireOn refuses a new or changed comment where comments are off.
func (p *Plugin) requireOn(ctx context.Context, elementID, cat int64) error {
	on, err := p.switchedOn(ctx, elementID, cat)
	if err != nil {
		return err
	}
	if !on {
		return apperr.Forbidden("comments are switched off here")
	}
	return nil
}

// globalModerated is the setting of the whole site.
func (p *Plugin) globalModerated() bool {
	v, _ := p.host.Settings()["moderation"].(bool)
	return v
}

// moderated reports whether new comments on an element wait for approval,
// and where that is set: "element", "category" (the nearest one above) or
// "site".
func (p *Plugin) moderated(ctx context.Context, elementID, cat int64) (bool, string, error) {
	var on bool
	var from string
	// acl: internal – the setting of the element and its categories (the caller checked the element)
	err := p.host.DB.QueryRow(ctx, `SELECT moderated, src FROM (
			SELECT moderated, 'element' AS src, 100000 AS lvl FROM plugin_comments_moderation WHERE element_id = $1
			UNION ALL
			SELECT m.moderated, 'category', nlevel(c.path) FROM plugin_comments_moderation m JOIN categories c ON c.id = m.category_id
			WHERE c.path @> (SELECT path FROM categories WHERE id = $2)
		) x ORDER BY lvl DESC LIMIT 1`, elementID, cat).Scan(&on, &from)
	if errors.Is(err, pgx.ErrNoRows) {
		return p.globalModerated(), "site", nil
	}
	return on, from, err
}

// announce sends what follows from a visible comment, inside tx: e-mails to
// the people of the thread and mentions (with the rights of its author).
func (p *Plugin) announce(ctx context.Context, tx pgx.Tx, c *Comment, cat int64, body string) error {
	if err := p.notify(ctx, tx, c, cat); err != nil {
		return err
	}
	if c.AuthorID == nil {
		return nil // guests mention nobody
	}
	// mentions in the name of the author (they may be approved by someone else)
	author, err := p.host.Auth.LoadPrincipalQ(ctx, tx, *c.AuthorID)
	if err != nil {
		return nil // the account is gone: no mentions
	}
	var titles map[string]string
	// acl: page checked by the caller; mentioned people are checked by core.mentions (CanElement)
	if err := tx.QueryRow(ctx, `SELECT titles FROM elements WHERE id=$1`, c.ElementID).Scan(&titles); err != nil {
		return err
	}
	title := titles[p.host.Config.Get().I18n.DefaultLanguage]
	for _, t := range titles {
		if title == "" {
			title = t
		}
	}
	return core_mentions.NotifyTx(identity.With(ctx, author), tx, "comment", c.ID, c.ElementID, cat, title,
		fmt.Sprintf("/e/%d#ew-comment-%d", c.ElementID, c.ID), body, func(pr *identity.Principal) bool {
			return p.readsAs(ctx, pr, c.ElementID, cat)
		})
}

// guestName checks the name a guest gives (plain text, 2 to 80 characters).
func guestName(s string) (string, error) {
	s = strings.Join(strings.Fields(s), " ")
	if n := utf8.RuneCountInString(s); n < 2 || n > 80 || strings.ContainsAny(s, "<>@") {
		return "", apperr.BadRequest("please give your name (2 to 80 characters, without < > @)")
	}
	return s, nil
}

// guestNet shortens an address to its network (IPv4 /24, IPv6 /48): enough
// for the limit and the audit log, not one person's address.
func guestNet(ip string) string {
	a := net.ParseIP(ip)
	switch {
	case a == nil:
		return "unknown"
	case a.To4() != nil:
		return a.Mask(net.CIDRMask(24, 32)).String() + "/24"
	default:
		return a.Mask(net.CIDRMask(48, 128)).String() + "/48"
	}
}

// guestAllowed checks the limit of guest comments per network and hour,
// inside tx (one lock per network, so parallel requests count right).
func (p *Plugin) guestAllowed(ctx context.Context, tx pgx.Tx, network string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('core.comments.guest:' || $1))`, network); err != nil {
		return err
	}
	var n int64
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM plugin_comments WHERE guest_net = $1 AND created_at > now() - interval '1 hour'`, network).Scan(&n); err != nil {
		return err
	}
	if n >= p.host.Limit(LimitGuestPerHour) {
		return apperr.TooMany("too many comments from your network, please try again later")
	}
	return nil
}

// moderationTarget is the place of a setting: a category or an element.
type moderationTarget struct {
	CategoryID *int64 `json:"category_id"`
	ElementID  *int64 `json:"element_id"`
}

// resolve checks the target and returns the element (0 for a category) and
// the category whose rights apply; the caller must moderate there.
func (p *Plugin) resolve(ctx context.Context, t moderationTarget, change bool) (int64, int64, error) {
	switch {
	case t.ElementID != nil && t.CategoryID == nil:
		cat, err := p.host.Content.ElementCategory(ctx, *t.ElementID, acl.View)
		if err != nil {
			return 0, 0, err
		}
		if change && !p.canModerate(ctx, *t.ElementID, cat) {
			return 0, 0, apperr.Forbidden("changing the moderation needs the permission %q", permModerate)
		}
		return *t.ElementID, cat, nil
	case t.CategoryID != nil && t.ElementID == nil:
		if err := p.host.Content.Require(ctx, *t.CategoryID, acl.View); err != nil {
			return 0, 0, err
		}
		if change && (isGuest(ctx) || !p.host.Can(ctx, *t.CategoryID, permModerate)) {
			return 0, 0, apperr.Forbidden("changing the moderation needs the permission %q", permModerate)
		}
		return 0, *t.CategoryID, nil
	}
	return 0, 0, apperr.BadRequest("give either category_id or element_id")
}

// setupModeration registers the routes of the moderation.
func (p *Plugin) setupModeration(host *coreplugin.Host) {
	// GET/PUT /settings {"moderation": true, "enabled": true}: the settings
	// of the whole site
	// action: core.comments.settings.get
	host.Handle("GET", "/settings", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if isGuest(r.Context()) {
			return nil, apperr.ErrUnauthorized
		}
		return map[string]any{"moderation": p.globalModerated(), "enabled": p.globalEnabled()}, nil
	})
	// action: core.comments.settings.update
	host.Handle("PUT", "/settings", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		if err := perm.Require(ctx, permSettings); err != nil {
			return nil, err
		}
		var in struct {
			Moderation *bool `json:"moderation"`
			Enabled    *bool `json:"enabled"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if in.Moderation == nil && in.Enabled == nil {
			return nil, apperr.BadRequest("moderation or enabled is required")
		}
		before := map[string]any{"moderation": p.globalModerated(), "enabled": p.globalEnabled()}
		err := host.Config.Update(func(c *config.Config) error {
			if c.Settings == nil {
				c.Settings = map[string]map[string]any{}
			}
			if c.Settings[host.Manifest.ID] == nil {
				c.Settings[host.Manifest.ID] = map[string]any{}
			}
			if in.Moderation != nil {
				c.Settings[host.Manifest.ID]["moderation"] = *in.Moderation
			}
			if in.Enabled != nil {
				c.Settings[host.Manifest.ID]["enabled"] = *in.Enabled
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		after := map[string]any{"moderation": p.globalModerated(), "enabled": p.globalEnabled()}
		_ = audit.Log(ctx, host.DB, "comment.settings", "plugin", 0, before, after)
		return after, nil
	})

	// GET /moderation?category=ID or ?element=ID: whether comments there
	// wait for approval, the own setting of the place (null: as above) and
	// where the setting that counts comes from
	// action: core.comments.moderation.get
	host.Handle("GET", "/moderation", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		var t moderationTarget
		for key, dst := range map[string]**int64{"category": &t.CategoryID, "element": &t.ElementID} {
			if raw := r.URL.Query().Get(key); raw != "" {
				v, err := strconv.ParseInt(raw, 10, 64)
				if err != nil || v < 0 {
					return nil, apperr.BadRequest("%s must be an id", key)
				}
				*dst = &v
			}
		}
		el, cat, err := p.resolve(ctx, t, false)
		if err != nil {
			return nil, err
		}
		var own *bool
		// acl: checked above (resolve)
		q, arg := `SELECT moderated FROM plugin_comments_moderation WHERE category_id = $1`, cat
		if el != 0 {
			q, arg = `SELECT moderated FROM plugin_comments_moderation WHERE element_id = $1`, el
		}
		var v bool
		if err := host.DB.QueryRow(ctx, q, arg).Scan(&v); err == nil {
			own = &v
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		on, from, err := p.moderated(ctx, el, cat)
		if err != nil {
			return nil, err
		}
		change := !isGuest(ctx) && ((el != 0 && p.canModerate(ctx, el, cat)) || (el == 0 && p.host.Can(ctx, cat, permModerate)))
		return map[string]any{"moderated": on, "own": own, "from": from, "can_change": change}, nil
	})

	// PUT /moderation {"category_id": 3, "moderated": true}: set (true or
	// false) or remove (null) the setting of a category or page
	// action: core.comments.moderation.update
	host.Handle("PUT", "/moderation", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		var in struct {
			moderationTarget
			Moderated *bool `json:"moderated"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		el, cat, err := p.resolve(ctx, in.moderationTarget, true)
		if err != nil {
			return nil, err
		}
		me := identity.From(ctx)
		err = pgx.BeginFunc(ctx, host.DB, func(tx pgx.Tx) error {
			col, id := "category_id", cat
			if el != 0 {
				col, id = "element_id", el
			}
			// acl: checked above (resolve)
			if _, err := tx.Exec(ctx, `DELETE FROM plugin_comments_moderation WHERE `+col+` = $1`, id); err != nil {
				return err
			}
			if in.Moderated != nil {
				if _, err := tx.Exec(ctx, `INSERT INTO plugin_comments_moderation(`+col+`, moderated, updated_by) VALUES ($1, $2, $3)`, id, *in.Moderated, me.ID()); err != nil {
					return err
				}
			}
			return audit.Log(ctx, tx, "comment.moderation", strings.TrimSuffix(col, "_id"), id, nil, map[string]any{"moderated": in.Moderated})
		})
		if err != nil {
			return nil, err
		}
		on, from, err := p.moderated(ctx, el, cat)
		if err != nil {
			return nil, err
		}
		return map[string]any{"moderated": on, "own": in.Moderated, "from": from, "can_change": true}, nil
	})

	// POST /comments/{id}/approve makes a waiting comment visible
	// (core.comments.moderate); notifications and mentions follow now.
	// action: core.comments.approve
	host.Handle("POST", "/comments/{id}/approve", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		c, cat, err := p.get(ctx, id)
		if err != nil {
			return nil, err
		}
		if !p.canModerate(ctx, c.ElementID, cat) {
			return nil, apperr.ErrForbidden
		}
		if c.DeletedAt != nil || c.status != statusPending {
			return nil, apperr.Conflict("the comment does not wait for approval")
		}
		body := c.Body
		err = pgx.BeginFunc(ctx, host.DB, func(tx pgx.Tx) error {
			// only one approval: the row must still wait
			tag, err := tx.Exec(ctx, `UPDATE plugin_comments SET status=$2, approved_by=$3, approved_at=now() WHERE id=$1 AND status=$4 AND deleted_at IS NULL`,
				id, statusPublished, identity.From(ctx).Handle(), statusPending)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return apperr.Conflict("the comment does not wait for approval")
			}
			c.status = statusPublished
			if err := p.announce(ctx, tx, c, cat, body); err != nil {
				return err
			}
			return audit.Log(ctx, tx, "comment.approve", "comment", id, nil, map[string]any{"element_id": c.ElementID})
		})
		if err != nil {
			return nil, err
		}
		p.emitComment(ctx, c, cat, body)
		p.decorate(ctx, c, cat)
		if err := p.names(ctx, c); err != nil {
			return nil, err
		}
		return c, nil
	})
}
