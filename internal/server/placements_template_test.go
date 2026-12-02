package server_test

import (
	"fmt"
	"slices"
	"testing"
)

// TestPlacementsPerTemplate: placements belong to a template. Each template
// keeps its own; the page resolves those of its template; without a
// template the level edits the one that applies there (a category its own);
// the tiles of the own dashboard have no template; an unknown template is
// refused.
func TestPlacementsPerTemplate(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	type level struct {
		Template   string `json:"template"`
		Placements []struct {
			Block    string `json:"block"`
			Position string `json:"position"`
		} `json:"placements"`
	}
	get := func(lvl, target, tpl string) level {
		t.Helper()
		var out level
		admin.must("GET", fmt.Sprintf("/api/v1/placements/%s?target=%s&template=%s", lvl, target, tpl), nil, &out, 200)
		return out
	}
	put := func(lvl, target, tpl string, pls []map[string]any, want int) {
		t.Helper()
		if code := admin.do("PUT", fmt.Sprintf("/api/v1/placements/%s?target=%s&template=%s", lvl, target, tpl), map[string]any{"placements": pls}, nil); code != want {
			t.Fatalf("put %s %s %s: %d, want %d", lvl, target, tpl, code, want)
		}
	}
	put("site", "", "theme.wiki", []map[string]any{{"block": "core.search", "position": "footer"}}, 200)
	put("site", "", "theme.cms", []map[string]any{{"block": "core.search", "position": "cms-nav"}}, 200)
	// each template keeps its own
	if w := get("site", "", "theme.wiki"); w.Template != "theme.wiki" || len(w.Placements) != 1 || w.Placements[0].Position != "footer" {
		t.Fatalf("wiki: %+v", w)
	}
	if c := get("site", "", "theme.cms"); len(c.Placements) != 1 || c.Placements[0].Position != "cms-nav" {
		t.Fatalf("cms: %+v", c)
	}
	// a page resolves those of its template only
	var levels []level
	admin.must("GET", "/api/v1/placements?template=theme.cms", nil, &levels, 200)
	for _, l := range levels {
		for _, p := range l.Placements {
			if p.Block == "core.search" && p.Position == "footer" {
				t.Fatalf("the placements of the wiki template apply with the website template: %+v", levels)
			}
		}
	}
	// a category edits the template that applies there: its own
	var cat struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Site"}, "template": "theme.cms"}, &cat, 201)
	target := fmt.Sprint(cat.ID)
	put("category", target, "", []map[string]any{{"block": "core.tree", "position": ""}}, 200)
	if c := get("category", target, ""); c.Template != "theme.cms" || len(c.Placements) != 1 {
		t.Fatalf("category: %+v", c)
	}
	if w := get("category", target, "theme.wiki"); len(w.Placements) != 0 {
		t.Fatalf("the category for the wiki template: %+v", w)
	}
	// the own dashboard: the same tiles with every template
	put("user", "1", "theme.wiki", []map[string]any{{"block": "core.dash.recent", "position": "dashboard-1"}}, 200)
	if c := get("user", "1", "theme.cms"); len(c.Placements) != 1 || c.Placements[0].Position != "dashboard-1" {
		t.Fatalf("the own dashboard with another template: %+v", c)
	}
	// the default and required tiles of the site (Appearance → Dashboard,
	// decision 17): also the same with every template, next to the
	// placements of each template
	put("site", "", "theme.wiki", []map[string]any{{"block": "core.search", "position": "footer"}, {"block": "core.dash.recent", "position": "dashboard-wide", "required": true}}, 200)
	if c := get("site", "", "theme.cms"); len(c.Placements) != 2 {
		t.Fatalf("the site's dashboard tiles with another template: %+v", c)
	}
	var shown []level
	admin.must("GET", "/api/v1/placements?template=theme.cms", nil, &shown, 200)
	found := false
	for _, l := range shown {
		for _, p := range l.Placements {
			found = found || (p.Block == "core.dash.recent" && p.Position == "dashboard-wide")
		}
	}
	if !found {
		t.Fatalf("the required tile of the site does not apply with the website template: %+v", shown)
	}
	var tpl string
	_ = e.app.DB.QueryRow(t.Context(), `SELECT template FROM placements WHERE level='site' AND position='dashboard-wide'`).Scan(&tpl)
	if tpl != "" {
		t.Fatalf("the site's dashboard tile is stored for the template %q", tpl)
	}
	// unknown templates are refused
	put("site", "", "nobody.theme", []map[string]any{}, 400)
	put("site", "", "../x", []map[string]any{}, 400)
	if code := admin.do("GET", "/api/v1/placements/site?template=nobody.theme", nil, nil); code != 400 {
		t.Fatalf("get with an unknown template: %d", code)
	}
}

