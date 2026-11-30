package server_test

import (
	"fmt"
	"strings"
	"testing"
)

// TestTemplateWishes covers "Create default blocks": the wishes of a
// template (theme.cms: the search, an empty menu, an empty content block)
// with their state, created and placed on the level site of the template,
// a content block only with a category (and not as the page of that
// category), nothing overwritten, nothing created twice, a deleted
// instance created again, the warning for a plugin switched off, and the
// permission to arrange the website.
func TestTemplateWishes(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	type wish struct {
		ID            string `json:"id"`
		Block         string `json:"block"`
		Instance      string `json:"instance"`
		Position      string `json:"position"`
		Plugin        string `json:"plugin"`
		State         string `json:"state"`
		NeedsCategory bool   `json:"needs_category"`
		Placed        string `json:"placed"`
	}
	states := func() map[string]wish {
		t.Helper()
		var ws []wish
		admin.must("GET", "/api/v1/admin/templates/wishes?template=theme.cms", nil, &ws, 200)
		out := map[string]wish{}
		for _, w := range ws {
			k := w.Block
			if w.Instance != "" {
				k = w.ID
			}
			out[k] = w
		}
		return out
	}
	type applied struct {
		Created []string `json:"created"`
		Placed  []string `json:"placed"`
		Skipped []wish   `json:"skipped"`
	}
	apply := func(category int64) applied {
		t.Helper()
		var a applied
		admin.must("POST", "/api/v1/admin/templates/wishes", map[string]any{"template": "theme.cms", "category_id": category}, &a, 200)
		return a
	}
	site := func() map[string]string {
		t.Helper()
		var lv struct {
			Placements []struct {
				Block    string `json:"block"`
				Position string `json:"position"`
			} `json:"placements"`
		}
		admin.must("GET", "/api/v1/placements/site?template=theme.cms", nil, &lv, 200)
		out := map[string]string{}
		for _, p := range lv.Placements {
			out[p.Block] = p.Position
		}
		return out
	}

	w := states()
	if len(w) != 3 || w["core.search"].State != "todo" || w["footer-links"].State != "todo" || w["footer-links"].Plugin != "core.menu" ||
		!w["footer-text"].NeedsCategory || w["footer-text"].Position != "footer-1" {
		t.Fatalf("wishes: %+v", w)
	}
	// a placement of the site for this template stays as it is
	admin.must("PUT", "/api/v1/placements/site?template=theme.cms", map[string]any{"placements": []map[string]any{{"block": "core.lang", "position": "footer", "sort": 1}}}, nil, 200)

	// without a category: the content block is left out
	a := apply(0)
	if len(a.Created) != 1 || !strings.HasPrefix(a.Created[0], "core.menu/") || len(a.Placed) != 2 || len(a.Skipped) != 1 || a.Skipped[0].ID != "footer-text" {
		t.Fatalf("first run: %+v", a)
	}
	menu := a.Created[0]
	if p := site(); p["core.lang"] != "footer" || p["core.search"] != "header-tools" || p[menu] != "footer-2" {
		t.Fatalf("placements after the first run: %v", p)
	}
	if w := states(); w["core.search"].State != "done" || w["footer-links"].State != "done" || w["footer-links"].Placed != menu || w["footer-text"].State != "todo" {
		t.Fatalf("states after the first run: %+v", w)
	}

	// with a category: the content block, not the page of its category
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Site parts"}}, &c, 201)
	a = apply(c.ID)
	if len(a.Created) != 1 || !strings.HasPrefix(a.Created[0], "core.blocks/") || len(a.Placed) != 1 {
		t.Fatalf("second run: %+v", a)
	}
	var cv struct {
		Category struct {
			DefaultElementID *int64 `json:"default_element_id"`
		} `json:"category"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/categories/%d", c.ID), nil, &cv, 200)
	if cv.Category.DefaultElementID != nil {
		t.Fatal("the content block became the page of its category")
	}
	// nothing twice
	if a = apply(c.ID); len(a.Created) != 0 || len(a.Placed) != 0 {
		t.Fatalf("third run created or placed again: %+v", a)
	}
	if p := site(); len(p) != 4 {
		t.Fatalf("placements: %v", p)
	}

	// its placement removed, the menu still there: placed again, not made again
	var lv struct {
		Placements []map[string]any `json:"placements"`
	}
	admin.must("GET", "/api/v1/placements/site?template=theme.cms", nil, &lv, 200)
	keep := []map[string]any{}
	for _, p := range lv.Placements {
		if p["block"] != menu {
			keep = append(keep, p)
		}
	}
	admin.must("PUT", "/api/v1/placements/site?template=theme.cms", map[string]any{"placements": keep}, nil, 200)
	if a = apply(c.ID); len(a.Created) != 0 || len(a.Placed) != 1 || a.Placed[0] != menu {
		t.Fatalf("placed again: %+v", a)
	}

	// the menu deleted: the wish is open again and a new menu is made
	admin.must("DELETE", "/api/v1/x/core.menu/menus/"+strings.TrimPrefix(menu, "core.menu/"), nil, nil, 204)
	if w := states(); w["footer-links"].State != "todo" {
		t.Fatalf("deleted menu: %+v", w["footer-links"])
	}
	if a = apply(c.ID); len(a.Created) != 1 || a.Created[0] == menu {
		t.Fatalf("menu made again: %+v", a)
	}

	// a plugin switched off: a warning, nothing created
	// (the mega menu extends the menus: off first)
	admin.must("POST", "/api/v1/admin/plugins/core.megamenu/disable", nil, nil, 204)
	admin.must("POST", "/api/v1/admin/plugins/core.menu/disable", nil, nil, 204)
	if w := states(); w["footer-links"].State != "plugin_off" {
		t.Fatalf("plugin off: %+v", w["footer-links"])
	}
	if a = apply(c.ID); len(a.Created) != 0 || len(a.Skipped) != 1 || a.Skipped[0].State != "plugin_off" {
		t.Fatalf("with the plugin off: %+v", a)
	}
	admin.must("POST", "/api/v1/admin/plugins/core.menu/enable", nil, nil, 204)
	admin.must("POST", "/api/v1/admin/plugins/core.megamenu/enable", nil, nil, 204)

	// only who may arrange the website
	var u idResp
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "tia", "password": "Tia-Passw0rd!xy"}, &u, 201)
	tia := e.client()
	tia.login("tia", "Tia-Passw0rd!xy")
	if code := tia.do("POST", "/api/v1/admin/templates/wishes", map[string]any{"template": "theme.cms"}, nil); code != 403 {
		t.Fatalf("without the permission: %d", code)
	}
	if code := admin.do("GET", "/api/v1/admin/templates/wishes?template=theme.nothing", nil, nil); code != 404 {
		t.Fatalf("unknown template: %d", code)
	}

	// a template of data wishes for blocks in its design (checked there)
	var tpl struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	admin.must("POST", "/api/v1/x/core.template/templates", map[string]any{"names": map[string]string{"en": "Wishing"}, "copy_of": "core.template/example-wiki"}, &tpl, 201)
	var none []wish
	admin.must("GET", "/api/v1/admin/templates/wishes?template="+tpl.ID, nil, &none, 200)
	if len(none) != 0 {
		t.Fatalf("a copy wishes for: %+v", none)
	}
	var cur struct {
		Template struct {
			Version int            `json:"version"`
			Design  map[string]any `json:"design"`
		} `json:"template"`
	}
	admin.must("GET", "/api/v1/x/core.template/templates/"+tpl.Key, nil, &cur, 200)
	cur.Template.Design["wishes"] = []map[string]any{{"block": "core.search", "position": "nowhere-here"}}
	if code := admin.do("PUT", "/api/v1/x/core.template/templates/"+tpl.Key, map[string]any{"version": cur.Template.Version, "design": cur.Template.Design}, nil); code != 400 {
		t.Fatalf("a wish at a position the design does not have: %d", code)
	}
	cur.Template.Design["wishes"] = []map[string]any{{"id": "side-menu", "instance": "core.menu", "names": map[string]string{"en": "Side"}, "position": "sidebar"}}
	admin.must("PUT", "/api/v1/x/core.template/templates/"+tpl.Key, map[string]any{"version": cur.Template.Version, "design": cur.Template.Design}, nil, 200)
	var dw []wish
	admin.must("GET", "/api/v1/admin/templates/wishes?template="+tpl.ID, nil, &dw, 200)
	if len(dw) != 1 || dw[0].ID != "side-menu" || dw[0].State != "todo" {
		t.Fatalf("wishes of a template of data: %+v", dw)
	}
	var da applied
	admin.must("POST", "/api/v1/admin/templates/wishes", map[string]any{"template": tpl.ID}, &da, 200)
	if len(da.Created) != 1 || len(da.Placed) != 1 {
		t.Fatalf("a template of data: %+v", da)
	}
}
