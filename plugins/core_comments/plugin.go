// Package core_comments provides comments and replies below pages.
//
// Reading requires the View permission on the page's category; writing
// requires a signed-in user and (configurable) View or Edit. Authors can edit
// and delete their own comments; users with the Manage permission and
// administrators can delete every comment. Nothing is lost: edits and
// deletions are written to the audit log, deleted comments stay as
// placeholders.
package core_comments

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/mail"
	"github.com/mtsonline/enterprisewiki/internal/webhook"
	"github.com/mtsonline/enterprisewiki/plugins/core_html"

	_ "embed"
)

//go:embed plugin.json
var manifest []byte

//go:embed migrations/*.sql
var migrations embed.FS

//go:embed locales/*.json
var locales embed.FS

// MaxLen is the maximum comment length in characters.
const MaxLen = 10000

// Plugin is the comments plugin.
type Plugin struct{ host *coreplugin.Host }

func init() { coreplugin.Register(&Plugin{}) }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Migrations implements coreplugin.MigrationsPlugin.
func (p *Plugin) Migrations() fs.FS { s, _ := fs.Sub(migrations, "migrations"); return s }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// Comment is a comment as returned by the API.
type Comment struct {
	ID        int64  `json:"id"`
	ElementID int64  `json:"element_id"`
	ParentID  *int64 `json:"parent_id"`
	AuthorID  *int64 `json:"-"`
	// Person is the id of the author for readers who may open the person
	// (menu on the name), else empty.
	Person    *int64     `json:"author_id,omitempty"`
	Author    string     `json:"author"`
	Body      string     `json:"body"`
	HTML      string     `json:"html"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	Edited    bool       `json:"edited"`
	DeletedAt *time.Time `json:"deleted_at"`
	CanEdit   bool       `json:"can_edit"`
	CanDelete bool       `json:"can_delete"`
	// Pending: waiting for approval (seen by its author and moderators only)
	Pending bool `json:"pending,omitempty"`
	// Guest: written by a guest (the name is what the guest gave)
	Guest    bool `json:"guest,omitempty"`
	status   string
	guestNet *string
	// src is the Markdown the reader sees rendered, cat the category of the
	// page (decorate; names renders them)
	src string
	cat int64
}

// commentCols are the columns of a comment, in the order of scanInto.
const commentCols = `id, element_id, parent_id, author_id, author, body, created_at, updated_at, edited, deleted_at, status, guest_net`

// scanInto returns the targets of commentCols.
func (c *Comment) scanInto() []any {
	return []any{&c.ID, &c.ElementID, &c.ParentID, &c.AuthorID, &c.Author, &c.Body, &c.CreatedAt, &c.UpdatedAt, &c.Edited, &c.DeletedAt, &c.status, &c.guestNet}
}

// CheckImported checks a comment of an import file as saving it would: its
// length, and that storing it as a page keeps all of it (comments are small
// pages, decision of the project owner of 17.12.2026).
func CheckImported(src string) error {
	if _, err := validBody(src); err != nil {
		return err
	}
	raw, err := json.Marshal(core_html.Body{Format: "markdown", Source: src})
	if err != nil {
		return err
	}
	if err := (&core_html.Type{}).CheckKept(raw); err != nil {
		return fmt.Errorf("%w: %v", content.ErrCommentChanged, err)
	}
	return nil
}

// The single permissions of comments (all of them in the template Reader,
// moderating in Manager; decisions of the project owner, 04.12.2026). Each
// is checked on the page, so rules of a page apply too.
const (
	permRead     = "core.comments.read"
	permWrite    = "core.comments.write"
	permEditOwn  = "core.comments.edit_own"
	permDelOwn   = "core.comments.delete_own"
	permModerate = "core.comments.moderate"
)

// checkPolicies asks the content policies of extensions about the text
// of a comment on the page elementID (before the transaction), with the
// person's answer to earlier findings.
func (p *Plugin) checkPolicies(ctx context.Context, host *coreplugin.Host, elementID, cat int64, body string, d content.PolicyDecision) (content.PolicyNote, error) {
	var typ string
	// acl: internal – the type of the page already checked by the caller
	if err := host.DB.QueryRow(ctx, `SELECT type FROM elements WHERE id=$1`, elementID).Scan(&typ); err != nil {
		return content.PolicyNote{}, err
	}
	text, _ := json.Marshal(map[string]string{"text": body})
	return host.Content.CheckPolicies(content.WithPolicyDecision(ctx, d),
		content.PolicyCheck{Kind: "comment", ElementID: elementID, CategoryID: cat, Type: typ, Body: text})
}

// canRead reports whether the caller may read the comments of an element
// (core.comments.read, or moderating them); guests too, with the
// permission in their rules (template guest).
func (p *Plugin) canRead(ctx context.Context, elementID, cat int64) bool {
	return p.host.CanElement(ctx, elementID, cat, permRead) || p.host.CanElement(ctx, elementID, cat, permModerate)
}

// readsAs is canRead for another person (recipients of notifications).
func (p *Plugin) readsAs(ctx context.Context, pr *identity.Principal, elementID, cat int64) bool {
	return p.host.ACL.CanElementAction(ctx, pr, elementID, cat, permRead) || p.host.ACL.CanElementAction(ctx, pr, elementID, cat, permModerate)
}

// canWrite reports whether the caller may comment on an element: signed in,
// core.comments.write there, and the page not archived.
func (p *Plugin) canWrite(ctx context.Context, elementID, cat int64) bool {
	if isGuest(ctx) && p.host.Limit(LimitGuestPerHour) <= 0 {
		return false // guests may not comment on this site
	}
	return p.host.CanElement(ctx, elementID, cat, permWrite) && !p.host.ACL.Archived(ctx, cat)
}

// isGuest reports whether the caller is not signed in.
func isGuest(ctx context.Context) bool {
	me := identity.From(ctx)
	return me == nil || me.ID() == 0
}

func (p *Plugin) get(ctx context.Context, id int64) (*Comment, int64, error) {
	var c Comment
	err := p.host.DB.QueryRow(ctx, `SELECT `+commentCols+` FROM plugin_comments WHERE id=$1`, id).Scan(c.scanInto()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, 0, apperr.NotFound("comment")
	}
	if err != nil {
		return nil, 0, err
	}
	cat, err := p.host.Content.ElementCategory(ctx, c.ElementID, acl.View)
	if err != nil {
		return nil, 0, apperr.NotFound("comment")
	}
	me := identity.From(ctx)
	own := me != nil && c.AuthorID != nil && *c.AuthorID == me.ID()
	if !own && !p.canRead(ctx, c.ElementID, cat) {
		return nil, 0, apperr.NotFound("comment")
	}
	return &c, cat, nil
}

func (p *Plugin) decorate(ctx context.Context, c *Comment, cat int64) {
	me := identity.From(ctx)
	own := me != nil && c.AuthorID != nil && *c.AuthorID == me.ID()
	if c.DeletedAt != nil {
		c.Body, c.HTML = "", ""
		return
	}
	c.Pending, c.Guest = c.status == statusPending, c.guestNet != nil
	// names() renders the Markdown for the reader
	c.src, c.cat = c.Body, cat
	if !own {
		// the source holds "@name" as written; others see the mentions only
		// as names() renders them for the reader
		c.Body = ""
	}
	c.CanEdit = own && p.host.CanElement(ctx, c.ElementID, cat, permEditOwn) && !p.host.ACL.Archived(ctx, cat)
	// the own comments with core.comments.delete_own (in the template
	// reader), those of others only when moderating
	c.CanDelete = (own && p.host.CanElement(ctx, c.ElementID, cat, permDelOwn)) ||
		p.host.CanElement(ctx, c.ElementID, cat, permModerate)
}

// guardBlocks checks the blocks of a comment as saving a page checks them
// (comments are small pages): a block whose settings need a permission
// needs it of the person writing, unless the old text had it already.
func (p *Plugin) guardBlocks(ctx context.Context, old, body string) error {
	var oldBody json.RawMessage
	if old != "" {
		b, err := json.Marshal(core_html.Body{Format: "markdown", Source: old})
		if err != nil {
			return err
		}
		oldBody = b
	}
	newBody, err := json.Marshal(core_html.Body{Format: "markdown", Source: body})
	if err != nil {
		return err
	}
	return p.host.Content.GuardBlocks(ctx, core_html.TypeID, oldBody, newBody)
}

func validBody(s string) (string, error) {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	if s == "" {
		return "", apperr.BadRequest("the comment is empty")
	}
	if utf8.RuneCountInString(s) > MaxLen {
		return "", apperr.BadRequest("a comment can have at most %d characters", MaxLen)
	}
	return s, nil
}

// Setup registers the API.
func (p *Plugin) Setup(host *coreplugin.Host) error {
	host.RegisterPersonalData("comments", "plugin_comments.author_id:own", "plugin_comments.author:name", "plugin_comments.body:text", "plugin_comments.deleted_by:handle", "plugin_comments.approved_by:handle", "plugin_comments_moderation.updated_by")
	p.host = host
	if host.Content != nil {
		// the import checks its comments as saving them would
		host.Content.SetCommentCheck(host.Manifest.ID, CheckImported)
		// and writes them (without notifications)
		host.Content.SetCommentImporter(host.Manifest.ID, p.importComment, p.relinkComment)
		// comments can be switched off on a page, a category or the site
		host.Content.RegisterSwitch(content.Switch{ID: host.Manifest.ID, Labels: map[string]string{"en": "Comments", "de": "Kommentare"}, Global: p.globalEnabled})
		// undoing an import asks it what changed since the run
		host.Content.RegisterImportChanges(host.Manifest.ID, p.importChanges)
		// names of the source without an account can be assigned to one
		host.Content.RegisterImportNames(host.Manifest.ID, content.ImportNameKeeper{Kind: "comments",
			Names: p.importNames, Count: p.countImportNames, Assign: p.assignImportName, Unassign: p.unassignImportName})
	}

	// GET /elements/{id}/comments lists the comments of a page (oldest first).
	// action: core.comments.list
	host.Handle("GET", "/elements/{id}/comments", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		cat, err := host.Content.ElementCategory(ctx, id, acl.View)
		if err != nil {
			return nil, err
		}
		if on, err := p.switchedOn(ctx, id, cat); err != nil || !on {
			// switched off: nothing is shown (the comments stay stored)
			return map[string]any{"comments": []*Comment{}, "can_read": false, "can_comment": false, "off": true}, err
		}
		if !p.canRead(ctx, id, cat) {
			// the page is visible, its comments are not: nothing to list
			return map[string]any{"comments": []*Comment{}, "can_read": false, "can_comment": p.canWrite(ctx, id, cat)}, nil
		}
		rows, err := host.DB.Query(ctx, `SELECT `+commentCols+` FROM plugin_comments WHERE element_id=$1 ORDER BY id LIMIT 2000`, id)
		if err != nil {
			return nil, err
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (*Comment, error) {
			var c Comment
			return &c, r.Scan(c.scanInto()...)
		})
		if err != nil {
			return nil, err
		}
		// waiting for approval: only for its author and the moderators
		mod := p.canModerate(ctx, id, cat)
		me := identity.From(ctx)
		list = slices.DeleteFunc(list, func(c *Comment) bool {
			return c.status != statusPublished && !mod && !(me != nil && me.ID() != 0 && c.AuthorID != nil && *c.AuthorID == me.ID())
		})
		for _, c := range list {
			p.decorate(ctx, c, cat)
		}
		if err := p.names(ctx, list...); err != nil {
			return nil, err
		}
		moderated, _, err := p.moderated(ctx, id, cat)
		if err != nil {
			return nil, err
		}
		return map[string]any{"comments": list, "can_read": true, "can_comment": p.canWrite(ctx, id, cat),
			"can_moderate": mod, "moderated": moderated || me == nil || me.ID() == 0}, nil
	})

	// POST /elements/{id}/comments adds a comment: {"body": "...", "parent_id": null}.
	// action: core.comments.create
	host.Handle("POST", "/elements/{id}/comments", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		me := identity.From(ctx)
		guest := isGuest(ctx)
		cat, err := host.Content.ElementCategory(ctx, id, acl.View)
		if err != nil {
			return nil, err
		}
		if host.ACL.Archived(ctx, cat) {
			return nil, apperr.BadRequest("the page is archived (read-only)")
		}
		if err := p.requireOn(ctx, id, cat); err != nil {
			return nil, err
		}
		if !p.canWrite(ctx, id, cat) {
			if guest {
				return nil, apperr.ErrUnauthorized
			}
			return nil, apperr.ErrForbidden
		}
		var in struct {
			Body     string `json:"body"`
			ParentID *int64 `json:"parent_id"`
			// Name: the name a guest gives (guests only)
			Name string `json:"name"`
			// the answer to the content policies of extensions
			content.PolicyDecision
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		body, err := validBody(in.Body)
		if err != nil {
			return nil, err
		}
		if err := p.guardBlocks(ctx, "", body); err != nil {
			return nil, err
		}
		policy, err := p.checkPolicies(ctx, host, id, cat, body, in.PolicyDecision)
		if err != nil {
			return nil, err
		}
		if in.ParentID != nil {
			// replies attach to the top level comment of the thread
			var el int64
			var pp *int64
			var st string
			if err := host.DB.QueryRow(ctx, `SELECT element_id, parent_id, status FROM plugin_comments WHERE id=$1`, *in.ParentID).Scan(&el, &pp, &st); err != nil || el != id || st != statusPublished {
				return nil, apperr.BadRequest("invalid parent comment")
			}
			// replying needs reading the thread
			if !p.canRead(ctx, id, cat) {
				return nil, apperr.BadRequest("invalid parent comment")
			}
			if pp != nil {
				in.ParentID = pp
			}
		}
		// a guest gives a name and is limited per network and hour; their
		// comments always wait for approval (decision of the project owner,
		// 04.12.2026), the others where moderation is switched on
		author, userID := "", any(nil)
		var net *string
		if guest {
			if author, err = guestName(in.Name); err != nil {
				return nil, err
			}
			n := guestNet(audit.ClientIP(ctx))
			net = &n
		} else {
			author, userID = displayName(me), me.ID()
		}
		moderated, _, err := p.moderated(ctx, id, cat)
		if err != nil {
			return nil, err
		}
		status := statusPublished
		if guest || moderated {
			status = statusPending
		}
		var c Comment
		err = pgx.BeginFunc(ctx, host.DB, func(tx pgx.Tx) error {
			if guest {
				if err := p.guestAllowed(ctx, tx, *net); err != nil {
					return err
				}
			}
			if err := tx.QueryRow(ctx, `INSERT INTO plugin_comments(element_id, parent_id, author_id, author, body, status, guest_net) VALUES ($1,$2,$3,$4,$5,$6,$7)
				RETURNING `+commentCols, id, in.ParentID, userID, author, body, status, net).Scan(c.scanInto()...); err != nil {
				return err
			}
			if status == statusPublished {
				if err := p.announce(ctx, tx, &c, cat, body); err != nil {
					return err
				}
			}
			if err := policy.Log(ctx, tx, "comment", c.ID); err != nil {
				return err
			}
			return audit.Log(ctx, tx, "comment.create", "comment", c.ID, nil, map[string]any{"element_id": id, "body": body, "status": status, "guest_net": net})
		})
		if err != nil {
			return nil, err
		}
		p.decorate(ctx, &c, cat)
		if status == statusPublished {
			p.emitComment(ctx, &c, cat, body)
		}
		if err := p.names(ctx, &c); err != nil {
			return nil, err
		}
		return h.Created{V: &c}, nil
	})

	// PUT /comments/{id} edits an own comment: {"body": "..."}.
	// action: core.comments.update
	host.Handle("PUT", "/comments/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		c, cat, err := p.get(ctx, id)
		if err != nil {
			return nil, err
		}
		if err := p.requireOn(ctx, c.ElementID, cat); err != nil {
			return nil, err
		}
		p.decorate(ctx, c, cat)
		if !c.CanEdit {
			return nil, apperr.ErrForbidden
		}
		var in struct {
			Body string `json:"body"`
			// the answer to the content policies of extensions
			content.PolicyDecision
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		body, err := validBody(in.Body)
		if err != nil {
			return nil, err
		}
		if err := p.guardBlocks(ctx, c.src, body); err != nil {
			return nil, err
		}
		policy, err := p.checkPolicies(ctx, host, c.ElementID, cat, body, in.PolicyDecision)
		if err != nil {
			return nil, err
		}
		before := c.Body
		err = pgx.BeginFunc(ctx, host.DB, func(tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `UPDATE plugin_comments SET body=$2, edited=true, updated_at=now() WHERE id=$1 RETURNING updated_at`, id, body).Scan(&c.UpdatedAt); err != nil {
				return err
			}
			if err := policy.Log(ctx, tx, "comment", id); err != nil {
				return err
			}
			return audit.Log(ctx, tx, "comment.update", "comment", id, map[string]string{"body": before}, map[string]string{"body": body})
		})
		if err != nil {
			return nil, err
		}
		c.Body, c.Edited = body, true
		p.decorate(ctx, c, cat)
		if err := p.names(ctx, c); err != nil {
			return nil, err
		}
		return c, nil
	})

	// DELETE /comments/{id} deletes a comment (author, Manage permission or admin).
	// action: core.comments.delete
	host.Handle("DELETE", "/comments/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		c, cat, err := p.get(ctx, id)
		if err != nil {
			return nil, err
		}
		if c.DeletedAt != nil {
			return h.NoContent{}, nil
		}
		body := c.Body
		p.decorate(ctx, c, cat)
		if !c.CanDelete {
			return nil, apperr.ErrForbidden
		}
		err = pgx.BeginFunc(ctx, host.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE plugin_comments SET deleted_at=now(), deleted_by=$2 WHERE id=$1`, id, identity.From(ctx).Handle()); err != nil {
				return err
			}
			return audit.Log(ctx, tx, "comment.delete", "comment", id, map[string]any{"element_id": c.ElementID, "author": c.Author, "body": body}, nil)
		})
		if err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})
	p.setupModeration(host)
	return nil
}