// TestPlacementsOnlyAtPositionsOfTheTemplate: blocks go only to positions
// the template brings (code templates in their manifest, templates of data
// in their design); /site names the positions of each template of code.
func TestPlacementsOnlyAtPositionsOfTheTemplate(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	put := func(tpl string, pls []map[string]any, want int) {
		t.Helper()
		if code := admin.do("PUT", "/api/v1/placements/site?template="+tpl, map[string]any{"placements": pls}, nil); code != want {
			t.Fatalf("put %s %v: %d, want %d", tpl, pls, code, want)
		}
	}
	// the main navigation of the website template is not in the wiki template
	put("theme.wiki", []map[string]any{{"block": "core.search", "position": "cms-nav"}}, 400)
	put("theme.cms", []map[string]any{{"block": "core.search", "position": "cms-nav"}}, 200)
	// a template that extends another has its positions
	put("theme.cms.modern", []map[string]any{{"block": "core.search", "position": "cms-nav"}}, 200)
	// positions of the pages belong to the template too; hidden is always allowed
	put("theme.wiki", []map[string]any{{"block": "core.element.watch", "position": "element-aside"}, {"block": "core.lang", "position": ""}}, 200)
	// a part of the editing in the side column of the page (one layout)
	put("theme.wiki", []map[string]any{{"block": "core.editor.format", "position": "element-properties"}}, 200)
	// those of the dashboard are the core's: always there
	put("theme.wiki", []map[string]any{{"block": "core.dash.recent", "position": "dashboard-1"}}, 200)
	// … also at the level of a template, where the placements belong to it
	if code := admin.do("PUT", "/api/v1/placements/template?target=theme.wiki", map[string]any{"placements": []map[string]any{{"block": "core.dash.recent", "position": "dashboard-1"}}}, nil); code != 200 {
		t.Fatalf("a position of the dashboard at the level of the template: %d", code)
	}
	admin.must("PUT", "/api/v1/placements/template?target=theme.wiki", map[string]any{"placements": []map[string]any{}}, nil, 200)
	// a category page has the positions of a page (decision of the project
	// owner, 30.11.2026): no positions of its own
	put("theme.wiki", []map[string]any{{"block": "core.tree", "position": "category-aside"}}, 400)
	// the positions of the former editing page are gone
	put("theme.wiki", []map[string]any{{"block": "core.editor.format", "position": "editor-toolbar"}}, 400)
	var site struct {
		Templates []struct {
			ID        string   `json:"id"`
			Positions []string `json:"positions"`
		} `json:"templates"`
	}
	admin.must("GET", "/api/v1/site", nil, &site, 200)
	found := false
	for _, x := range site.Templates {
		if x.ID == "theme.cms.modern" {
			found = slices.Contains(x.Positions, "cms-nav") && slices.Contains(x.Positions, "element-content")
		}
	}
	if !found {
		t.Fatalf("the positions of theme.cms.modern in /site: %+v", site.Templates)
	}
	// a template of data without the side column of its pages
	var tpl struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	admin.must("POST", "/api/v1/x/core.template/templates", map[string]any{"names": map[string]string{"en": "No aside"}, "copy_of": "core.template/example-wiki"}, &tpl, 201)
	var cur struct {
		Template struct {
			Version int            `json:"version"`
			Design  map[string]any `json:"design"`
		} `json:"template"`
	}
	admin.must("GET", "/api/v1/x/core.template/templates/"+tpl.Key, nil, &cur, 200)
	// the layout of its pages: everything but the side column
	area := func(id string, positions ...string) map[string]any {
		return map[string]any{"id": id, "positions": positions, "width": 0, "layout": "column", "align": "start"}
	}
	cur.Template.Design["page"] = map[string]any{"rows": []any{
		map[string]any{"id": "head", "blocks": []any{area("head", "element-header", "element-toolbar", "element-info")}},
		map[string]any{"id": "main", "blocks": []any{area("body", "element-format", "element-content", "element-fields"), area("side", "element-properties")}},
		map[string]any{"id": "foot", "blocks": []any{area("foot", "element-footer", "element-controls")}},
	}}
	admin.must("PUT", "/api/v1/x/core.template/templates/"+tpl.Key, map[string]any{"version": cur.Template.Version, "design": cur.Template.Design}, nil, 200)
	put(tpl.ID, []map[string]any{{"block": "core.element.watch", "position": "element-aside"}}, 400)
	put(tpl.ID, []map[string]any{{"block": "core.element.watch", "position": "element-footer"}}, 200)
	// without the positions every template brings, a design is refused
	cur.Template.Version++
	cur.Template.Design["page"] = map[string]any{"rows": []any{map[string]any{"id": "main", "blocks": []any{area("body", "element-content")}}}}
	if code := admin.do("PUT", "/api/v1/x/core.template/templates/"+tpl.Key, map[string]any{"version": cur.Template.Version, "design": cur.Template.Design}, nil); code != 400 {
		t.Fatalf("a page layout without the required positions: %d", code)
	}
}

