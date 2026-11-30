package server_test

import (
	"fmt"
	"strings"
	"testing"
)

// TestHandbook covers the element type Handbook (decision of the project
// owner, 30.11.2026): chapters from its sources in their order (a category
// with or without its subcategories, single pages), only those the reader
// may read (no names of categories they may not view), never itself, a
// block, a reference, a hidden page or a page twice; a chapter only
// through the handbook it belongs to; sources checked with the
// permissions of the person saving.
func TestHandbook(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var top, sub, secret, other cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Manual"}}, &top, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Chapter two"}, "parent_id": top.ID}, &sub, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Board"}, "parent_id": top.ID}, &secret, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Elsewhere"}}, &other, 201)
	mk := func(cid int64, typ, title string, body any) int64 {
		var el elem
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": cid, "type": typ, "title": title, "body": body}, &el, 201)
		return el.ID
	}
	page := func(cid int64, title string) int64 {
		return mk(cid, "core.html", title, htmlBody("<p>"+title+" text</p>"))
	}
	first, second := page(top.ID, "First"), page(top.ID, "Second")
	deep := page(sub.ID, "Deep")
	minutes := page(secret.ID, "Minutes")
	extra := page(other.ID, "Extra")
	hidden := page(top.ID, "Hidden one")
	admin.must("PATCH", fmt.Sprintf("/api/v1/elements/%d", hidden), map[string]any{"hidden": true}, nil, 200)
	mk(top.ID, "core.block", "A block", htmlBody("<p>x</p>"))
	mk(top.ID, "content.category.page", "A reference", map[string]any{"element_id": extra})
	book := mk(top.ID, "content.handbook", "Manual", map[string]any{"intro": map[string]any{"format": "markdown", "source": "Read me"},
		"sources": []map[string]any{{"kind": "category", "id": 0, "subcategories": true}, {"kind": "page", "id": extra}, {"kind": "page", "id": first}}})

	// ria reads the manual, but not the board
	var u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "ria", "password": "Ria-Passw0rd!xy"}, &u, 201)
	// (the manual itself and the chapter, not inherited by the board)
	for _, c := range []int64{top.ID, sub.ID, other.ID} {
		admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c), map[string]any{"subject_type": "user", "subject_id": u.ID, "permissions": 1, "inherit": c != top.ID}, nil, 201)
	}
	ria := e.client()
	ria.login("ria", "Ria-Passw0rd!xy")

	type chapter struct {
		ID      int64  `json:"id"`
		Title   string `json:"title"`
		Level   int    `json:"level"`
		Section bool   `json:"section"`
	}
	var c struct {
		Title    string    `json:"title"`
		Cover    bool      `json:"cover"`
		Chapters []chapter `json:"chapters"`
	}
	ria.must("GET", fmt.Sprintf("/api/v1/x/content.handbook/elements/%d/chapters?lang=en", book), nil, &c, 200)
	var got []string
	for _, ch := range c.Chapters {
		got = append(got, fmt.Sprintf("%s/%d/%v", ch.Title, ch.Level, ch.Section))
	}
	// the pages of the category, then the subcategory with its page, the
	// page of the other source; "First" only once; no board, no block,
	// reference, hidden page or handbook
	if want := "First/0/false,Second/0/false,Chapter two/1/true,Deep/1/false,Extra/0/false"; strings.Join(got, ",") != want {
		t.Fatalf("chapters for ria: %s, want %s", strings.Join(got, ","), want)
	}
	if c.Title != "Manual" || c.Cover {
		t.Fatalf("contents: %+v", c)
	}
	// an editor sees hidden pages in the category, but not in the handbook
	var ac struct {
		Chapters []chapter `json:"chapters"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/x/content.handbook/elements/%d/chapters?lang=en", book), nil, &ac, 200)
	for _, ch := range ac.Chapters {
		if ch.ID == hidden {
			t.Fatalf("a hidden page is a chapter for an editor: %+v", ac.Chapters)
		}
	}

	// a chapter through its handbook only
	var v struct {
		ID   int64  `json:"id"`
		HTML string `json:"html"`
	}
	ria.must("GET", fmt.Sprintf("/api/v1/x/content.handbook/elements/%d/chapters/%d?lang=en", book, deep), nil, &v, 200)
	if v.ID != deep || !strings.Contains(v.HTML, "Deep text") {
		t.Fatalf("chapter: %+v", v)
	}
	for _, id := range []int64{minutes, hidden, second + 100000} {
		if code := ria.do("GET", fmt.Sprintf("/api/v1/x/content.handbook/elements/%d/chapters/%d", book, id), nil, nil); code != 404 {
			t.Errorf("chapter %d for ria: %d", id, code)
		}
	}
	// the admin may read the board: its heading and page are chapters for them
	c.Chapters = nil
	admin.must("GET", fmt.Sprintf("/api/v1/x/content.handbook/elements/%d/chapters?lang=en", book), nil, &c, 200)
	found := false
	for _, ch := range c.Chapters {
		found = found || ch.ID == minutes
	}
	if !found {
		t.Fatalf("the board is missing for the admin: %+v", c.Chapters)
	}

	// sources: checked when saving, with the permissions of the person
	for name, body := range map[string]any{
		"no source":    map[string]any{"sources": []map[string]any{}},
		"a block":      map[string]any{"sources": []map[string]any{{"kind": "page", "id": mk(other.ID, "core.block", "B", htmlBody("<p>b</p>"))}}},
		"a handbook":   map[string]any{"sources": []map[string]any{{"kind": "page", "id": book}}},
		"missing page": map[string]any{"sources": []map[string]any{{"kind": "page", "id": 999999}}},
		"bad kind":     map[string]any{"sources": []map[string]any{{"kind": "web", "id": 1}}},
	} {
		if code := admin.do("POST", "/api/v1/elements", map[string]any{"category_id": other.ID, "type": "content.handbook", "title": name, "body": body}, nil); code != 400 {
			t.Errorf("handbook with %s: %d", name, code)
		}
	}
	// ria (create in Elsewhere) may not make the board a source
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", other.ID), map[string]any{"subject_type": "user", "subject_id": u.ID, "permissions": 1 | 2 | 4, "inherit": true}, nil, 201)
	if code := ria.do("POST", "/api/v1/elements", map[string]any{"category_id": other.ID, "type": "content.handbook", "title": "Mine",
		"body": map[string]any{"sources": []map[string]any{{"kind": "category", "id": secret.ID}}}}, nil); code != 400 {
		t.Fatalf("a handbook of a category ria may not view: %d", code)
	}

	// the search finds the originals, not the handbook as a chapter
	var found2 struct {
		Elements []struct {
			ElementID int64 `json:"element_id"`
		} `json:"elements"`
	}
	admin.must("GET", "/api/v1/search?q=Deep", nil, &found2, 200)
	if len(found2.Elements) != 1 || found2.Elements[0].ElementID != deep {
		t.Fatalf("search: %+v", found2.Elements)
	}
}
