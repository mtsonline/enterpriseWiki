package server_test

import (
	"fmt"
	"testing"
)

type overviewResp struct {
	Display struct {
		View          string   `json:"view"`
		Sort          string   `json:"sort"`
		Subcategories bool     `json:"subcategories"`
		Columns       []string `json:"columns"`
	} `json:"display"`
	CategoryTitles map[string]string `json:"category_titles"`
	Items          []struct {
		ID      int64             `json:"id"`
		Titles  map[string]string `json:"titles"`
		Hidden  bool              `json:"hidden"`
		Excerpt string            `json:"excerpt"`
	} `json:"items"`
	Total int `json:"total"`
	Page  int `json:"page"`
	Pages int `json:"pages"`
}

func (o overviewResp) ids() []int64 {
	out := []int64{}
	for _, x := range o.Items {
		out = append(out, x.ID)
	}
	return out
}

// TestCategoryOverview covers the overview of a category page: the display
// (that of the category overview chosen as its page, checked), only pages the
// reader may view, hidden pages for editors only, subcategories without
// hidden, archived or invisible ones, the order, paging and excerpts.
func TestCategoryOverview(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var top, sub, hid, arch, secret cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Manual"}}, &top, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"parent_id": top.ID, "titles": map[string]string{"en": "Chapter"}}, &sub, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"parent_id": top.ID, "titles": map[string]string{"en": "Hidden folder"}}, &hid, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"parent_id": top.ID, "titles": map[string]string{"en": "Old"}}, &arch, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"parent_id": top.ID, "titles": map[string]string{"en": "Board"}}, &secret, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d", hid.ID), map[string]any{"hidden": true}, nil, 200)
	var u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "ola", "password": "Ola-Passw0rd!x"}, &u, 201)
	// ola sees the manual and the chapter, not the board
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", top.ID), map[string]any{"subject_type": "user", "subject_id": u.ID, "permissions": 1, "inherit": false}, nil, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", sub.ID), map[string]any{"subject_type": "user", "subject_id": u.ID, "permissions": 1, "inherit": true}, nil, 201)
	ola := e.client()
	ola.login("ola", "Ola-Passw0rd!x")

	page := func(c int64, title, text string) int64 {
		t.Helper()
		var el elem
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c, "type": "core.html", "title": title, "body": map[string]any{"format": "markdown", "source": text}}, &el, 201)
		return el.ID
	}
	b := page(top.ID, "Beta", "Beta text "+longText())
	a := page(top.ID, "Alpha", "Alpha text")
	quiet := page(top.ID, "Quiet", "quiet")
	admin.must("PATCH", fmt.Sprintf("/api/v1/elements/%d", quiet), map[string]any{"hidden": true}, nil, 200)
	inSub := page(sub.ID, "In chapter", "x")
	inHid := page(hid.ID, "In hidden", "x")
	inArch := page(arch.ID, "In old", "x")
	inSecret := page(secret.ID, "In board", "x")
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/archive", arch.ID), map[string]any{"archived": true}, nil, 200)

	get := func(c *client, id int64, q string) overviewResp {
		t.Helper()
		var o overviewResp
		c.must("GET", fmt.Sprintf("/api/v1/categories/%d/overview%s", id, q), nil, &o, 200)
		return o
	}
	// the default: the list in the order of the category, with excerpts
	o := get(ola, top.ID, "")
	if o.Display.View != "list" || o.Display.Sort != "manual" || fmt.Sprint(o.ids()) != fmt.Sprint([]int64{b, a}) {
		t.Fatalf("default: %+v %v", o.Display, o.ids())
	}
	if o.CategoryTitles["en"] != "Manual" || o.Items[1].Excerpt != "Alpha text" || len([]rune(o.Items[0].Excerpt)) > 241 || o.Items[0].Excerpt[len(o.Items[0].Excerpt)-3:] != "…" {
		t.Fatalf("titles and excerpts: %+v", o)
	}
	// hidden pages: only for editors, marked
	if ids := get(admin, top.ID, "").ids(); fmt.Sprint(ids) != fmt.Sprint([]int64{b, a, quiet}) {
		t.Fatalf("editor: %v", ids)
	}
	// the display is that of the default element of the category when it
	// shows the category (a category overview); it lists the other pages
	pages := map[int64]int64{}
	setDisplay := func(c *client, id int64, d map[string]any, want int) {
		t.Helper()
		body := map[string]any{"category_id": 0, "display": d, "description": true, "subcategories": true}
		if pages[id] == 0 {
			var el elem
			admin.must("POST", "/api/v1/elements", map[string]any{"category_id": id, "type": "content.category.overview", "title": "Overview", "body": body}, &el, 201)
			admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d", id), map[string]any{"default_element_id": el.ID}, nil, 200)
			pages[id] = el.ID
		}
		if code := c.do("PUT", fmt.Sprintf("/api/v1/elements/%d", pages[id]), map[string]any{"lang": "en", "title": "Overview", "body": body}, nil); code != want {
			t.Fatalf("display %v: %d, want %d", d, code, want)
		}
	}
	setDisplay(ola, top.ID, map[string]any{"view": "cards"}, 403) // needs Edit
	for _, bad := range []map[string]any{{"view": "bubbles"}, {"view": "list", "sort": "random"}, {"view": "list", "page_size": 5000}} {
		setDisplay(admin, top.ID, bad, 400)
	}
	setDisplay(admin, top.ID, map[string]any{"view": "cards", "sort": "title", "subcategories": true, "excerpt": false}, 200)
	o = get(ola, top.ID, "?lang=en")
	if o.Display.View != "cards" || fmt.Sprint(o.ids()) != fmt.Sprint([]int64{a, b, inSub}) || o.Items[0].Excerpt != "" {
		t.Fatalf("own display: %+v %v", o.Display, o.ids())
	}
	for _, id := range get(admin, top.ID, "").ids() {
		if id == inHid || id == inArch {
			t.Fatalf("hidden or archived subcategory listed: %v", id)
		}
	}
	if ids := get(admin, top.ID, "").ids(); !contains(ids, inSecret) || contains(get(ola, top.ID, "").ids(), inSecret) {
		t.Fatalf("invisible subcategory: admin %v", ids)
	}
	// not inherited: the subcategory has its own page, or the list
	if d := get(ola, sub.ID, "").Display; d.View != "list" || d.Sort != "manual" {
		t.Fatalf("subcategory without a page: %+v", d)
	}
	setDisplay(admin, sub.ID, map[string]any{"view": "handbook"}, 200)
	if d := get(ola, sub.ID, "").Display; d.View != "handbook" || d.Sort != "manual" {
		t.Fatalf("own below: %+v", d)
	}
	// a default element that does not show the category: the list again
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d", sub.ID), map[string]any{"default_element_id": inSub}, nil, 200)
	if d := get(ola, sub.ID, "").Display; d.View != "list" {
		t.Fatalf("plain default page: %+v", d)
	}
	// paging
	setDisplay(admin, top.ID, map[string]any{"view": "list", "sort": "title", "page_size": 1}, 200)
	o = get(ola, top.ID, "?page=2")
	if o.Total != 2 || o.Pages != 2 || o.Page != 2 || fmt.Sprint(o.ids()) != fmt.Sprint([]int64{b}) {
		t.Fatalf("paging: %+v", o)
	}
	// further views: the index goes by title, the timeline by its date
	// (newest first), whole pages at most core.categories.full at once
	setDisplay(admin, top.ID, map[string]any{"view": "az", "sort": "created"}, 200)
	if o := get(ola, top.ID, ""); o.Display.Sort != "title" || fmt.Sprint(o.ids()) != fmt.Sprint([]int64{a, b}) {
		t.Fatalf("az: %+v %v", o.Display, o.ids())
	}
	setDisplay(admin, top.ID, map[string]any{"view": "timeline", "sort": "title", "date": "created"}, 200)
	if o := get(ola, top.ID, ""); o.Display.Sort != "created" || fmt.Sprint(o.ids()) != fmt.Sprint([]int64{a, b}) {
		t.Fatalf("timeline: %+v %v", o.Display, o.ids())
	}
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.categories.full": 1}}, nil, 200)
	for _, v := range []string{"accordion", "tabs", "all"} {
		setDisplay(admin, top.ID, map[string]any{"view": v}, 200)
		if o := get(ola, top.ID, ""); len(o.Items) != 1 || o.Pages != 2 {
			t.Fatalf("%s: whole pages not limited: %+v", v, o)
		}
	}
	setDisplay(admin, top.ID, map[string]any{"view": "table"}, 200)
	if o := get(ola, top.ID, ""); len(o.Items) != 2 {
		t.Fatalf("table limited like whole pages: %+v", o)
	}
	cols := []string{}
	for i := 0; i < 13; i++ {
		cols = append(cols, fmt.Sprintf("k%d", i))
	}
	for _, bad := range []map[string]any{{"view": "timeline", "date": "birthday"}, {"view": "table", "columns": []string{"Bad Key"}}, {"view": "table", "columns": cols}} {
		setDisplay(admin, top.ID, bad, 400)
	}
	setDisplay(admin, top.ID, map[string]any{"view": "table", "columns": []string{"status", "status", "owner"}}, 200)
	if c := get(ola, top.ID, "").Display.Columns; fmt.Sprint(c) != "[status owner]" {
		t.Fatalf("columns: %v", c)
	}
	// a view for one block (the tree has no pages of subcategories)
	if code := ola.do("GET", fmt.Sprintf("/api/v1/categories/%d/overview?view=bubbles", top.ID), nil, nil); code != 400 {
		t.Fatalf("bad view: %d", code)
	}
	// readers without the right
	if code := ola.do("GET", fmt.Sprintf("/api/v1/categories/%d/overview", secret.ID), nil, nil); code != 404 && code != 403 {
		t.Fatalf("invisible category: %d", code)
	}
	if code := e.client().do("GET", fmt.Sprintf("/api/v1/categories/%d/overview", top.ID), nil, nil); code != 401 {
		t.Fatalf("guest: %d", code)
	}
}

