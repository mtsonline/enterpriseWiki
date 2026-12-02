// Package core_menu provides menus. A menu is an element of the type
// core.menu (see element.go), placed at a position offered by the template
// (header, sidebar, footer, ...); it contains nested items that point to a
// category, an element of any type, a URL or another menu (a submenu, for
// multilevel menus). A menu is shown only to who may view its element, and
// its category and element items only to users who may view them.
package core_menu

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

//go:embed plugin.json
var manifest []byte

//go:embed locales/*.json
var locales embed.FS

// Plugin is the menu plugin.
type Plugin struct{ host *coreplugin.Host }

func init() { coreplugin.Register(&Plugin{}) }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { sub, _ := fs.Sub(locales, "locales"); return sub }

// Item is a menu entry. Type is the kind of target:
//
//	url       a free link (URL)
//	category  a category (CategoryID), shown only to users who may view it
//	element   an element of any type (ElementID), same permission rule
//	menu      another menu (MenuID): its items become this item's submenu
//	heading   no target, only a label for the children (a group)
//
// The label may be empty for category, element and menu targets: the title
// of the target is shown then (in the user's language).
type Item struct {
	Label      map[string]string `json:"label"`
	Type       string            `json:"type,omitempty"`
	URL        string            `json:"url,omitempty"`
	CategoryID int64             `json:"category_id,omitempty"`
	ElementID  int64             `json:"element_id,omitempty"`
	MenuID     int64             `json:"menu_id,omitempty"`
	NewTab     bool              `json:"new_tab,omitempty"`
	// Description is a short text per language (shown by styles such as the mega menu)
	Description map[string]string `json:"description,omitempty"`
	Children    []Item            `json:"children,omitempty"`
	// resolved for display (GET /menus without all=1)
	Href    string `json:"href,omitempty"`
	Submenu bool   `json:"submenu,omitempty"`
}

// Menu is a menu as the API shows it: its element (id, category, title as
// name) and its body. Menus with an empty location are not placed anywhere
// by default; they are used as submenus of other menus.
type Menu struct {
	ID int64 `json:"id"`
	// CategoryID is the category of the element (default: the category Website, 0)
	CategoryID int64  `json:"category_id"`
	Name       string `json:"name"`
	Location   string `json:"location"`
	// Style of horizontal menus: "" (dropdowns) or a style of a plugin (e.g. "mega")
	Style     string    `json:"style"`
	Position  int       `json:"position"`
	Items     []Item    `json:"items"`
	UpdatedAt time.Time `json:"updated_at"`
}

// MaxDepth is the deepest level shown (submenus included).
const MaxDepth = 6

var locRe = regexp.MustCompile(`^([a-z][a-z0-9_-]{0,40})?$`)

var styleRe = regexp.MustCompile(`^([a-z][a-z0-9_-]{0,20})?$`)

