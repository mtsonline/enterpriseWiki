package server_test

import (
	"fmt"
	"strings"
	"testing"
)

// The elements that show a category (content.category): their own display,
// the category of the page or another one, only what the reader may see,
// the element itself left out, the description and subcategories of an
// overview, a list of pages without them.
func TestCategoryElements(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	guest := e.client()
	var open, closed, sub cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}, "descriptions": map[string]string{"en": "Animals"}}, &open, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "guest", "permissions": 1, "inherit": true}, nil, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"parent_id": open.ID, "titles": map[string]string{"en": "Birds"}}, &sub, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed"}}, &closed, 201)
	for _, title := range []string{"Okapi", "Lynx", "Otter"} {
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": title, "body": htmlBody("<p>" + title + "</p>")}, nil, 201)
	}
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": closed.ID, "type": "core.html", "title": "Secret", "body": htmlBody("<p>x</p>")}, nil, 201)
	type shown struct {
		Type     string `json:"type"`
		Category struct {
			ID int64 `json:"id"`
		} `json:"category"`
		Overview struct {
			Display struct {
				View  string `json:"view"`
				Cover bool   `json:"cover"`
			} `json:"display"`
			Items []struct {
				ID int64 `json:"id"`
			} `json:"items"`
			Total int `json:"total"`
		} `json:"overview"`
		Subcategories []struct {
			ID int64 `json:"id"`
		} `json:"subcategories"`
	}
	var ov, pages, other elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "content.category.overview", "title": "Overview",
		"body": map[string]any{"category_id": 0, "display": map[string]any{"view": "cards", "sort": "title"}, "description": true, "subcategories": true}}, &ov, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "content.category.pages", "title": "Pages",
		"body": map[string]any{"category_id": 0, "display": map[string]any{"view": "table"}, "description": true, "subcategories": true}}, &pages, 201)
	// an element in the open category that shows the closed one
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "content.category.pages", "title": "Other",
		"body": map[string]any{"category_id": closed.ID, "display": map[string]any{"view": "list"}}}, &other, 201)
	// a display the server does not know is refused
	if code := admin.do("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "content.category.pages", "title": "Bad",
		"body": map[string]any{"display": map[string]any{"view": "carousel"}}}, nil); code != 400 {
		t.Fatalf("unknown view: %d", code)
	}
	var s shown
	guest.must("GET", fmt.Sprintf("/api/v1/x/content.category/elements/%d/overview?lang=en", ov.ID), nil, &s, 200)
	if s.Type != "content.category.overview" || s.Category.ID != open.ID || s.Overview.Display.View != "cards" || len(s.Subcategories) != 1 {
		t.Fatalf("overview: %+v", s)
	}
	// the three pages and the list of pages, not the overview itself
	if s.Overview.Total != 5 {
		t.Fatalf("pages of the overview: %d, want the 3 pages and the 2 other lists", s.Overview.Total)
	}
	for _, x := range s.Overview.Items {
		if x.ID == ov.ID {
			t.Fatal("the overview lists itself")
		}
	}
	// on the start page (start=1) it leaves out what the start page shows in
	// full: the list of pages placed there by the box
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d/start-page/%d", open.ID, pages.ID), map[string]any{"shown": true}, nil, 200)
	s = shown{}
	guest.must("GET", fmt.Sprintf("/api/v1/x/content.category/elements/%d/overview?lang=en&start=1", ov.ID), nil, &s, 200)
	if s.Overview.Total != 4 {
		t.Fatalf("overview on the start page: %d, want 4 (without the list of pages)", s.Overview.Total)
	}
	for _, x := range s.Overview.Items {
		if x.ID == pages.ID || x.ID == ov.ID {
			t.Fatalf("on the start page twice: %d", x.ID)
		}
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d/start-page/%d", open.ID, pages.ID), map[string]any{"shown": false}, nil, 200)
	// a list of pages has no subcategories
	s = shown{}
	guest.must("GET", fmt.Sprintf("/api/v1/x/content.category/elements/%d/overview?lang=en", pages.ID), nil, &s, 200)
	if s.Overview.Display.View != "table" || len(s.Subcategories) != 0 {
		t.Fatalf("pages: %+v", s)
	}
	// the closed category: the administrator sees its page, a guest nothing of it
	s = shown{}
	admin.must("GET", fmt.Sprintf("/api/v1/x/content.category/elements/%d/overview?lang=en", other.ID), nil, &s, 200)
	if s.Category.ID != closed.ID || s.Overview.Total != 1 {
		t.Fatalf("other category: %+v", s)
	}
	if code := guest.do("GET", fmt.Sprintf("/api/v1/x/content.category/elements/%d/overview?lang=en", other.ID), nil, nil); code != 401 && code != 403 && code != 404 {
		t.Fatalf("a guest sees a category closed to them: %d", code)
	}
	// as set in the category (decision of the project owner, 30.11.2026):
	// the default of a new element; the display set on the category above
	// applies in its subcategory, and follows a change of the setting
	var empty struct {
		ID   int64          `json:"id"`
		Body map[string]any `json:"body"`
	}
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "content.category.overview", "title": "New"}, &empty, 201)
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", empty.ID), nil, &empty, 200)
	if empty.Body["inherit_display"] != true {
		t.Fatalf("a new overview does not take the display of the category: %v", empty.Body)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d/settings", open.ID), map[string]any{"display": map[string]any{"view": "tiles"}}, nil, 200)
	var inh elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": sub.ID, "type": "content.category.overview", "title": "Inherited",
		"body": map[string]any{"category_id": 0, "display": map[string]any{"view": "cards"}, "inherit_display": true}}, &inh, 201)
	s = shown{}
	guest.must("GET", fmt.Sprintf("/api/v1/x/content.category/elements/%d/overview?lang=en", inh.ID), nil, &s, 200)
	if s.Overview.Display.View != "tiles" {
		t.Fatalf("inherited display: %q, want the one of the category above", s.Overview.Display.View)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d/settings", sub.ID), map[string]any{"display": map[string]any{"view": "az"}}, nil, 200)
	s = shown{}
	guest.must("GET", fmt.Sprintf("/api/v1/x/content.category/elements/%d/overview?lang=en", inh.ID), nil, &s, 200)
	if s.Overview.Display.View != "az" {
		t.Fatalf("display after a change of the category: %q", s.Overview.Display.View)
	}
	// the title page belongs to a handbook only
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d/settings", sub.ID), map[string]any{"display": map[string]any{"view": "list", "cover": true}}, nil, 200)
	s = shown{}
	guest.must("GET", fmt.Sprintf("/api/v1/x/content.category/elements/%d/overview?lang=en", inh.ID), nil, &s, 200)
	if s.Overview.Display.View != "list" || s.Overview.Display.Cover {
		t.Fatalf("title page of a list: %+v", s.Overview.Display)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d/settings", sub.ID), map[string]any{"display": map[string]any{"view": "handbook", "cover": true}}, nil, 200)
	s = shown{}
	guest.must("GET", fmt.Sprintf("/api/v1/x/content.category/elements/%d/overview?lang=en", inh.ID), nil, &s, 200)
	if s.Overview.Display.View != "handbook" || !s.Overview.Display.Cover {
		t.Fatalf("title page of a handbook: %+v", s.Overview.Display)
	}
	// an element with a display of its own keeps it
	s = shown{}
	guest.must("GET", fmt.Sprintf("/api/v1/x/content.category/elements/%d/overview?lang=en", ov.ID), nil, &s, 200)
	if s.Overview.Display.View != "cards" {
		t.Fatalf("own display: %q", s.Overview.Display.View)
	}
	// the subcategories list (formerly content.catlist): rendered by the
	// server, only the categories the reader may see
	var subs struct {
		ID   int64  `json:"id"`
		HTML string `json:"html"`
	}
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "content.category.subcategories", "title": "Areas",
		"body": map[string]any{"category_id": 0, "depth": 1, "layout": "list", "descriptions": true}}, &subs, 201)
	guest.must("GET", fmt.Sprintf("/api/v1/elements/%d", subs.ID), nil, &subs, 200)
	if !strings.Contains(subs.HTML, "Open") || strings.Contains(subs.HTML, "Closed") {
		t.Fatalf("the subcategories list of the top level for a guest: %s", subs.HTML)
	}
	// only elements that show a category
	var page elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Plain", "body": htmlBody("<p>x</p>")}, &page, 201)
	if code := admin.do("GET", fmt.Sprintf("/api/v1/x/content.category/elements/%d/overview", page.ID), nil, nil); code != 404 {
		t.Fatalf("a plain page: %d", code)
	}
}
