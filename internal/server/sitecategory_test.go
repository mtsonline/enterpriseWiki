package server_test

import (
	"fmt"
	"testing"
)

// TestSiteCategory: the category "Website" (category 0, decisions of the
// project owner, 01.12.2026) exists in every wiki, beside the tree. It
// cannot be deleted, moved, copied, archived, shown or made a space. For
// permissions it is the root above the tree: its rules apply to every
// category without rules on its path, never to one with rules of its own;
// whoever manages it manages every category, those with rules of their own
// too (decision of the project owner, 02.12.2026: category 0 is the global
// management). Pages can be in it like in any category.
func TestSiteCategory(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	type cat struct {
		ID       int64  `json:"id"`
		Site     bool   `json:"site"`
		Hidden   bool   `json:"hidden"`
		ParentID *int64 `json:"parent_id"`
	}
	getSite := func() cat {
		t.Helper()
		var out struct {
			Category cat `json:"category"`
		}
		admin.must("GET", "/api/v1/categories/0", nil, &out, 200)
		return out.Category
	}
	site := getSite()
	if site.ID != 0 || !site.Site || !site.Hidden || site.ParentID != nil {
		t.Fatalf("the category Website: %+v", site)
	}
	// beside the tree: not among the top level, not in the tree
	// also not with the hidden categories (folders for media and the like)
	for _, path := range []string{"/api/v1/categories", "/api/v1/categories?hidden=1"} {
		var top []cat
		admin.must("GET", path, nil, &top, 200)
		for _, c := range top {
			if c.ID == 0 {
				t.Fatalf("the category Website is listed at the top level (%s)", path)
			}
		}
	}
	var tree []struct {
		ID int64 `json:"id"`
	}
	admin.must("GET", "/api/v1/categories/tree", nil, &tree, 200)
	for _, n := range tree {
		if n.ID == 0 {
			t.Fatal("the category Website is in the tree")
		}
	}

	// protected
	var open, closed cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed"}}, &closed, 201)
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"DELETE", "/api/v1/categories/0", nil},
		{"POST", "/api/v1/categories/0/move", map[string]any{"parent_id": open.ID}},
		{"POST", "/api/v1/categories/0/duplicate", map[string]any{}},
		{"POST", "/api/v1/categories/0/archive", map[string]any{"archived": true}},
		{"PUT", "/api/v1/categories/0/template", map[string]any{"offered": true}},
		{"PUT", "/api/v1/categories/0", map[string]any{"titles": map[string]string{"en": "Website"}, "hidden": false}},
		{"POST", "/api/v1/categories/0/reorder", map[string]any{"order": []int64{0, open.ID, closed.ID}}},
	} {
		if code := admin.do(tc.method, tc.path, tc.body, nil); code != 400 {
			t.Fatalf("%s %s: %d, want 400", tc.method, tc.path, code)
		}
	}
	site = getSite()
	if !site.Site || !site.Hidden {
		t.Fatalf("the category Website changed: %+v", site)
	}

	// people
	users := map[string]int64{}
	clients := map[string]*client{}
	for _, n := range []string{"wen", "mia", "ole"} {
		var u struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": "Passw0rd!Passw0rd", "email": n + "@example.com"}, &u, 201)
		users[n] = u.ID
		clients[n] = e.client()
		clients[n].login(n, "Passw0rd!Passw0rd")
	}
	wen, mia, ole := clients["wen"], clients["mia"], clients["ole"]
	sees := func(c *client, id int64) bool {
		return c.do("GET", fmt.Sprintf("/api/v1/categories/%d", id), nil, nil) == 200
	}
	// by default signed-in people may view the category Website (the basic
	// setting of the whole wiki, decision of the project owner, 02.12.2026);
	// guests not
	var siteACL struct {
		Own []struct {
			ID          int64  `json:"id"`
			SubjectType string `json:"subject_type"`
			Permissions int    `json:"permissions"`
		} `json:"own"`
	}
	admin.must("GET", "/api/v1/categories/0/acl", nil, &siteACL, 200)
	if len(siteACL.Own) != 1 || siteACL.Own[0].SubjectType != "authenticated" || siteACL.Own[0].Permissions != 1 {
		t.Fatalf("the default rules of the Website: %+v", siteACL.Own)
	}
	if !sees(wen, 0) {
		t.Fatal("a signed-in person does not see the category Website by default")
	}
	if sees(e.client(), 0) {
		t.Fatal("a guest sees the category Website by default")
	}
	// for the checks below: the Website without rules, so only the
	// administration sees it
	admin.must("DELETE", fmt.Sprintf("/api/v1/acl/%d", siteACL.Own[0].ID), nil, nil, 204)
	if sees(wen, 0) {
		t.Fatal("a person sees the category Website without a rule")
	}
	// "Closed" has rules of its own (only mia); "Open" and its subcategory none
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", closed.ID), map[string]any{"subject_type": "user", "subject_id": users["mia"], "permissions": 1}, nil, 201)
	var sub cat
	admin.must("POST", "/api/v1/categories", map[string]any{"parent_id": open.ID, "titles": map[string]string{"en": "Open sub"}}, &sub, 201)
	// a new top-level category gets a rule for its creator: "Open" loses it,
	// so it has no rules at all
	var openACL struct {
		Own []struct {
			ID int64 `json:"id"`
		} `json:"own"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), nil, &openACL, 200)
	for _, r := range openACL.Own {
		admin.must("DELETE", fmt.Sprintf("/api/v1/acl/%d", r.ID), nil, nil, 204)
	}
	if sees(wen, open.ID) || sees(wen, sub.ID) {
		t.Fatal("setup: wen sees a category without any rule")
	}
	// the placement of the website: before, only with the settings permission
	sitePl := func(c *client, pls []map[string]any) int {
		return c.do("PUT", "/api/v1/placements/site", map[string]any{"placements": pls}, nil)
	}
	if code := sitePl(wen, []map[string]any{}); code != 403 {
		t.Fatalf("wen arranges the website without managing category 0: %d", code)
	}
	// the administration sets a tile of the dashboard
	tile := map[string]any{"block": "core.dash.recent", "position": "dashboard-1", "sort": 0, "required": false}
	admin.must("PUT", "/api/v1/placements/site", map[string]any{"placements": []map[string]any{tile}}, nil, 200)
	// top-level categories: only for the administration of categories and
	// the managers of the Website
	if code := wen.do("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Wen top"}}, nil); code != 403 {
		t.Fatalf("wen creates a top-level category without managing the Website: %d", code)
	}
	// wen manages the Website: every category, "Closed" with rules of its own too
	admin.must("POST", "/api/v1/categories/0/acl", map[string]any{"subject_type": "user", "subject_id": users["wen"], "permissions": 1 | 16}, nil, 201)
	// category 0 is the general level: its manager arranges the whole
	// website (decision of the project owner, 02.12.2026), required blocks
	// too; the tiles of the dashboard stay with the settings permission, and
	// so does copying the placements of every level to another template
	wen.must("GET", "/api/v1/placements/site", nil, nil, 200)
	if code := sitePl(wen, []map[string]any{tile, {"block": "core.search", "position": "footer", "sort": 10, "required": true}}); code != 200 {
		t.Fatalf("the manager of category 0 cannot arrange the website: %d", code)
	}
	if code := sitePl(wen, []map[string]any{{"block": "core.search", "position": "footer", "sort": 10}}); code != 403 {
		t.Fatalf("the manager of category 0 removes a tile of the dashboard: %d", code)
	}
	if code := sitePl(wen, []map[string]any{tile, {"block": "core.dash.tasks", "position": "dashboard-1", "sort": 1}, {"block": "core.search", "position": "footer"}}); code != 403 {
		t.Fatalf("the manager of category 0 adds a tile of the dashboard: %d", code)
	}
	if code := wen.do("POST", "/api/v1/placements/copy", map[string]any{"from": "theme.wiki", "to": "theme.cms"}, nil); code != 403 {
		t.Fatalf("the manager of category 0 copies the placements of every level: %d", code)
	}
	if code := sitePl(mia, []map[string]any{}); code != 403 {
		t.Fatalf("mia arranges the website: %d", code)
	}
	if !sees(wen, 0) || !sees(wen, open.ID) || !sees(wen, sub.ID) || !sees(wen, closed.ID) {
		t.Fatal("the manager of the Website does not see every category")
	}
	wen.must("GET", fmt.Sprintf("/api/v1/categories/%d/acl", closed.ID), nil, nil, 200)
	wen.must("GET", fmt.Sprintf("/api/v1/categories/%d/acl", sub.ID), nil, nil, 200)
	// … and so the top level: a new top-level category (the general
	// management, like the administration of categories)
	var top struct {
		ID int64 `json:"id"`
	}
	wen.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Wen top"}}, &top, 201)
	wen.must("DELETE", fmt.Sprintf("/api/v1/categories/%d", top.ID), nil, nil, 204)
	if code := mia.do("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Mia top"}}, nil); code != 403 {
		t.Fatalf("mia creates a top-level category: %d", code)
	}
	// ole may only view the Website: that applies to every category without
	// rules, never to "Closed"
	admin.must("POST", "/api/v1/categories/0/acl", map[string]any{"subject_type": "user", "subject_id": users["ole"], "permissions": 1}, nil, 201)
	if !sees(ole, 0) || !sees(ole, open.ID) || !sees(ole, sub.ID) {
		t.Fatal("the rules of the Website do not apply to the categories without rules")
	}
	if sees(ole, closed.ID) {
		t.Fatal("the rules of the Website open a category with rules of its own")
	}
	// a rule of its own on "Open" (for mia) takes it and its subcategory out
	// of the rules of the Website – not out of the hands of its manager
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": users["mia"], "permissions": 1}, nil, 201)
	if sees(ole, open.ID) || sees(ole, sub.ID) {
		t.Fatal("the rules of the Website still apply below a category with rules of its own")
	}
	if !sees(wen, open.ID) || !sees(wen, sub.ID) {
		t.Fatal("the manager of the Website lost a category with rules of its own")
	}
	if !sees(mia, sub.ID) || sees(mia, 0) {
		t.Fatal("mia: the rules of Open apply below it; the Website stays closed to her")
	}
	// external search indexes keep who may view a page: a rule of the
	// Website sends the pages of the whole tree again
	var inClosed struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": closed.ID, "type": "core.html", "title": "Closed page", "body": htmlBody("<p>x</p>")}, &inClosed, 201)
	var before, after int64
	if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM search_changes WHERE element_id=$1`, inClosed.ID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	var all struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories/0/acl", map[string]any{"subject_type": "authenticated", "permissions": 1}, &all, 201)
	if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM search_changes WHERE element_id=$1`, inClosed.ID).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after <= before {
		t.Fatal("a rule of the Website does not send the pages of the tree to the search index again")
	}
	admin.must("DELETE", fmt.Sprintf("/api/v1/acl/%d", all.ID), nil, nil, 204)

	// a page in the Website, seen through its rules
	var page struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": 0, "type": "core.html", "title": "Footer", "body": htmlBody("<p>Imprint</p>")}, &page, 201)
	wen.must("GET", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, nil, 200)
	if code := mia.do("GET", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, nil); code != 404 {
		t.Fatalf("mia sees a page of the Website: %d", code)
	}
}