// notify e-mails the creator of the page and the participants of the thread
// (only users who can see the page and want comment notifications).
func (p *Plugin) notify(ctx context.Context, tx pgx.Tx, c *Comment, cat int64) error {
	me := identity.From(ctx)
	var creator *int64
	var titles map[string]string
	// acl: page checked by the caller; recipients are checked below (CanElement)
	if err := tx.QueryRow(ctx, `SELECT created_by, titles FROM elements WHERE id=$1`, c.ElementID).Scan(&creator, &titles); err != nil {
		return err
	}
	ids := map[int64]bool{}
	if creator != nil {
		ids[*creator] = true
	}
	if c.ParentID != nil {
		rows, err := tx.Query(ctx, `SELECT DISTINCT author_id FROM plugin_comments WHERE (id=$1 OR parent_id=$1) AND author_id IS NOT NULL AND deleted_at IS NULL`, *c.ParentID)
		if err != nil {
			return err
		}
		authors, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		for _, a := range authors {
			ids[a] = true
		}
	}
	// not the author nor who approves it
	if c.AuthorID != nil {
		delete(ids, *c.AuthorID)
	}
	if me != nil {
		delete(ids, me.ID())
	}
	list := []int64{}
	// one query for all of them, inside the transaction (S-01)
	prs, err := p.host.Auth.LoadPrincipalsQ(ctx, tx, slices.Sorted(maps.Keys(ids)))
	if err != nil {
		return err
	}
	for _, pr := range prs {
		// only who may read the comments there (core.comments.read or moderate)
		if p.host.ACL.CanElement(ctx, pr, c.ElementID, cat, acl.View) && p.readsAs(ctx, pr, c.ElementID, cat) {
			list = append(list, pr.UserID)
		}
	}
	us, err := p.host.Mail.Users(ctx, tx, list)
	if err != nil {
		return err
	}
	cfg := p.host.Config.Get()
	base := strings.TrimSuffix(cfg.Server.BaseURL, "/")
	text := c.Body
	if r := []rune(text); len(r) > 2000 {
		text = string(r[:2000]) + "…"
	}
	for _, u := range us {
		if !u.Wants("comments") {
			continue
		}
		page := titles[u.Lang]
		if page == "" {
			for _, t := range titles {
				page = t
				break
			}
		}
		params := map[string]string{"name": u.Name, "author": c.Author, "page": page, "text": text, "site": cfg.UI.SiteName,
			"url": fmt.Sprintf("%s/e/%d#ew-comment-%d", base, c.ElementID, c.ID), "profile": base + "/app/profile"}
		if _, err := p.host.Mail.Enqueue(ctx, tx, mail.Message{To: []string{u.Email},
			Subject: p.host.T(ctx, u.Lang, "core.comments.mail_subject", params), Text: p.host.T(ctx, u.Lang, "core.comments.mail_body", params),
			Source: "core.comments", Ref: fmt.Sprintf("comment:%d", c.ID)}); err != nil {
			return err // the comment is not stored without its notifications
		}
	}
	return nil
}

