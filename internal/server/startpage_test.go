package server_test

import (
	"fmt"
	"slices"
	"testing"
)

// TestCategoryStartPage covers the box "Show on the category start page"
// (decision of the project owner, 30.11.2026): a shortcut that places an
// element of the category in the content of the category, for the category
// itself only; its state comes from the placements of the category shown;
// never placed twice; placements at other positions stay; only those who
// manage the category; no page becomes a default element by itself; a page
// moved away or into the trash leaves the start page.
func TestCategoryStartPage(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var c, sub, other cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Team"}}, &c, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Area"}, "parent_id": c.ID}, &sub, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Board"}}, &other, 201)
	mk := func(cid int64, title string) int64 {
		var el elem
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": cid, "type": "core.html", "title": title, "body": map[string]any{"format": "markdown", "source": title}}, &el, 201)
		return el.ID
	}
	welcome, contact, team, minutes := mk(c.ID, "Welcome"), mk(c.ID, "Contact"), mk(sub.ID, "Area team"), mk(other.ID, "Minutes")
	type startPage struct {
		Elements []int64 `json:"elements"`
		Manage   bool    `json:"manage"`
	}
	get := func(cl *client, cid int64) startPage {
		t.Helper()
		var sp startPage
		cl.must("GET", fmt.Sprintf("/api/v1/categories/%d/start-page", cid), nil, &sp, 200)
		return sp
	}
	set := func(cl *client, cid, el int64, shown bool, want int) {
		t.Helper()
		if code := cl.do("PUT", fmt.Sprintf("/api/v1/categories/%d/start-page/%d", cid, el), map[string]any{"shown": shown}, nil); code != want {
			t.Fatalf("start page %d/%d %v: %d, want %d", cid, el, shown, code, want)
		}
	}
	// no page becomes a default element by itself (the first one neither)
	if sp := get(admin, c.ID); len(sp.Elements) != 0 || !sp.Manage {
		t.Fatalf("new category: %+v", sp)
	}

	// kai edits the pages but does not manage the category: sees the state, cannot change it
	var u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "kai", "password": "Kai-Passw0rd!xy"}, &u, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "user", "subject_id": u.ID, "permissions": 1 | 2 | 4, "inherit": true}, nil, 201)
	kai := e.client()
	kai.login("kai", "Kai-Passw0rd!xy")
	set(kai, c.ID, welcome, true, 403)
	if sp := get(kai, c.ID); sp.Manage {
		t.Fatal("kai may manage the start page")
	}

	// ticked: in the content, the first one ticked first; never twice
	set(admin, c.ID, welcome, true, 200)
	set(admin, c.ID, contact, true, 200)
	set(admin, c.ID, welcome, true, 200)
	if sp := get(admin, c.ID); !slices.Equal(sp.Elements, []int64{welcome, contact}) {
		t.Fatalf("start page: %v", sp.Elements)
	}
	var lv struct {
		Placements []struct {
			Block                string `json:"block"`
			Position             string `json:"position"`
			Sort                 int    `json:"sort"`
			IncludePages         bool   `json:"include_pages"`
			IncludeSubcategories bool   `json:"include_subcategories"`
		} `json:"placements"`
	}
	path := fmt.Sprintf("/api/v1/placements/category?target=%d", c.ID)
	admin.must("GET", path, nil, &lv, 200)
	if len(lv.Placements) != 2 || lv.Placements[0].Position != "element-content" || lv.Placements[0].IncludePages || lv.Placements[0].IncludeSubcategories ||
		lv.Placements[1].Sort <= lv.Placements[0].Sort {
		t.Fatalf("placements: %+v", lv.Placements)
	}

	// only for the category itself: not in its subcategory, not on its pages
	if sp := get(admin, sub.ID); len(sp.Elements) != 0 {
		t.Fatalf("start page of the subcategory: %v", sp.Elements)
	}
	var levels []struct {
		Level      string `json:"level"`
		Placements []struct {
			Block string `json:"block"`
		} `json:"placements"`
	}
	for _, q := range []string{fmt.Sprintf("category=%d", sub.ID), fmt.Sprintf("category=%d&element=%d", c.ID, contact)} {
		admin.must("GET", "/api/v1/placements?"+q, nil, &levels, 200)
		for _, l := range levels {
			if l.Level == "category" && len(l.Placements) > 0 {
				t.Fatalf("%s: the start page applies there: %+v", q, l)
			}
		}
	}

	// the state comes from the placements: placed by hand at the content and
	// at the side column; the box removes only the one in the content
	welcomeBlock, contactBlock := fmt.Sprintf("core.category.element/%d", welcome), fmt.Sprintf("core.category.element/%d", contact)
	admin.must("PUT", path, map[string]any{"placements": []map[string]any{
		{"block": contactBlock, "position": "element-content", "sort": 5},
		{"block": contactBlock, "position": "element-aside", "sort": 10},
		{"block": welcomeBlock, "position": "element-content", "sort": 20},
	}}, nil, 200)
	if sp := get(admin, c.ID); !slices.Equal(sp.Elements, []int64{contact, welcome}) {
		t.Fatalf("order from the placement: %v", sp.Elements)
	}
	set(admin, c.ID, contact, false, 200)
	admin.must("GET", path, nil, &lv, 200)
	if len(lv.Placements) != 2 || lv.Placements[0].Block != contactBlock || lv.Placements[0].Position != "element-aside" {
		t.Fatalf("after unticking: %+v", lv.Placements)
	}
	set(admin, c.ID, contact, false, 200) // nothing to remove
	if sp := get(admin, c.ID); !slices.Equal(sp.Elements, []int64{welcome}) {
		t.Fatalf("start page: %v", sp.Elements)
	}

	// only elements of the category (a page of another category comes
	// through an element of its own), only existing ones, shown required
	set(admin, c.ID, minutes, true, 400)
	set(admin, c.ID, team, true, 400)
	set(admin, c.ID, 999999, true, 400)
	if code := admin.do("PUT", fmt.Sprintf("/api/v1/categories/%d/start-page/%d", c.ID, welcome), map[string]any{}, nil); code != 400 {
		t.Fatalf("without shown: %d", code)
	}

	// readers see only what they may view
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d/acl", welcome), map[string]any{"own_rights_only": true}, nil, 200)
	if sp := get(kai, c.ID); len(sp.Elements) != 0 {
		t.Fatalf("kai sees a default element he may not view: %v", sp.Elements)
	}

	// moved to another category or into the trash: off the start page
	set(admin, c.ID, contact, true, 200)
	admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/move", contact), map[string]any{"category_id": other.ID}, nil, 200)
	admin.must("DELETE", fmt.Sprintf("/api/v1/elements/%d", welcome), nil, nil, 204)
	if sp := get(admin, c.ID); len(sp.Elements) != 0 {
		t.Fatalf("after move and trash: %v", sp.Elements)
	}
	admin.must("GET", path, nil, &lv, 200)
	if len(lv.Placements) != 0 {
		t.Fatalf("placements after move and trash: %+v", lv.Placements)
	}
}