// The parts of element pages come from the manifests (and the core): the
// server knows them, places them only at positions of a page and, in the
// layout of an element type, only those of that type.
func TestElementPartsFromTheManifests(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var site struct {
		Parts []struct {
			ID       string `json:"id"`
			Position string `json:"position"`
			Type     string `json:"type"`
		} `json:"element_parts"`
	}
	admin.must("GET", "/api/v1/site", nil, &site, 200)
	has := func(id, position, typ string) bool {
		for _, p := range site.Parts {
			if p.ID == id {
				return p.Position == position && p.Type == typ
			}
		}
		return false
	}
	for _, want := range [][3]string{{"core.element.body", "element-content", ""}, {"content.faq.search", "element-header", "content.faq"}, {"core.comments", "element-footer", ""}, {"core.share", "element-toolbar", ""}} {
		if !has(want[0], want[1], want[2]) {
			t.Errorf("element part %v not in /site: %+v", want, site.Parts)
		}
	}
	put := func(level, target string, pls []map[string]any, want int) {
		t.Helper()
		path := "/api/v1/placements/" + level
		if target != "" {
			path += "?target=" + target
		}
		if code := admin.do("PUT", path, map[string]any{"placements": pls}, nil); code != want {
			t.Fatalf("put %s %v: %d, want %d", level, pls, code, want)
		}
	}
	// a part of a page in the frame: refused; at a position of a page or hidden: fine
	put("site", "", []map[string]any{{"block": "core.comments", "position": "sidebar"}}, 400)
	put("site", "", []map[string]any{{"block": "core.comments", "position": "element-aside"}, {"block": "content.faq.search", "position": ""}}, 200)
	// a block of the frame stays free (menus, content blocks)
	put("site", "", []map[string]any{{"block": "core.search", "position": "element-aside"}}, 200)
	// the layout of a type takes the parts of that type, not those of another
	put("type", "content.blog", []map[string]any{{"block": "content.faq.search", "position": "element-header"}}, 400)
	put("type", "content.faq", []map[string]any{{"block": "content.faq.search", "position": "element-toolbar"}}, 200)
	put("type", "content.faq", []map[string]any{}, 200)
	put("site", "", []map[string]any{}, 200)
}

// A block at a position its template no longer has (the design of a
// template of data lost it) is named in the usage of the templates and
// counted in the state of the wiki.
func TestPlacementsAtMissingPositions(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var tpl struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	admin.must("POST", "/api/v1/x/core.template/templates", map[string]any{"names": map[string]string{"en": "Lose aside"}, "copy_of": "core.template/example-wiki"}, &tpl, 201)
	admin.must("PUT", "/api/v1/placements/site?template="+tpl.ID, map[string]any{"placements": []map[string]any{{"block": "core.element.watch", "position": "element-aside"}, {"block": "core.search", "position": "footer"}}}, nil, 200)
	type usage struct {
		Missing map[string]struct {
			Count int `json:"count"`
			Items []struct {
				Level    string `json:"level"`
				Block    string `json:"block"`
				Position string `json:"position"`
			} `json:"items"`
		} `json:"missing"`
	}
	var u usage
	admin.must("GET", "/api/v1/admin/templates/usage", nil, &u, 200)
	if u.Missing[tpl.ID].Count != 0 {
		t.Fatalf("nothing missing yet: %+v", u.Missing)
	}
	// the design loses the side column of its pages
	var cur struct {
		Template struct {
			Version int            `json:"version"`
			Design  map[string]any `json:"design"`
		} `json:"template"`
	}
	admin.must("GET", "/api/v1/x/core.template/templates/"+tpl.Key, nil, &cur, 200)
	area := func(id string, positions ...string) map[string]any {
		return map[string]any{"id": id, "positions": positions, "width": 0, "layout": "column", "align": "start"}
	}
	cur.Template.Design["page"] = map[string]any{"rows": []any{
		map[string]any{"id": "head", "blocks": []any{area("head", "element-header", "element-toolbar", "element-info")}},
		map[string]any{"id": "main", "blocks": []any{area("body", "element-format", "element-content", "element-fields", "element-properties")}},
		map[string]any{"id": "foot", "blocks": []any{area("foot", "element-footer", "element-controls")}},
	}}
	admin.must("PUT", "/api/v1/x/core.template/templates/"+tpl.Key, map[string]any{"version": cur.Template.Version, "design": cur.Template.Design}, nil, 200)
	admin.must("GET", "/api/v1/admin/templates/usage", nil, &u, 200)
	m := u.Missing[tpl.ID]
	if m.Count != 1 || len(m.Items) != 1 || m.Items[0].Block != "core.element.watch" || m.Items[0].Position != "element-aside" || m.Items[0].Level != "site" {
		t.Fatalf("missing: %+v", m)
	}
	var st struct {
		Missing int `json:"placements_missing"`
	}
	admin.must("GET", "/api/v1/admin/status", nil, &st, 200)
	if st.Missing < 1 {
		t.Fatalf("status: %d placements at missing positions", st.Missing)
	}
}

