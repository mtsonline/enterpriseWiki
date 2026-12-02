package server_test

import (
	"fmt"
	"testing"
)

func TestMultilevelMenus(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	guest := e.client()
	var pub, intranet, hidden cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Public", "de": "Öffentlich"}}, &pub, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Intranet"}}, &intranet, 201)
	// top-level categories are visible to everybody, their children are not
	admin.must("POST", "/api/v1/categories", map[string]any{"parent_id": intranet.ID, "titles": map[string]string{"en": "Internal"}}, &hidden, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", pub.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	var page, secret elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": pub.ID, "type": "core.html", "title": "Contact", "body": htmlBody("<p>x</p>")}, &page, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": hidden.ID, "type": "core.html", "title": "Salaries"}, &secret, 201)

	var sub, main struct {
		ID int64 `json:"id"`
	}
	// a submenu without a position
	admin.must("POST", "/api/v1/x/core.menu/menus", map[string]any{"name": "Service", "location": "", "items": []map[string]any{
		{"type": "element", "element_id": page.ID},
		{"type": "element", "element_id": secret.ID},
		{"type": "url", "label": map[string]string{"en": "Status"}, "url": "https://status.example.com", "new_tab": true},
	}}, &sub, 201)
	admin.must("POST", "/api/v1/x/core.menu/menus", map[string]any{"name": "Main", "location": "header-nav", "items": []map[string]any{
		{"type": "category", "category_id": pub.ID, "children": []map[string]any{{"type": "element", "element_id": page.ID, "label": map[string]string{"en": "Write to us"}}}},
		{"type": "menu", "menu_id": sub.ID, "label": map[string]string{"en": "Service"}},
		{"type": "heading", "label": map[string]string{"en": "Internal"}, "children": []map[string]any{{"type": "category", "category_id": hidden.ID}}},
		{"label": map[string]string{"en": "Legacy"}, "url": "/search"}, // item without type (older menus)
	}}, &main, 201)

	var ms []struct {
		Name  string     `json:"name"`
		Items []menuItem `json:"items"`
	}
	guest.must("GET", "/api/v1/x/core.menu/menus", nil, &ms, 200)
	if len(ms) != 1 || ms[0].Name != "Main" {
		t.Fatalf("submenu-only menus must not be placed: %+v", ms)
	}
	items := ms[0].Items
	// category with title fallback + own children; submenu expanded and filtered; empty heading dropped
	if len(items) != 3 || items[0].Href != fmt.Sprintf("/c/%d", pub.ID) || items[0].Label["en"] != "Public" || items[0].Label["de"] != "Öffentlich" ||
		len(items[0].Children) != 1 || items[0].Children[0].Href != fmt.Sprintf("/e/%d", page.ID) {
		t.Fatalf("resolved items: %+v", items)
	}
	if !items[1].Submenu || len(items[1].Children) != 2 || items[1].Children[0].Label["en"] != "Contact" || items[1].Children[1].Href != "https://status.example.com" {
		t.Fatalf("submenu: %+v", items[1])
	}
	if items[2].Type != "url" || items[2].Href != "/search" {
		t.Fatalf("legacy item: %+v", items[2])
	}
	// admins see the heading with the hidden category
	ms = nil
	admin.must("GET", "/api/v1/x/core.menu/menus?location=header-nav", nil, &ms, 200)
	if len(ms[0].Items) != 4 || len(ms[0].Items[2].Children) != 1 {
		t.Fatalf("admin view: %+v", ms[0].Items)
	}
	// cycles, unknown menus and missing targets are refused
	if got := admin.do("PUT", fmt.Sprintf("/api/v1/x/core.menu/menus/%d", sub.ID), map[string]any{"name": "Service", "location": "", "items": []map[string]any{{"type": "menu", "menu_id": main.ID}}}, nil); got != 400 {
		t.Fatalf("cycle accepted: %d", got)
	}
	if got := admin.do("POST", "/api/v1/x/core.menu/menus", map[string]any{"name": "X", "location": "sidebar", "items": []map[string]any{{"type": "menu", "menu_id": 9999}}}, nil); got != 400 {
		t.Fatalf("unknown submenu accepted: %d", got)
	}
	if got := admin.do("POST", "/api/v1/x/core.menu/menus", map[string]any{"name": "X", "location": "sidebar", "items": []map[string]any{{"type": "url"}}}, nil); got != 400 {
		t.Fatalf("url item without url accepted: %d", got)
	}
	// a submenu in use cannot be deleted
	if got := admin.do("DELETE", fmt.Sprintf("/api/v1/x/core.menu/menus/%d", sub.ID), nil, nil); got != 409 {
		t.Fatalf("delete used submenu: %d", got)
	}
	var one struct {
		Items []menuItem `json:"items"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/x/core.menu/menus/%d", main.ID), nil, &one, 200)
	if one.Items[3].Type != "url" {
		t.Fatalf("stored types: %+v", one.Items)
	}
	// deleted targets disappear
	admin.must("DELETE", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, nil, 204)
	ms = nil
	guest.must("GET", "/api/v1/x/core.menu/menus", nil, &ms, 200)
	if len(ms[0].Items[0].Children) != 0 || len(ms[0].Items[1].Children) != 1 {
		t.Fatalf("deleted element still in menu: %+v", ms[0].Items)
	}
}

type menuItem struct {
	Label    map[string]string `json:"label"`
	Type     string            `json:"type"`
	Href     string            `json:"href"`
	Submenu  bool              `json:"submenu"`
	Children []menuItem        `json:"children"`
}

// TestMenuElements: menus are elements of the type core.menu (decision of
// the project owner, 01.12.2026). A new menu lies in the category Website
// with the rule that everybody may view it; changing it needs the
// permission core.menu.edit and the permissions of the element; it has
// versions and one language; deleting puts it into the trash with its
// placements, restoring brings both back; a menu of a closed category is
// shown only to who may view it.
func TestMenuElements(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	guest := e.client()
	type menu struct {
		ID         int64  `json:"id"`
		CategoryID int64  `json:"category_id"`
		Name       string `json:"name"`
		Location   string `json:"location"`
	}
	var m menu
	admin.must("POST", "/api/v1/x/core.menu/menus", map[string]any{"name": "Main", "location": "header-nav", "items": []map[string]any{
		{"type": "url", "label": map[string]string{"en": "Home"}, "url": "/"}}}, &m, 201)
	if m.CategoryID != 0 {
		t.Fatalf("a new menu lies in the category Website: %+v", m)
	}
	var el struct {
		Type string `json:"type"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", m.ID), nil, &el, 200)
	if el.Type != "core.menu" {
		t.Fatalf("the menu is no element of its type: %+v", el)
	}
	var shown []menu
	guest.must("GET", "/api/v1/x/core.menu/menus", nil, &shown, 200)
	if len(shown) != 1 || shown[0].ID != m.ID {
		t.Fatalf("everybody sees a menu of the category Website: %+v", shown)
	}
	// no readable address: a page of the Website keeps the name at the root
	var page struct {
		ID  int64  `json:"id"`
		URL string `json:"url"`
	}
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": 0, "type": "core.html", "title": "Main", "body": htmlBody("<p>x</p>")}, &page, 201)
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, &page, 200)
	if page.URL != "/main" {
		t.Fatalf("a menu takes the name of a page at the root: %q", page.URL)
	}
	// never listed, never in the search
	var found struct {
		Elements []struct {
			ElementID int64 `json:"element_id"`
		} `json:"elements"`
	}
	admin.must("GET", "/api/v1/search?q=Main", nil, &found, 200)
	for _, x := range found.Elements {
		if x.ElementID == m.ID {
			t.Fatalf("a menu in the search: %+v", found)
		}
	}

	// versions: a change is a new revision; the old one can be restored
	admin.must("PUT", fmt.Sprintf("/api/v1/x/core.menu/menus/%d", m.ID), map[string]any{"name": "Main", "location": "sidebar", "items": []any{}}, &m, 200)
	var revs []struct {
		Rev int `json:"rev"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d/revisions", m.ID), nil, &revs, 200)
	if len(revs) != 2 {
		t.Fatalf("revisions of the menu: %+v", revs)
	}
	admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/restore", m.ID), map[string]any{"lang": "en", "rev": 1}, nil, 200)
	admin.must("GET", fmt.Sprintf("/api/v1/x/core.menu/menus/%d", m.ID), nil, &m, 200)
	if m.Location != "header-nav" {
		t.Fatalf("the restored menu: %+v", m)
	}
	// one language: the labels carry the languages
	if c := admin.do("PUT", fmt.Sprintf("/api/v1/elements/%d", m.ID), map[string]any{"lang": "de", "title": "Haupt",
		"body": map[string]any{"location": "", "style": "", "position": 0, "items": []any{}}}, nil); c != 400 {
		t.Fatalf("a translation of a menu: %d", c)
	}
	// a broken body is refused through the element API as well
	if c := admin.do("PUT", fmt.Sprintf("/api/v1/elements/%d", m.ID), map[string]any{"lang": "en", "title": "Main",
		"body": map[string]any{"location": "<x>", "items": []any{}}}, nil); c != 400 {
		t.Fatalf("an invalid menu body: %d", c)
	}

	// mo may edit menus (the permission) but not this menu (its rules)
	var role, mo, ed struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Menus", "permissions": []string{"core.menu.edit"}}, &role, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "mo", "password": "Mo-Passw0rd!xyz", "roles": []int64{role.ID}}, &mo, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "ed", "password": "Ed-Passw0rd!xyz"}, &ed, 201)
	moC, edC := e.client(), e.client()
	moC.login("mo", "Mo-Passw0rd!xyz")
	edC.login("ed", "Ed-Passw0rd!xyz")
	// mo reads the menu as stored although only its editors get the body of the element
	var stored struct {
		Items []menuItem `json:"items"`
	}
	moC.must("GET", fmt.Sprintf("/api/v1/x/core.menu/menus/%d", m.ID), nil, &stored, 200)
	if len(stored.Items) != 1 {
		t.Fatalf("mo reads the menu without its items: %+v", stored)
	}
	change := map[string]any{"name": "Changed", "location": "header-nav", "items": []any{}}
	if c := moC.do("PUT", fmt.Sprintf("/api/v1/x/core.menu/menus/%d", m.ID), change, nil); c != 403 {
		t.Fatalf("mo changes a menu without the permission of its element: %d", c)
	}
	// (the category Website is closed to mo: refused without telling it apart)
	if c := moC.do("POST", "/api/v1/x/core.menu/menus", change, nil); c != 403 && c != 404 {
		t.Fatalf("mo creates a menu in the category Website without its permission: %d", c)
	}
	// ed may edit the element (its rule) but has not the permission core.menu.edit
	for _, id := range []int64{mo.ID, ed.ID} {
		admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl", m.ID), map[string]any{"subject_type": "user", "subject_id": id, "permissions": 1 | 2}, nil, 201)
	}
	moC.must("PUT", fmt.Sprintf("/api/v1/x/core.menu/menus/%d", m.ID), change, nil, 200)
	if c := edC.do("PUT", fmt.Sprintf("/api/v1/elements/%d", m.ID), map[string]any{"lang": "en", "title": "Mine",
		"body": map[string]any{"location": "header-nav", "style": "", "position": 0, "items": []any{}}}, nil); c != 403 {
		t.Fatalf("ed changes a menu through the element API without core.menu.edit: %d", c)
	}
	if c := edC.do("DELETE", fmt.Sprintf("/api/v1/elements/%d", m.ID), nil, nil); c != 403 {
		t.Fatalf("ed deletes a menu without core.menu.edit: %d", c)
	}

	// a menu of a closed category: only who may view it sees it
	var closed cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Board"}}, &closed, 201)
	var bm menu
	admin.must("POST", "/api/v1/x/core.menu/menus", map[string]any{"name": "Board menu", "category_id": closed.ID, "location": "sidebar", "items": []map[string]any{
		{"type": "url", "label": map[string]string{"en": "Minutes"}, "url": "/minutes"}}}, &bm, 201)
	shown = nil
	guest.must("GET", "/api/v1/x/core.menu/menus", nil, &shown, 200)
	for _, x := range shown {
		if x.ID == bm.ID {
			t.Fatalf("a guest sees the menu of a closed category: %+v", shown)
		}
	}
	if c := moC.do("GET", fmt.Sprintf("/api/v1/x/core.menu/menus/%d", bm.ID), nil, nil); c != 403 && c != 404 {
		t.Fatalf("mo reads the menu of a closed category: %d", c)
	}

	// the trash: placements stay with the menu and come back with it
	admin.must("PUT", "/api/v1/placements/site?template=theme.wiki", map[string]any{"placements": []map[string]any{
		{"block": fmt.Sprintf("core.menu/%d", m.ID), "position": "footer", "sort": 1}}}, nil, 200)
	admin.must("DELETE", fmt.Sprintf("/api/v1/x/core.menu/menus/%d", m.ID), nil, nil, 204)
	shown = nil
	guest.must("GET", "/api/v1/x/core.menu/menus", nil, &shown, 200)
	if len(shown) != 0 {
		t.Fatalf("a menu in the trash is shown: %+v", shown)
	}
	admin.must("POST", fmt.Sprintf("/api/v1/trash/element/%d/restore", m.ID), nil, nil, 204)
	var n int
	if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM placements WHERE block=$1`, fmt.Sprintf("core.menu/%d", m.ID)).Scan(&n); err != nil || n != 1 {
		t.Fatalf("placements of a restored menu: %d %v", n, err)
	}
	guest.must("GET", "/api/v1/x/core.menu/menus", nil, &shown, 200)
	if len(shown) != 1 {
		t.Fatalf("the restored menu: %+v", shown)
	}
}