// displayName is the name stored with a comment (for e-mails, webhooks and
// accounts deleted later). The handle is not stored: it can be an e-mail
// address and is shown only to readers who may look the person up (names).
func displayName(p *identity.Principal) string {
	return p.DisplayName
}

// readerLang is the language of the person reading, or the default
// language of the wiki (guests).
func (p *Plugin) readerLang(ctx context.Context) string {
	if me := identity.From(ctx); me != nil && me.Language != "" {
		return me.Language
	}
	return p.host.Config.Get().I18n.DefaultLanguage
}

// names sets the authors of comments and the people mentioned in their
// texts as the caller may see them: authors by their display name (never
// the handle), with the id only for who may open the person
// (content.PeopleRefs); the texts rendered for the reader (render).
func (p *Plugin) names(ctx context.Context, list ...*Comment) error {
	if err := p.render(ctx, list); err != nil {
		return err
	}
	var ids []int64
	for _, c := range list {
		if c.AuthorID != nil {
			ids = append(ids, *c.AuthorID)
		}
	}
	refs, err := p.host.Content.PeopleRefs(ctx, ids)
	if err != nil {
		return err
	}
	for _, c := range list {
		if c.AuthorID != nil {
			if r, ok := refs[*c.AuthorID]; ok {
				c.Author, c.Person = r.Name, r.ID
			}
		}
	}
	return nil
}

// emitComment reports a new comment to the webhooks (title of the page, author, beginning of the text).
func (p *Plugin) emitComment(ctx context.Context, c *Comment, cat int64, body string) {
	host := p.host
	if host.Webhooks == nil {
		return
	}
	var titles map[string]string
	// acl: page checked by the caller; webhooks check their owner (see webhook)
	_ = host.DB.QueryRow(ctx, `SELECT titles FROM elements WHERE id=$1`, c.ElementID).Scan(&titles)
	title := titles[host.Config.Get().I18n.DefaultLanguage]
	if title == "" {
		for _, t := range titles {
			title = t
			break
		}
	}
	excerpt := strings.Join(strings.Fields(body), " ")
	if r := []rune(excerpt); len(r) > 200 {
		excerpt = string(r[:200]) + " …"
	}
	host.Webhooks.Emit(ctx, webhook.Event{Name: "comment.create", CategoryID: cat, Actor: c.Author,
		Object: webhook.Object{Type: "comment", ID: c.ID, Title: title, URL: fmt.Sprintf("/e/%d#ew-comment-%d", c.ElementID, c.ID)},
		Data:   map[string]any{"author": c.Author, "excerpt": excerpt, "reply": c.ParentID != nil, "element_id": c.ElementID}})
}