// Switching to a template without placements: those of the template before
// are taken over at every level, without the positions the new one lacks,
// never over placements it has, only with the permission for the website.
func TestPlacementsTakenOver(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("PUT", "/api/v1/placements/site?template=theme.wiki", map[string]any{"placements": []map[string]any{
		{"block": "core.search", "position": "footer", "sort": 10}, {"block": "core.tree", "position": "sidebar-bottom", "sort": 20}}}, nil, 200)
	var cat struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Taken over"}}, &cat, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/placements/category?target=%d&template=theme.wiki", cat.ID), map[string]any{"placements": []map[string]any{{"block": "core.lang", "position": "footer"}}}, nil, 200)
	var usage struct {
		Placements map[string]int `json:"placements"`
	}
	admin.must("GET", "/api/v1/admin/templates/usage", nil, &usage, 200)
	if usage.Placements["theme.wiki"] != 3 || usage.Placements["theme.cms"] != 0 {
		t.Fatalf("counts: %v", usage.Placements)
	}
	// someone without the permission for the website may not
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "takeover", "password": "Passw0rd!Passw0rd", "display_name": "Takeover"}, nil, 201)
	editor := e.client()
	editor.login("takeover", "Passw0rd!Passw0rd")
	if code := editor.do("POST", "/api/v1/placements/copy", map[string]any{"from": "theme.wiki", "to": "theme.cms"}, nil); code != 403 {
		t.Fatalf("copy without permission: %d", code)
	}
	// the website template has no lower side column: that one stays behind
	var r struct {
		Copied  int `json:"copied"`
		Skipped int `json:"skipped"`
	}
	admin.must("POST", "/api/v1/placements/copy", map[string]any{"from": "theme.wiki", "to": "theme.cms"}, &r, 200)
	if r.Copied != 2 || r.Skipped != 1 {
		t.Fatalf("copy: %+v", r)
	}
	var lvl struct {
		Placements []struct {
			Block    string `json:"block"`
			Position string `json:"position"`
		} `json:"placements"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/placements/category?target=%d&template=theme.cms", cat.ID), nil, &lvl, 200)
	if len(lvl.Placements) != 1 || lvl.Placements[0].Block != "core.lang" {
		t.Fatalf("category level taken over: %+v", lvl)
	}
	// the old template keeps its own; a second copy would overwrite: refused
	admin.must("GET", "/api/v1/admin/templates/usage", nil, &usage, 200)
	if usage.Placements["theme.wiki"] != 3 || usage.Placements["theme.cms"] != 2 {
		t.Fatalf("counts after the copy: %v", usage.Placements)
	}
	if code := admin.do("POST", "/api/v1/placements/copy", map[string]any{"from": "theme.wiki", "to": "theme.cms"}, nil); code != 409 {
		t.Fatalf("copy over placements: %d", code)
	}
	if code := admin.do("POST", "/api/v1/placements/copy", map[string]any{"from": "theme.wiki", "to": "nobody.theme"}, nil); code != 400 {
		t.Fatalf("copy to an unknown template: %d", code)
	}
}
