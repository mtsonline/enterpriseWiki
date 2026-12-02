package server_test

import (
	"fmt"
	"strings"
	"testing"
)

// TestInventory: Administration → Content lists every type in use once;
// the uses of a type are its elements, its instances and every placement
// of it, each with name and place. Everybody sees only what they may see in
// the wiki, the others are only counted; the filter by template keeps the
// uses without a template.
func TestInventory(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	type obj struct {
		ID int64 `json:"id"`
	}
	var open, secret obj
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Secret"}}, &secret, 201)
	page := func(cat int64, title string) int64 {
		var x obj
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": cat, "type": "core.html", "title": title, "body": htmlBody("<p>x</p>")}, &x, 201)
		return x.ID
	}
	welcome := page(open.ID, "Inv welcome")
	page(open.ID, "Inv second")
	page(secret.ID, "Inv minutes")
	// the search on the categories and in two templates
	for _, c := range []int64{open.ID, secret.ID} {
		admin.must("PUT", fmt.Sprintf("/api/v1/placements/category?target=%d&template=theme.wiki", c), map[string]any{"placements": []map[string]any{
			{"block": "core.search", "position": "header-tools", "sort": 3}}}, nil, 200)
	}
	admin.must("PUT", "/api/v1/placements/category?target="+fmt.Sprint(open.ID)+"&template=theme.cms", map[string]any{"placements": []map[string]any{
		{"block": "core.search", "position": "header-tools", "sort": 3}}}, nil, 200)
	// a menu of the secret category (an element there), placed on that category
	var menu obj
	admin.must("POST", "/api/v1/x/core.menu/menus", map[string]any{"name": "Inv menu", "category_id": secret.ID, "location": "sidebar", "items": []any{}}, &menu, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/placements/category?target=%d&template=theme.wiki", secret.ID), map[string]any{"placements": []map[string]any{
		{"block": "core.search", "position": "header-tools", "sort": 3}, {"block": fmt.Sprintf("core.menu/%d", menu.ID), "position": "sidebar", "sort": 4}}}, nil, 200)
	// and on the whole site, a level ria sees: the menu stays hidden from her
	// (she may not view its element)
	admin.must("PUT", "/api/v1/placements/site?template=theme.wiki", map[string]any{"placements": []map[string]any{
		{"block": fmt.Sprintf("core.menu/%d", menu.ID), "position": "sidebar", "sort": 4}}}, nil, 200)

	// the welcome page on the start page of Open: a use of core.html
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d/start-page/%d", open.ID, welcome), map[string]any{"shown": true}, nil, 200)

	// the admin's own dashboard: a personal placement, seen only by the admin
	var who struct {
		User obj `json:"user"`
	}
	admin.must("GET", "/api/v1/auth/me", nil, &who, 200)
	me := who.User
	admin.must("PUT", fmt.Sprintf("/api/v1/placements/user?target=%d", me.ID), map[string]any{"placements": []map[string]any{
		{"block": "core.search", "position": "dashboard-1", "sort": 1}}}, nil, 200)

	// ria may open the overview and view Open, not Secret; she may not edit menus
	var role obj
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Content overview", "permissions": []string{"core.elements.admin"}}, &role, 201)
	var u obj
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "ria", "password": "Ria-Passw0rd!xy", "roles": []int64{role.ID}}, &u, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": u.ID, "permissions": 1}, nil, 201)
	ria := e.client()
	ria.login("ria", "Ria-Passw0rd!xy")
	var bob obj
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "bob", "password": "Bob-Passw0rd!xy"}, &bob, 201)
	other := e.client()
	other.login("bob", "Bob-Passw0rd!xy")
	if c := other.do("GET", "/api/v1/admin/content", nil, nil); c != 403 {
		t.Fatalf("the overview without the permission: %d", c)
	}

	type typ struct {
		ID     string `json:"id"`
		Kind   string `json:"kind"`
		Uses   int    `json:"uses"`
		Hidden int    `json:"hidden"`
	}
	types := func(c *client) map[string]typ {
		t.Helper()
		var list []typ
		c.must("GET", "/api/v1/admin/content", nil, &list, 200)
		m := map[string]typ{}
		for _, x := range list {
			if _, dup := m[x.ID]; dup {
				t.Fatalf("type %s twice", x.ID)
			}
			m[x.ID] = x
		}
		return m
	}
	all, mine := types(admin), types(ria)
	if all["core.html"].Kind != "element" || all["core.search"].Kind != "block" || all["core.menu"].Kind != "element" {
		t.Fatalf("kinds: %+v", all)
	}
	// ria: the pages in Open and the placed welcome page; the minutes, the
	// search on Secret and the menu are counted only
	if h := mine["core.html"]; h.Uses != all["core.html"].Uses-1 || h.Hidden != all["core.html"].Hidden+1 {
		t.Fatalf("core.html for ria: %+v, all %+v", h, all["core.html"])
	}
	if s := mine["core.search"]; s.Uses != all["core.search"].Uses-2 || s.Hidden != 2 {
		t.Fatalf("core.search for ria: %+v, all %+v", s, all["core.search"])
	}
	if m := mine["core.menu"]; m.Uses != 0 || m.Hidden != all["core.menu"].Uses {
		t.Fatalf("core.menu for ria: %+v, all %+v", m, all["core.menu"])
	}
	if _, ok := all["core.category.element"]; ok {
		t.Fatal("a placed element is listed under its block, not under its type")
	}

	type use struct {
		Kind         string   `json:"kind"`
		Name         string   `json:"name"`
		ElementID    int64    `json:"element_id"`
		CategoryPath []string `json:"category_path"`
		Instance     string   `json:"instance"`
		Href         string   `json:"href"`
		Block        string   `json:"block"`
		Level        string   `json:"level"`
		Target       string   `json:"target"`
		Template     string   `json:"template"`
		Position     string   `json:"position"`
		TargetPath   []string `json:"target_path"`
	}
	type usePage struct {
		Kind   string `json:"kind"`
		Items  []use  `json:"items"`
		Total  int    `json:"total"`
		Hidden int    `json:"hidden"`
	}
	uses := func(c *client, typ, query string) usePage {
		t.Helper()
		var p usePage
		c.must("GET", "/api/v1/admin/content/"+typ+"?lang=en&limit=500&"+query, nil, &p, 200)
		return p
	}
	// core.html, searched: the welcome page as element and as placement on Open
	p := uses(ria, "core.html", "q=Inv")
	var got []string
	for _, x := range p.Items {
		got = append(got, fmt.Sprintf("%s:%s:%s:%s", x.Kind, x.Name, strings.Join(x.CategoryPath, "/"), strings.Join(x.TargetPath, "/")))
	}
	if want := "element:Inv second:Open:,element:Inv welcome:Open:,placement:Inv welcome:Open:Open"; strings.Join(got, ",") != want || p.Kind != "element" {
		t.Fatalf("core.html for ria: %s (%s), want %s", strings.Join(got, ","), p.Kind, want)
	}
	if strings.Contains(fmt.Sprint(uses(ria, "core.html", "").Items), "Inv minutes") || uses(ria, "core.html", "q=minutes").Total != 0 {
		t.Fatal("ria sees a page of Secret")
	}
	if uses(ria, "core.html", "").Hidden < 1 {
		t.Fatal("the page of Secret is not counted")
	}
	// core.search: the template filter (theme.cms only on Open), the others counted
	s := uses(ria, "core.search", "template=theme.cms")
	for _, x := range s.Items {
		if x.Template != "theme.cms" && x.Template != "" {
			t.Fatalf("a use of another template: %+v", x)
		}
	}
	if s.Total != 1 || s.Items[0].Level != "category" || strings.Join(s.Items[0].TargetPath, "/") != "Open" || s.Items[0].Position != "header-tools" {
		t.Fatalf("core.search in theme.cms for ria: %+v", s)
	}
	w := uses(ria, "core.search", "template=theme.wiki&sort=place")
	if w.Total < 1 || w.Hidden != 2 {
		t.Fatalf("core.search in theme.wiki for ria: total %d, hidden %d", w.Total, w.Hidden)
	}
	for _, x := range w.Items {
		if x.Target == fmt.Sprint(secret.ID) || x.Level == "user" {
			t.Fatalf("ria sees a placement on Secret: %+v", x)
		}
	}
	// the menu, an element of Secret: the admin sees it with its placements,
	// ria counts it only
	m := uses(admin, "core.menu", "template=theme.wiki")
	found := 0
	for _, x := range m.Items {
		if x.ElementID == menu.ID && x.Name == "Inv menu" && (x.Kind == "element" || x.Block == fmt.Sprintf("core.menu/%d", menu.ID)) {
			found++
		}
	}
	if found != 3 {
		t.Fatalf("the menu and its placement for the admin: %+v", m.Items)
	}
	if rm := uses(ria, "core.menu", ""); rm.Total != 0 || rm.Hidden != m.Total+m.Hidden || len(rm.Items) != 0 {
		t.Fatalf("the menu for ria: %+v (admin %d)", rm, m.Total)
	}
	// invalid type and sorting by every column
	if c := ria.do("GET", "/api/v1/admin/content/No%20Type", nil, nil); c != 400 {
		t.Fatalf("invalid type: %d", c)
	}
	for _, sort := range []string{"name", "place", "template", "position"} {
		uses(admin, "core.search", "sort="+sort)
	}
}
