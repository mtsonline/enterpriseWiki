// Package core_mentions notifies people mentioned with @name (user name, or
// name@provider for external accounts) in pages and comments. Each person
// is notified once per page or comment, and only if they may see it.
package core_mentions

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"io/fs"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/notify"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

//go:embed plugin.json
var manifest []byte

//go:embed locales/*.json
var locales embed.FS

//go:embed migrations/*.sql
var migrations embed.FS

// Plugin is the mentions plugin.
type Plugin struct{ host *coreplugin.Host }

// instances holds the plugin instance of each site (for Notify).
var instances coreplugin.PerSite[*Plugin]

func init() { coreplugin.Register(&Plugin{}) }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// Migrations implements coreplugin.MigrationsPlugin.
func (p *Plugin) Migrations() fs.FS { s, _ := fs.Sub(migrations, "migrations"); return s }

// Setup implements coreplugin.SetupPlugin.
func (p *Plugin) Setup(host *coreplugin.Host) error {
	host.RegisterPersonalData("mentions", "plugin_mentions.user_id:own")
	instances.Set(host, p)
	p.host = host
	notify.RegisterKind("mention", "core.mentions.kind")
	// durable: a mention in a saved page is never lost (repeated after an error)
	host.Content.OnChangeDurable("core.mentions", func(ctx context.Context, event, etype string, id int64) error {
		if etype != "element" || (event != "create" && event != "update") || !host.Active() {
			return nil
		}
		return p.element(context.WithoutCancel(ctx), id)
	})
	return nil
}

// Handles returns the mentioned handles of a text (without duplicates).
func Handles(text string) []string { return content.Mentions(text, 50) }

// element notifies the people mentioned in the latest revisions of an element.
func (p *Plugin) element(ctx context.Context, id int64) error {
	var typ string
	var cat int64
	var titles map[string]string
	// acl: the mentioned people are checked in notify (CanElement)
	err := p.host.DB.QueryRow(ctx, `SELECT type, category_id, titles FROM elements WHERE id=$1`, id).Scan(&typ, &cat, &titles)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // gone in the meantime
	}
	if err != nil {
		return err
	}
	t := p.host.Content.Type(typ)
	if t == nil {
		return nil
	}
	rows, err := p.host.DB.Query(ctx, `SELECT DISTINCT ON (lang) body FROM element_revisions WHERE element_id=$1 ORDER BY lang, rev DESC`, id)
	if err != nil {
		return err
	}
	bodies, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		return err
	}
	var text strings.Builder
	for _, body := range bodies {
		text.WriteString(t.Text(body))
		text.WriteByte('\n')
	}
	title := titles[p.host.Config.Get().I18n.DefaultLanguage]
	for _, v := range titles {
		if title == "" {
			title = v
		}
	}
	// "mentioned once" and the notification are stored together
	return pgx.BeginFunc(ctx, p.host.DB, func(tx pgx.Tx) error {
		return p.notify(ctx, tx, "element", id, id, cat, title, fmt.Sprintf("/e/%d", id), text.String(), nil)
	})
}

// NotifyTx notifies the people mentioned in text (e.g. a comment) once per
// entity (in element elementID, whose rights apply), inside the transaction
// tx that stores the text: the
// notification is stored with it or not at all. It is used by other
// plugins and does nothing while this plugin is disabled. may, if not nil,
// is what a mentioned person needs besides viewing the element (comments:
// reading the comments there); who lacks it is not notified.
func NotifyTx(ctx context.Context, tx pgx.Tx, entityType string, entityID, elementID, categoryID int64, title, link, text string, may func(*identity.Principal) bool) error {
	instance := instances.Get(ctx)
	if instance == nil || instance.host == nil || !instance.host.Active() {
		return nil
	}
	return instance.notify(ctx, tx, entityType, entityID, elementID, categoryID, title, link, text, may)
}

func (p *Plugin) notify(ctx context.Context, tx pgx.Tx, entityType string, entityID, elementID, categoryID int64, title, link, text string, may func(*identity.Principal) bool) error {
	handles := Handles(text)
	me := identity.From(ctx)
	if len(handles) == 0 || me == nil || !perm.HasP(me, "core.mentions.use") {
		return nil
	}
	var ids []int64
	for _, hdl := range handles {
		name, provider, ok := strings.Cut(hdl, "@")
		var id int64
		var err error
		if ok {
			err = tx.QueryRow(ctx, `SELECT id FROM users WHERE lower(username)=$1 AND lower(provider)=$2 AND NOT disabled`, name, provider).Scan(&id)
		} else {
			err = tx.QueryRow(ctx, `SELECT id FROM users WHERE lower(username)=$1 AND NOT disabled ORDER BY provider <> 'local', id LIMIT 1`, name).Scan(&id)
		}
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && id == me.ID()) {
			continue
		}
		if err != nil {
			return err
		}
		// only people who may see it; loaded with the transaction (never a
		// second connection while one is held)
		pr, err := p.host.Auth.LoadPrincipalQ(ctx, tx, id)
		if err != nil || !p.host.ACL.CanElement(ctx, pr, elementID, categoryID, acl.View) || (may != nil && !may(pr)) {
			continue
		}
		// once per entity and person
		tag, err := tx.Exec(ctx, `INSERT INTO plugin_mentions(entity_type, entity_id, user_id) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, entityType, entityID, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	by := me.DisplayName
	if by == "" {
		by = me.Handle()
	}
	excerpt := excerptAround(text, handles)
	_, err := p.host.Notify.SendQ(ctx, tx, ids, notify.Message{Kind: "mention", EntityType: entityType, EntityID: entityID, Link: link,
		Text: func(lang string) (string, string) {
			params := map[string]string{"by": by, "title": title, "excerpt": excerpt}
			return p.host.T(ctx, lang, "core.mentions.mail_subject", params), p.host.T(ctx, lang, "core.mentions.mail_body", params)
		}})
	return err
}

// excerptAround returns the text around the first mention (max. 300 characters).
func excerptAround(text string, handles []string) string {
	flat := strings.Join(strings.Fields(text), " ")
	i := strings.Index(strings.ToLower(flat), "@"+handles[0])
	if i < 0 {
		i = 0
	}
	r := []rune(flat)
	start := len([]rune(flat[:i])) - 120
	if start < 0 {
		start = 0
	}
	end := start + 300
	if end > len(r) {
		end = len(r)
	}
	out := string(r[start:end])
	if start > 0 {
		out = "… " + out
	}
	if end < len(r) {
		out += " …"
	}
	// the recipient may not be allowed to find the others mentioned
	return content.MaskMentions(out)
}