func hasLabel(l map[string]string) bool {
	for _, v := range l {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// normalize infers the type of older items and checks the target fields.
func normalize(items []Item, depth int) error {
	if depth > 4 {
		return apperr.BadRequest("menus can be nested at most 4 levels (use a submenu for deeper menus)")
	}
	for i := range items {
		it := &items[i]
		if it.Type == "" {
			switch {
			case it.CategoryID != 0:
				it.Type = "category"
			case it.ElementID != 0:
				it.Type = "element"
			case it.MenuID != 0:
				it.Type = "menu"
			case it.URL != "":
				it.Type = "url"
			default:
				it.Type = "heading"
			}
		}
		it.Href, it.Submenu = "", false
		n := i + 1
		for l, d := range it.Description {
			if d = strings.TrimSpace(d); d == "" {
				delete(it.Description, l)
			} else if utf8.RuneCountInString(d) > 300 {
				return apperr.BadRequest("item %d: description too long (max. 300 characters)", n)
			} else {
				it.Description[l] = d
			}
		}
		switch it.Type {
		case "url":
			u, err := url.Parse(it.URL)
			if it.URL == "" || err != nil || !(u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "mailto" || (u.Scheme == "" && strings.HasPrefix(it.URL, "/") && !strings.HasPrefix(it.URL, "//"))) {
				return apperr.BadRequest("item %d: invalid menu URL %q (allowed: http, https, mailto or /path)", n, it.URL)
			}
			it.CategoryID, it.ElementID, it.MenuID = 0, 0, 0
		case "category":
			if it.CategoryID <= 0 {
				return apperr.BadRequest("item %d: choose a category", n)
			}
			it.URL, it.ElementID, it.MenuID = "", 0, 0
		case "element":
			if it.ElementID <= 0 {
				return apperr.BadRequest("item %d: choose an element", n)
			}
			it.URL, it.CategoryID, it.MenuID = "", 0, 0
		case "menu":
			if it.MenuID <= 0 {
				return apperr.BadRequest("item %d: choose a menu", n)
			}
			it.URL, it.CategoryID, it.ElementID = "", 0, 0
		case "heading":
			it.URL, it.CategoryID, it.ElementID, it.MenuID = "", 0, 0, 0
		default:
			return apperr.BadRequest("item %d: unknown type %q (url, category, element, menu, heading)", n, it.Type)
		}
		if (it.Type == "url" || it.Type == "heading") && !hasLabel(it.Label) {
			return apperr.BadRequest("item %d: a label is required", n)
		}
		if it.Label == nil {
			it.Label = map[string]string{}
		}
		if err := normalize(it.Children, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func menuRefs(items []Item, out map[int64]bool) {
	for _, it := range items {
		if it.Type == "menu" || (it.Type == "" && it.MenuID != 0) {
			out[it.MenuID] = true
		}
		menuRefs(it.Children, out)
	}
}

// checkSubmenus verifies that referenced menus exist and that no cycle
// arises (a menu that contains itself). It looks at every menu, also those
// the caller may not view: it only answers whether the items are valid.
func (p *Plugin) checkSubmenus(ctx context.Context, id int64, items []Item) error {
	refs := map[int64]bool{}
	menuRefs(items, refs)
	if len(refs) == 0 {
		return nil
	}
	all, err := p.list(ctx, p.host.DB, false)
	if err != nil {
		return err
	}
	graph := map[int64]map[int64]bool{}
	for _, m := range all {
		r := map[int64]bool{}
		menuRefs(m.Items, r)
		graph[m.ID] = r
	}
	graph[id] = refs
	for r := range refs {
		if _, ok := graph[r]; !ok {
			return apperr.BadRequest("menu %d does not exist", r)
		}
	}
	// depth-first search from the saved menu
	var visit func(n int64, path map[int64]bool) bool
	visit = func(n int64, path map[int64]bool) bool {
		for c := range graph[n] {
			if c == id || path[c] {
				return true
			}
			path[c] = true
			if visit(c, path) {
				return true
			}
			delete(path, c)
		}
		return false
	}
	if id == 0 {
		id = -1 // a new menu cannot be referenced yet
	}
	if visit(id, map[int64]bool{}) {
		return apperr.BadRequest("a menu cannot contain itself (directly or through submenus)")
	}
	return nil
}

// resolver turns stored items into what the caller may see.
type resolver struct {
	ctx      context.Context
	acl      *acl.Service
	menus    map[int64]Menu
	cats     map[int64]map[string]string
	short    map[string]string // "c12" / "e5" -> short URL
	elements map[int64]struct {
		cat    int64
		titles map[string]string
	}
}

func collect(items []Item, cats, els map[int64]bool) {
	for _, it := range items {
		if it.CategoryID != 0 {
			cats[it.CategoryID] = true
		}
		if it.ElementID != 0 {
			els[it.ElementID] = true
		}
		collect(it.Children, cats, els)
	}
}

func newResolver(ctx context.Context, hs *coreplugin.Host, all []Menu) (*resolver, error) {
	r := &resolver{ctx: ctx, acl: hs.ACL, menus: map[int64]Menu{}, cats: map[int64]map[string]string{}, short: map[string]string{}, elements: map[int64]struct {
		cat    int64
		titles map[string]string
	}{}}
	cats, els := map[int64]bool{}, map[int64]bool{}
	for _, m := range all {
		r.menus[m.ID] = m
		collect(m.Items, cats, els)
	}
	ids := func(m map[int64]bool) []int64 {
		out := make([]int64, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		return out
	}
	if len(els) > 0 {
		// acl: checked when resolving (CanElement)
		rows, err := hs.DB.Query(ctx, `SELECT id, category_id, titles, COALESCE(short_url, '') FROM elements WHERE id = ANY($1) AND deleted_at IS NULL`, ids(els))
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, cat int64
			var t map[string]string
			var short string
			if err := rows.Scan(&id, &cat, &t, &short); err != nil {
				rows.Close()
				return nil, err
			}
			r.elements[id] = struct {
				cat    int64
				titles map[string]string
			}{cat, t}
			if short != "" {
				r.short[fmt.Sprintf("e%d", id)] = short
			}
		}
		rows.Close()
	}
	if len(cats) > 0 {
		rows, err := hs.DB.Query(ctx, `SELECT id, titles, COALESCE(short_url, '') FROM categories WHERE id = ANY($1) AND deleted_at IS NULL`, ids(cats))
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			var t map[string]string
			var short string
			if err := rows.Scan(&id, &t, &short); err != nil {
				rows.Close()
				return nil, err
			}
			r.cats[id] = t
			if short != "" {
				r.short[fmt.Sprintf("c%d", id)] = short
			}
		}
		rows.Close()
	}
	return r, nil
}

// href is the short URL of a target or /c/ID, /e/ID.
func (r *resolver) href(kind string, id int64) string {
	if s := r.short[fmt.Sprintf("%s%d", kind, id)]; s != "" {
		return "/" + s
	}
	return fmt.Sprintf("/%s/%d", kind, id)
}

func (r *resolver) can(cat int64) bool {
	return r.acl.Can(r.ctx, identity.From(r.ctx), cat, acl.View)
}

// resolve filters items by permission, fills href and missing labels and
// expands submenus (visited prevents loops, depth limits the size).
func (r *resolver) resolve(items []Item, depth int, visited map[int64]bool) []Item {
	out := []Item{}
	if depth > MaxDepth {
		return out
	}
	for _, it := range items {
		var title map[string]string
		children := r.resolve(it.Children, depth+1, visited)
		switch {
		case it.Type == "category" || (it.Type == "" && it.CategoryID != 0):
			t, ok := r.cats[it.CategoryID]
			if !ok || !r.can(it.CategoryID) {
				continue
			}
			it.Href, title = r.href("c", it.CategoryID), t
		case it.Type == "element" || (it.Type == "" && it.ElementID != 0):
			e, ok := r.elements[it.ElementID]
			if !ok || !r.acl.CanElement(r.ctx, identity.From(r.ctx), it.ElementID, e.cat, acl.View) {
				continue
			}
			it.Href, title = r.href("e", it.ElementID), e.titles
		case it.Type == "menu" || (it.Type == "" && it.MenuID != 0):
			m, ok := r.menus[it.MenuID]
			if !ok || visited[it.MenuID] {
				continue
			}
			visited[it.MenuID] = true
			sub := r.resolve(m.Items, depth+1, visited)
			delete(visited, it.MenuID)
			children = append(sub, children...)
			if len(children) == 0 {
				continue
			}
			it.Submenu = true
			title = map[string]string{"*": m.Name}
		case it.URL != "":
			it.Href = it.URL
		default: // heading
			if len(children) == 0 {
				continue
			}
		}
		if !hasLabel(it.Label) {
			if n, ok := title["*"]; ok {
				it.Label = map[string]string{"*": n}
			} else {
				it.Label = title
			}
		}
		it.Children = children
		if len(it.Children) == 0 {
			it.Children = nil
		}
		out = append(out, it)
	}
	return out
}

// Setup registers the element type, the instance kind and the API.
func (p *Plugin) Setup(hs *coreplugin.Host) error {
	p.host = hs
	hs.RegisterElementType(&Type{p: p})
	// a deleted menu takes its placements with it
	content.RegisterElementBlock(TypeID + "/")
	// an empty menu for the wishes of templates (without items), in the
	// category Website
	hs.Content.RegisterInstanceKind(content.InstanceKind{ID: TypeID, Plugin: hs.Manifest.ID,
		Create: func(ctx context.Context, in content.InstanceRequest) (string, error) {
			m, err := p.create(ctx, Menu{CategoryID: content.SiteCategory, Name: in.Name, Location: in.Position, Items: []Item{}})
			if err != nil {
				return "", err
			}
			return strconv.FormatInt(m.ID, 10), nil
		},
		Exists: func(ctx context.Context, key string) bool {
			var ok bool
			// acl: internal – whether a menu created for a wish is still there (not in the trash)
			return hs.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM elements WHERE id::text=$1 AND type=$2 AND deleted_at IS NULL)`, key, TypeID).Scan(&ok) == nil && ok
		},
		// (Administration → Content lists menus as elements of their type,
		// with the permissions of elements: no list of instances)
	})
	// Public: the menus the caller may view with a location, resolved for
	// the caller: permissions of the targets applied, labels and links
	// filled, submenus expanded. all=1 (who edits menus): every menu the
	// caller may view as stored, including submenu-only menus.
	// action: core.menu.list
	hs.Handle("GET", "/menus", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		all, err := p.list(ctx, hs.DB, true)
		if err != nil {
			return nil, err
		}
		if r.URL.Query().Get("all") == "1" {
			if err := perm.Require(ctx, EditPerm); err != nil {
				return nil, err
			}
			return all, nil
		}
		res, err := newResolver(ctx, hs, all)
		if err != nil {
			return nil, err
		}
		loc := r.URL.Query().Get("location")
		out := []Menu{}
		for _, m := range all {
			if m.Location == "" || (loc != "" && m.Location != loc) {
				continue
			}
			m.Items = res.resolve(m.Items, 1, map[int64]bool{m.ID: true})
			out = append(out, m)
		}
		return out, nil
	})
	// action: core.menu.get
	hs.Handle("GET", "/menus/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := perm.Require(r.Context(), EditPerm); err != nil {
			return nil, err
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return p.get(r.Context(), id)
	})
	save := func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		if err := perm.Require(ctx, EditPerm); err != nil {
			return nil, err
		}
		var in Menu
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if r.PathValue("id") == "" {
			m, err := p.create(ctx, in)
			if err != nil {
				return nil, err
			}
			return h.Created{V: m}, nil
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return p.update(ctx, id, in)
	}
	// action: core.menu.create
	hs.Handle("POST", "/menus", save)
	// action: core.menu.update
	hs.Handle("PUT", "/menus/{id}", save)
	// DELETE moves the menu to the trash (restorable with its placements);
	// a menu used as a submenu of another one is not deleted.
	// action: core.menu.delete
	hs.Handle("DELETE", "/menus/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		if err := perm.Require(ctx, EditPerm); err != nil {
			return nil, err
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		if _, err := p.get(ctx, id); err != nil {
			return nil, err
		}
		if err := p.checkUnused(ctx, id); err != nil {
			return nil, err
		}
		if err := hs.Content.DeleteElement(ctx, id); err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})
	return nil
}

// checked validates a menu sent to the API (name, location, style, items,
// submenus); id is the menu changed (0 for a new one).
func (p *Plugin) checked(ctx context.Context, id int64, in *Menu) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || !locRe.MatchString(in.Location) {
		return apperr.BadRequest("a name and a valid location (e.g. header-nav, sidebar; empty for a submenu) are required")
	}
	if !styleRe.MatchString(in.Style) {
		return apperr.BadRequest("invalid style")
	}
	if in.Items == nil {
		in.Items = []Item{}
	}
	if err := normalize(in.Items, 1); err != nil {
		return err
	}
	return p.checkSubmenus(ctx, id, in.Items)
}

// create makes a menu an element of its category (default: the category
// Website, which gets the rule that everybody may view it; see guestView).
// The permissions to create in the category and EditPerm are checked by
// the content service and the element type.
func (p *Plugin) create(ctx context.Context, in Menu) (*Menu, error) {
	if err := p.checked(ctx, 0, &in); err != nil {
		return nil, err
	}
	lang := p.host.Config.Get().I18n.DefaultLanguage
	el, err := p.host.Content.CreateElement(ctx, content.ElementInput{CategoryID: in.CategoryID, Type: TypeID, Lang: lang, Title: in.Name, Body: menuBody(in)})
	if err != nil {
		return nil, err
	}
	if in.CategoryID == content.SiteCategory {
		if _, err := p.host.Content.AddElementRule(ctx, el.ID, guestView); err != nil {
			// without its rule nobody but the administration would see it:
			// not a menu that half exists
			_ = p.host.Content.DeleteElement(ctx, el.ID)
			return nil, err
		}
	}
	return p.get(ctx, el.ID)
}

// update saves a new version of a menu (in its language, see Type).
func (p *Plugin) update(ctx context.Context, id int64, in Menu) (*Menu, error) {
	cur, err := p.host.Content.GetElement(ctx, id, "", false)
	if err != nil {
		return nil, err
	}
	if cur.Type != TypeID {
		return nil, apperr.NotFound("menu")
	}
	if err := p.checked(ctx, id, &in); err != nil {
		return nil, err
	}
	if _, err := p.host.Content.SaveElement(ctx, id, content.SaveInput{Lang: cur.OriginalLang, Title: in.Name, Body: menuBody(in)}); err != nil {
		return nil, err
	}
	return p.get(ctx, id)
}

// get returns a menu the caller may view, as stored. The body comes from
// the list of menus the caller may view: the element API gives the body
// only to its editors (an empty body would be a wrong, empty menu).
func (p *Plugin) get(ctx context.Context, id int64) (*Menu, error) {
	el, err := p.host.Content.GetElement(ctx, id, "", false)
	if err != nil {
		return nil, err
	}
	if el.Type != TypeID {
		return nil, apperr.NotFound("menu")
	}
	all, err := p.list(ctx, p.host.DB, true)
	if err != nil {
		return nil, err
	}
	for _, m := range all {
		if m.ID == id {
			_ = normalize(m.Items, 1) // fills the type of older items
			return &m, nil
		}
	}
	return nil, apperr.NotFound("menu")
}

// checkUnused refuses to delete a menu that another menu uses as a
// submenu; it names the menus the caller may view, the others are counted.
func (p *Plugin) checkUnused(ctx context.Context, id int64) error {
	all, err := p.list(ctx, p.host.DB, false)
	if err != nil {
		return err
	}
	mine, err := p.list(ctx, p.host.DB, true)
	if err != nil {
		return err
	}
	visible := map[int64]bool{}
	for _, m := range mine {
		visible[m.ID] = true
	}
	var names []string
	hidden := 0
	for _, m := range all {
		refs := map[int64]bool{}
		menuRefs(m.Items, refs)
		if m.ID == id || !refs[id] {
			continue
		}
		if visible[m.ID] {
			names = append(names, m.Name)
		} else {
			hidden++
		}
	}
	if hidden > 0 {
		names = append(names, fmt.Sprintf("%d more", hidden))
	}
	if len(names) > 0 {
		return apperr.Conflict("the menu is used as a submenu in: %s", strings.Join(names, ", "))
	}
	return nil
}