// TestElementBatch covers the batch of pages (used by the blocks that show
// pages): in the order asked for, invisible ones left out, at most
// core.categories.full at once.
func TestElementBatch(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var c, other cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Team"}}, &c, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Board"}}, &other, 201)
	var u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "kai", "password": "Kai-Passw0rd!xy"}, &u, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "user", "subject_id": u.ID, "permissions": 1, "inherit": true}, nil, 201)
	kai := e.client()
	kai.login("kai", "Kai-Passw0rd!xy")
	mk := func(cid int64, title string) int64 {
		var el elem
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": cid, "type": "core.html", "title": title, "body": map[string]any{"format": "markdown", "source": title}}, &el, 201)
		return el.ID
	}
	welcome, contact, board := mk(c.ID, "Welcome"), mk(c.ID, "Contact"), mk(other.ID, "Board minutes")
	var batch struct {
		Items []elem `json:"items"`
	}
	kai.must("GET", fmt.Sprintf("/api/v1/elements/batch?ids=%d,%d,%d", contact, board, welcome), nil, &batch, 200)
	if len(batch.Items) != 2 || batch.Items[0].ID != contact || batch.Items[1].ID != welcome || batch.Items[1].HTML == "" {
		t.Fatalf("batch: %+v", batch.Items)
	}
	if code := kai.do("GET", "/api/v1/elements/batch?ids=1,x", nil, nil); code != 400 {
		t.Fatalf("bad ids: %d", code)
	}
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.categories.full": 2}}, nil, 200)
	if code := kai.do("GET", fmt.Sprintf("/api/v1/elements/batch?ids=%d,%d,%d", contact, board, welcome), nil, nil); code != 400 {
		t.Fatalf("more ids than core.categories.full: %d", code)
	}
}

func contains(ids []int64, id int64) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

func longText() string {
	s := ""
	for i := 0; i < 60; i++ {
		s += "word "
	}
	return s
}
