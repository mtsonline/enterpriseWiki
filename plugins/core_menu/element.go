package core_menu

// Menus are elements of the type core.menu (decision of the project owner,
// 01.12.2026): they live in a category – the category Website (0) unless
// another one is chosen – with its permissions, the trash, versions and the
// audit of elements. The body is the menu: its default position, style,
// order and items; the name is the title of the element. A menu has one
// language: the labels of its items carry every language themselves.

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// TypeID is the element type of menus.
const TypeID = "core.menu"

// EditPerm is needed, in addition to the permissions of the element, to
// create, change or delete a menu: a menu is navigation of every page that
// shows it.
const EditPerm = "core.menu.edit"

// body is what the element stores (the name is its title).
type body struct {
	Location string `json:"location"`
	Style    string `json:"style"`
	Position int    `json:"position"`
	Items    []Item `json:"items"`
}

// decodeBody reads and checks a stored or sent body.
func decodeBody(raw json.RawMessage) (body, error) {
	var b body
	if len(raw) > 0 {
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&b); err != nil {
			return b, apperr.BadRequest("invalid menu: %v", err)
		}
	}
	if !locRe.MatchString(b.Location) {
		return b, apperr.BadRequest("invalid location %q", b.Location)
	}
	if !styleRe.MatchString(b.Style) {
		return b, apperr.BadRequest("invalid style")
	}
	if b.Items == nil {
		b.Items = []Item{}
	}
	return b, normalize(b.Items, 1)
}

// Type is the element type core.menu.
type Type struct{ p *Plugin }

// TypeID implements content.ElementType.
func (t *Type) TypeID() string { return TypeID }

// Labels implements content.ElementType.
func (t *Type) Labels() map[string]string { return map[string]string{"en": "Menu", "de": "Menü"} }

// Normalize implements content.ElementType: a valid menu, items checked.
func (t *Type) Normalize(raw json.RawMessage) (json.RawMessage, error) {
	b, err := decodeBody(raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(b)
}

// Render implements content.ElementType: the items as a nested list of
// their labels (the menu itself is shown where it is placed, resolved for
// the viewer; the page of the element only names what it holds).
func (t *Type) Render(_ context.Context, rc content.RenderContext, raw json.RawMessage) (string, error) {
	b, err := decodeBody(raw)
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	var list func(items []Item)
	list = func(items []Item) {
		if len(items) == 0 {
			return
		}
		sb.WriteString("<ul>")
		for _, it := range items {
			sb.WriteString("<li>")
			l := it.Label[rc.Lang]
			if l == "" {
				for _, v := range it.Label {
					if v != "" {
						l = v
						break
					}
				}
			}
			if l == "" {
				l = fmt.Sprintf("(%s)", it.Type)
			}
			sb.WriteString(html.EscapeString(l))
			list(it.Children)
			sb.WriteString("</li>")
		}
		sb.WriteString("</ul>")
	}
	list(b.Items)
	return sb.String(), nil
}

// Text implements content.ElementType (menus are never in the search).
func (t *Type) Text(json.RawMessage) string { return "" }

// EmptyBody implements content.ElementType: a submenu without items.
func (t *Type) EmptyBody() json.RawMessage {
	return json.RawMessage(`{"location":"","style":"","position":0,"items":[]}`)
}

// Unlisted implements content.Unlisted: menus are shown where they are
// placed, never in listings, sources, feeds or the search.
func (t *Type) Unlisted() bool { return true }

// CheckCreate implements content.Guard: creating a menu needs EditPerm
// besides the permission to create in the category.
func (t *Type) CheckCreate(ctx context.Context, _ *content.Service, _ int64) error {
	return perm.Require(ctx, EditPerm)
}

// CheckChange implements content.Guard: changing, moving, deleting or
// restoring a menu needs EditPerm besides the permissions of the element.
// A menu has one language (the labels carry the languages): no
// translations.
func (t *Type) CheckChange(ctx context.Context, _ *content.Service, el *content.Element, oldBody, newBody json.RawMessage) error {
	if err := perm.Require(ctx, EditPerm); err != nil {
		return err
	}
	// (a new element or a copy has no id yet: its first body is no translation)
	if el.ID != 0 && oldBody == nil && newBody != nil {
		return apperr.BadRequest("a menu has one language: the labels of its items are translated in the menu itself")
	}
	return nil
}

type querier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

// list returns the menus (not in the trash) with their current body,
// ordered by location, position and id. viewer limits them to the menus
// the caller may view; without it every menu is returned (internal checks
// such as cycles of submenus, which reveal nothing).
func (p *Plugin) list(ctx context.Context, q querier, viewer bool) ([]Menu, error) {
	args := []any{TypeID}
	where := ""
	if viewer {
		f, err := p.host.ACL.ElementFilter(ctx, identity.From(ctx), acl.View)
		if err != nil {
			return nil, err
		}
		where = " AND " + f.SQL("e", &args)
	}
	// acl: filtered by ElementFilter for viewers; without it only for
	// internal checks that show nothing (see list)
	rows, err := q.Query(ctx, `SELECT e.id, e.category_id, COALESCE(NULLIF(e.titles->>e.original_lang, ''), ''), r.body, e.updated_at
		FROM elements e
		JOIN LATERAL (SELECT body FROM element_revisions WHERE element_id = e.id AND lang = e.original_lang ORDER BY rev DESC LIMIT 1) r ON true
		WHERE e.type = $1 AND e.deleted_at IS NULL`+where+`
		ORDER BY r.body->>'location', (r.body->>'position')::int, e.id`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Menu, error) {
		var m Menu
		var raw json.RawMessage
		if err := r.Scan(&m.ID, &m.CategoryID, &m.Name, &raw, &m.UpdatedAt); err != nil {
			return m, err
		}
		var b body
		if err := json.Unmarshal(raw, &b); err != nil {
			return m, err
		}
		m.Location, m.Style, m.Position, m.Items = b.Location, b.Style, b.Position, b.Items
		if m.Items == nil {
			m.Items = []Item{}
		}
		return m, nil
	})
}

// menuBody is the body of an element for a menu sent to the API.
func menuBody(m Menu) json.RawMessage {
	raw, _ := json.Marshal(body{Location: m.Location, Style: m.Style, Position: m.Position, Items: m.Items})
	return raw
}

// guestView is the rule a new menu in the category Website gets: the
// category has no rules of its own (only the administration sees it, plan
// of category 0), but its menus are navigation for everybody; their items
// are shown only to who may view their targets.
var guestView = content.ElementRuleInput{SubjectType: "guest", Permissions: acl.View}
