package server_test

import (
	"fmt"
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
	// unknown templates are refused
	put("site", "", "nobody.theme", []map[string]any{}, 400)
	put("site", "", "../x", []map[string]any{}, 400)
	if code := admin.do("GET", "/api/v1/placements/site?template=nobody.theme", nil, nil); code != 400 {
		t.Fatalf("get with an unknown template: %d", code)
	}
}
