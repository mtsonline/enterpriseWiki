package server_test

import (
	"fmt"
	"slices"
	"testing"
)

// TestDeleteOwnPages: core.elements.delete_own lets a person put the pages
// they created in the trash (and take them back out) without the permission
// to delete; never pages of others, never for good.
func TestDeleteOwnPages(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Notes"}}, &c, 201)
	pw := "Passw0rd!Passw0rd"
	ids := map[string]int64{}
	for _, n := range []string{"rita", "sam"} {
		var u struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": pw, "display_name": n, "email": n + "@example.com"}, &u, 201)
		ids[n] = u.ID
	}
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "user", "subject_id": ids["rita"], "permissions": 1 | 2 | 4,
		"actions": []string{"core.elements.delete_own"}}, nil, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "user", "subject_id": ids["sam"], "permissions": 1 | 2 | 4}, nil, 201)
	rita, sam := e.client(), e.client()
	rita.login("rita", pw)
	sam.login("sam", pw)
	page := func(cl *client, title string) int64 {
		var el elem
		cl.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": title, "body": htmlBody("<p>x</p>")}, &el, 201)
		return el.ID
	}
	own, others, samsOwn := page(rita, "Mine"), page(admin, "Others"), page(sam, "Sam's")
	// the page tells the interface that she may delete it (the button)
	var got struct {
		Permissions []string `json:"permissions"`
	}
	rita.must("GET", fmt.Sprintf("/api/v1/elements/%d", own), nil, &got, 200)
	if !slices.Contains(got.Permissions, "delete") {
		t.Fatalf("own page without delete: %v", got.Permissions)
	}
	rita.must("GET", fmt.Sprintf("/api/v1/elements/%d", others), nil, &got, 200)
	if slices.Contains(got.Permissions, "delete") {
		t.Fatalf("page of another with delete: %v", got.Permissions)
	}
	if code := rita.do("DELETE", fmt.Sprintf("/api/v1/elements/%d", others), nil, nil); code != 403 {
		t.Fatalf("deleting a page of another: %d", code)
	}
	if code := sam.do("DELETE", fmt.Sprintf("/api/v1/elements/%d", samsOwn), nil, nil); code != 403 {
		t.Fatalf("deleting the own page without the permission: %d", code)
	}
	rita.must("DELETE", fmt.Sprintf("/api/v1/elements/%d", own), nil, nil, 204)
	// in her trash; she may restore it, but not delete it for good
	var trash []struct {
		ID int64 `json:"id"`
	}
	rita.must("GET", "/api/v1/trash", nil, &trash, 200)
	if !slices.ContainsFunc(trash, func(it struct {
		ID int64 `json:"id"`
	}) bool {
		return it.ID == own
	}) {
		t.Fatalf("own page not in the trash: %+v", trash)
	}
	if code := rita.do("DELETE", fmt.Sprintf("/api/v1/trash/element/%d", own), nil, nil); code != 403 {
		t.Fatalf("purging the own page: %d", code)
	}
	rita.must("POST", fmt.Sprintf("/api/v1/trash/element/%d/restore", own), nil, nil, 204)
	// a permission of categories and pages alike: on the page it works too
	admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl", samsOwn), map[string]any{"subject_type": "user", "subject_id": ids["sam"], "permissions": 1 | 2,
		"actions": []string{"core.elements.delete_own"}}, nil, 201)
	sam.must("DELETE", fmt.Sprintf("/api/v1/elements/%d", samsOwn), nil, nil, 204)
}

// TestCreateTopCategories: core.categories.create_top lets a person create
// top-level categories (managing what they created), but not manage the top
// level otherwise: no moving a category to the top.
func TestCreateTopCategories(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	pw := "Passw0rd!Passw0rd"
	var role, u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Founders", "permissions": []string{"core.categories.create_top"}}, &role, 201)
	for _, n := range []string{"rita", "sam"} {
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": pw, "display_name": n, "email": n + "@example.com"}, &u, 201)
		if n == "rita" {
			admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"roles": []int64{role.ID}}, nil, 200)
		}
	}
	rita, sam := e.client(), e.client()
	rita.login("rita", pw)
	sam.login("sam", pw)
	if code := sam.do("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Nope"}}, nil); code != 403 {
		t.Fatalf("top-level category without the permission: %d", code)
	}
	var top, sub cat
	rita.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Rita's space"}}, &top, 201)
	// she manages what she created: a subcategory below it
	rita.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Inner"}, "parent_id": top.ID}, &sub, 201)
	// but arranging the top level stays with who manages it
	if code := rita.do("POST", fmt.Sprintf("/api/v1/categories/%d/move", sub.ID), map[string]any{"parent_id": 0}, nil); code != 403 {
		t.Fatalf("moving a category to the top level: %d", code)
	}
}

// TestPresetsAreSingleRights: every right of the templates Reader, Editor
// and Manager also exists on its own (decision of the project owner,
// 04.12.2026): each core bit and each named permission of a template can be
// given alone, and the rule then holds exactly it. A right that would only
// come with a template makes this test fail.
func TestPresetsAreSingleRights(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var catalog struct {
		Permissions []struct {
			Key   string `json:"key"`
			Scope string `json:"scope"`
		} `json:"permissions"`
		Presets map[string]struct {
			Permissions int      `json:"permissions"`
			Actions     []string `json:"actions"`
		} `json:"presets"`
	}
	admin.must("GET", "/api/v1/permissions", nil, &catalog, 200)
	declared := map[string]string{}
	for _, d := range catalog.Permissions {
		declared[d.Key] = d.Scope
	}
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Single"}}, &c, 201)
	var u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "single", "password": "Passw0rd!Passw0rd", "display_name": "Single", "email": "single@example.com"}, &u, 201)
	type rule struct {
		ID          int64    `json:"id"`
		Permissions int      `json:"permissions"`
		Actions     []string `json:"actions"`
		Effective   int      `json:"effective"`
		EffActions  []string `json:"effective_actions"`
	}
	alone := func(bits int, actions []string) rule {
		t.Helper()
		var r rule
		admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "user", "subject_id": u.ID,
			"permissions": bits, "actions": actions}, &r, 201)
		var rules struct {
			Own []rule `json:"own"`
		}
		admin.must("GET", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), nil, &rules, 200)
		for _, x := range rules.Own {
			if x.ID == r.ID {
				r = x
			}
		}
		admin.must("DELETE", fmt.Sprintf("/api/v1/acl/%d", r.ID), nil, nil, 204)
		return r
	}
	seen := map[string]bool{}
	for _, name := range []string{"reader", "editor", "manager"} {
		p, ok := catalog.Presets[name]
		if !ok || p.Permissions == 0 {
			t.Fatalf("template %s missing: %+v", name, catalog.Presets)
		}
		for bit := 1; bit <= p.Permissions; bit <<= 1 {
			if p.Permissions&bit == 0 || seen[fmt.Sprint(bit)] {
				continue
			}
			seen[fmt.Sprint(bit)] = true
			if r := alone(1|bit, []string{}); r.Permissions != 1|bit || len(r.Actions) != 0 || r.Effective != 1|bit {
				t.Fatalf("template %s: the bit %d alone gave %+v", name, bit, r)
			}
		}
		for _, a := range p.Actions {
			if seen[a] {
				continue
			}
			seen[a] = true
			if declared[a] != "category" {
				t.Fatalf("template %s: %s is not a declared permission of categories", name, a)
			}
			if r := alone(1, []string{a}); r.Permissions != 1 || !slices.Equal(r.Actions, []string{a}) || !slices.Equal(r.EffActions, []string{a}) {
				t.Fatalf("template %s: %s alone gave %+v", name, a, r)
			}
		}
	}
	// the single permissions of comments are among them
	for _, a := range []string{"core.comments.read", "core.comments.write", "core.comments.edit_own", "core.comments.delete_own"} {
		if !slices.Contains(catalog.Presets["reader"].Actions, a) {
			t.Fatalf("template reader without %s", a)
		}
	}
}

// filing are the single permissions of files in the template Editor (rules
// of tests that change files give them along with the core bits).
var filing = []string{"core.files.add", "core.files.edit", "core.files.delete"}

// TestFilePermissions: adding, changing and deleting files are single
// permissions (core.files.add, .edit, .delete), not part of editing pages:
// in the media library and for pages of the type file.
func TestFilePermissions(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Files"}}, &c, 201)
	pw := "Passw0rd!Passw0rd"
	clients := map[string]*client{}
	// text edits pages only; adder, changer and remover have one file right each
	for n, acts := range map[string][]string{"text": {}, "adder": {"core.files.add"}, "changer": {"core.files.edit"}, "remover": {"core.files.delete"}} {
		var u struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": pw, "display_name": n, "email": n + "@example.com"}, &u, 201)
		admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "user", "subject_id": u.ID,
			"permissions": 1 | 2 | 4 | 8, "actions": acts}, nil, 201)
		clients[n] = e.client()
		clients[n].login(n, pw)
	}
	meta := map[string]any{"category_id": c.ID, "title": "Plan"}
	if code, _ := clients["text"].uploadMedium(t, "/api/v1/media", meta, "plan.png", testPNG(20, 20)); code != 403 {
		t.Fatalf("upload by editing pages alone: %d", code)
	}
	code, m := clients["adder"].uploadMedium(t, "/api/v1/media", meta, "plan.png", testPNG(20, 20))
	if code != 201 {
		t.Fatalf("upload with core.files.add: %d", code)
	}
	path := fmt.Sprintf("/api/v1/media/%d", m.ID)
	for _, n := range []string{"text", "adder", "remover"} {
		if code := clients[n].do("PATCH", path, map[string]any{"title": "x"}, nil); code != 403 {
			t.Fatalf("%s changes a file without core.files.edit: %d", n, code)
		}
	}
	clients["changer"].must("PATCH", path, map[string]any{"title": "Plan 2"}, nil, 200)
	for _, n := range []string{"text", "adder", "changer"} {
		if code := clients[n].do("DELETE", path, nil, nil); code != 403 {
			t.Fatalf("%s deletes a file without core.files.delete: %d", n, code)
		}
	}
	var got mediumResp
	clients["remover"].must("GET", path, nil, &got, 200)
	if !slices.Contains(got.Permissions, "delete") || slices.Contains(got.Permissions, "edit") {
		t.Fatalf("rights of the remover: %v", got.Permissions)
	}
	clients["remover"].must("DELETE", path, nil, nil, 204)

	// pages of the type file
	_, f1 := clients["text"].upload(t, "a.pdf", MinimalPDF("first"))
	_, f2 := clients["text"].upload(t, "b.pdf", MinimalPDF("second"))
	body := func(h string) map[string]any {
		return map[string]any{"file": map[string]string{"hash": h, "name": "a.pdf"}, "description": "d"}
	}
	newPage := map[string]any{"category_id": c.ID, "type": "core.attachment", "title": "Report", "body": body(f1.Hash)}
	if code := clients["text"].do("POST", "/api/v1/elements", newPage, nil); code != 403 {
		t.Fatalf("file page by editing pages alone: %d", code)
	}
	var el elem
	clients["adder"].must("POST", "/api/v1/elements", newPage, &el, 201)
	save := func(cl *client, h, desc string) int {
		var cur struct {
			Rev int `json:"rev"`
		}
		admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", el.ID), nil, &cur, 200)
		b := body(h)
		b["description"] = desc
		return cl.do("PUT", fmt.Sprintf("/api/v1/elements/%d", el.ID), map[string]any{"lang": "en", "title": "Report", "body": b, "base_rev": cur.Rev}, nil)
	}
	// the description is text; another file needs core.files.edit
	if code := save(clients["text"], f1.Hash, "new text"); code != 200 {
		t.Fatalf("changing the description: %d", code)
	}
	if code := save(clients["text"], f2.Hash, "new text"); code != 403 {
		t.Fatalf("another file without core.files.edit: %d", code)
	}
	if code := save(clients["changer"], f2.Hash, "new text"); code != 200 {
		t.Fatalf("another file with core.files.edit: %d", code)
	}
	if code := clients["text"].do("DELETE", fmt.Sprintf("/api/v1/elements/%d", el.ID), nil, nil); code != 403 {
		t.Fatalf("deleting a file page without core.files.delete: %d", code)
	}
	clients["remover"].must("DELETE", fmt.Sprintf("/api/v1/elements/%d", el.ID), nil, nil, 204)
}

// TestTopLevelRights: the top level in single global permissions – arrange,
// edit the settings and delete top-level categories – acting on the
// top-level categories only, never on the categories below them.
func TestTopLevelRights(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	pw := "Passw0rd!Passw0rd"
	clients := map[string]*client{}
	for n, key := range map[string]string{"arranger": "core.categories.arrange_top", "editor": "core.categories.settings_top", "remover": "core.categories.delete_top", "nobody": ""} {
		var u, role struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": pw, "display_name": n, "email": n + "@example.com"}, &u, 201)
		if key != "" {
			admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Top " + n, "permissions": []string{key}}, &role, 201)
			admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"roles": []int64{role.ID}}, nil, 200)
		}
		clients[n] = e.client()
		clients[n].login(n, pw)
	}
	var a, b, sub cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Alpha"}}, &a, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Beta"}}, &b, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Inner"}, "parent_id": a.ID}, &sub, 201)
	for _, c := range []int64{a.ID, b.ID} {
		admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c), map[string]any{"subject_type": "authenticated", "preset": "reader"}, nil, 201)
	}
	rename := func(cl *client, id int64, title string) int {
		return cl.do("PUT", fmt.Sprintf("/api/v1/categories/%d", id), map[string]any{"titles": map[string]string{"en": title}}, nil)
	}
	// arranging: order the top level and move a category there
	for _, n := range []string{"nobody", "editor", "remover"} {
		if code := clients[n].do("POST", "/api/v1/categories/0/reorder", map[string]any{"order": []int64{b.ID, a.ID}}, nil); code != 403 {
			t.Fatalf("%s orders the top level: %d", n, code)
		}
	}
	clients["arranger"].must("POST", "/api/v1/categories/0/reorder", map[string]any{"order": []int64{b.ID, a.ID}}, nil, 204)
	// settings of every top-level category, not those below
	for _, n := range []string{"nobody", "arranger", "remover"} {
		if code := rename(clients[n], b.ID, "x"); code != 403 {
			t.Fatalf("%s edits a top-level category: %d", n, code)
		}
	}
	if code := rename(clients["editor"], b.ID, "Beta 2"); code != 200 {
		t.Fatalf("editing a top-level category with settings_top: %d", code)
	}
	if code := rename(clients["editor"], sub.ID, "x"); code != 403 {
		t.Fatalf("settings_top edits a category below the top level: %d", code)
	}
	// deleting top-level categories and restoring them, not those below
	for _, n := range []string{"nobody", "arranger", "editor"} {
		if code := clients[n].do("DELETE", fmt.Sprintf("/api/v1/categories/%d", b.ID), nil, nil); code != 403 {
			t.Fatalf("%s deletes a top-level category: %d", n, code)
		}
	}
	if code := clients["remover"].do("DELETE", fmt.Sprintf("/api/v1/categories/%d", sub.ID), nil, nil); code != 403 {
		t.Fatalf("delete_top deletes a category below the top level: %d", code)
	}
	clients["remover"].must("DELETE", fmt.Sprintf("/api/v1/categories/%d", b.ID), nil, nil, 204)
	var trash []struct {
		ID int64 `json:"id"`
	}
	clients["remover"].must("GET", "/api/v1/trash", nil, &trash, 200)
	if len(trash) != 1 || trash[0].ID != b.ID {
		t.Fatalf("trash of the remover: %+v", trash)
	}
	clients["remover"].must("POST", fmt.Sprintf("/api/v1/trash/category/%d/restore", b.ID), nil, nil, 204)
	// the category administrator has all of them
	var me struct {
		User struct {
			Permissions []string `json:"permissions"`
		} `json:"user"`
	}
	var role struct {
		ID int64 `json:"id"`
	}
	var u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Cat admins", "permissions": []string{"core.categories.admin"}}, &role, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "catadmin", "password": pw, "display_name": "Cat", "email": "cat@example.com"}, &u, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"roles": []int64{role.ID}}, nil, 200)
	ca := e.client()
	ca.login("catadmin", pw)
	ca.must("GET", "/api/v1/auth/me", nil, &me, 200)
	for _, k := range []string{"core.categories.create_top", "core.categories.arrange_top", "core.categories.settings_top", "core.categories.delete_top"} {
		if !slices.Contains(me.User.Permissions, k) {
			t.Fatalf("category administrator without %s: %v", k, me.User.Permissions)
		}
	}
}

// TestGuestRights: rules for guests take the template guest or the single
// permissions marked for guests (reading comments), nothing that needs an
// account; guests read comments only with that permission.
func TestGuestRights(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &c, 201)
	var el elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Hello", "body": htmlBody("<p>x</p>")}, &el, 201)
	comments := fmt.Sprintf("/api/v1/x/core.comments/elements/%d/comments", el.ID)
	admin.must("POST", comments, map[string]any{"body": "Hi"}, nil, 201)
	rules := fmt.Sprintf("/api/v1/categories/%d/acl", c.ID)
	// never what needs an account (writing comments is for guests, with approval)
	for _, acts := range [][]string{{"core.comments.edit_own"}, {"core.comments.delete_own"}, {"core.files.add"}} {
		if code := admin.do("POST", rules, map[string]any{"subject_type": "guest", "permissions": 1, "actions": acts}, nil); code != 400 {
			t.Fatalf("guest rule with %v: %d", acts, code)
		}
	}
	if code := admin.do("POST", rules, map[string]any{"subject_type": "guest", "preset": "reader"}, nil); code != 400 {
		t.Fatalf("guest rule with the template reader: %d", code)
	}
	guest := e.client()
	var list struct {
		Comments []struct {
			ID int64 `json:"id"`
		} `json:"comments"`
		CanRead bool `json:"can_read"`
	}
	// view only: the page, not its comments
	var only struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", rules, map[string]any{"subject_type": "guest", "permissions": 1}, &only, 201)
	guest.must("GET", comments, nil, &list, 200)
	if list.CanRead || len(list.Comments) != 0 {
		t.Fatalf("guest reads comments with view only: %+v", list)
	}
	admin.must("DELETE", fmt.Sprintf("/api/v1/acl/%d", only.ID), nil, nil, 204)
	// the template guest: view and reading comments
	var r struct {
		Actions []string `json:"actions"`
	}
	admin.must("POST", rules, map[string]any{"subject_type": "guest", "preset": "guest"}, &r, 201)
	if !slices.Equal(r.Actions, []string{"core.comments.read"}) {
		t.Fatalf("template guest: %v", r.Actions)
	}
	guest.must("GET", comments, nil, &list, 200)
	if !list.CanRead || len(list.Comments) != 1 {
		t.Fatalf("guest with the template guest: %+v", list)
	}
	// internal and above: nothing for guests, whatever the rules say
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d", c.ID), map[string]any{"classification": 1}, nil, 200)
	if code := guest.do("GET", comments, nil, nil); code != 404 && code != 401 {
		t.Fatalf("guest reads comments of an internal page: %d", code)
	}
}

// TestInstanceSingleRights: the permissions of a blog (and the same for
// FAQ and calendar) given alone: writing new posts, changing or deleting
// one's own, changing or deleting all of them – each without the others.
func TestInstanceSingleRights(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var home, blog elem
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "News"}}, &home, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": home.ID, "type": "content.blog", "title": "Blog", "body": map[string]any{"category_id": home.ID, "recursive": true}}, &blog, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", home.ID), map[string]any{"subject_type": "authenticated", "permissions": 1}, nil, 201)
	pw := "Passw0rd!Passw0rd"
	grants := map[string][]string{
		"writer":  {"content.blog.write"},
		"owner":   {"content.blog.write", "content.blog.edit_own", "content.blog.delete_own"},
		"changer": {"content.blog.edit"},
		"remover": {"content.blog.delete"},
	}
	var rules []map[string]any
	clients := map[string]*client{}
	for n, acts := range grants {
		var u struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": pw, "display_name": n, "email": n + "@example.com"}, &u, 201)
		rules = append(rules, map[string]any{"subject_type": "user", "subject_id": u.ID, "actions": acts})
		clients[n] = e.client()
		clients[n].login(n, pw)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d/rights", blog.ID), map[string]any{"rules": rules}, nil, 200)
	post := func(cl *client) int64 {
		t.Helper()
		var x elem
		cl.must("POST", "/api/v1/elements", map[string]any{"via": blog.ID, "category_id": home.ID, "type": "core.html", "title": "Post", "body": htmlBody("<p>p</p>")}, &x, 201)
		return x.ID
	}
	save := func(cl *client, id int64) int {
		return cl.do("PUT", fmt.Sprintf("/api/v1/elements/%d", id), map[string]any{"title": "Changed", "body": htmlBody("<p>c</p>")}, nil)
	}
	del := func(cl *client, id int64) int {
		return cl.do("DELETE", fmt.Sprintf("/api/v1/elements/%d", id), nil, nil)
	}
	// the blog offers "New post" to who may write, only to them
	canCreate := func(cl *client) bool {
		t.Helper()
		var v struct {
			Info struct {
				CanCreate bool `json:"can_create"`
			} `json:"info"`
		}
		cl.must("GET", fmt.Sprintf("/api/v1/x/content.blog/elements/%d/posts", blog.ID), nil, &v, 200)
		return v.Info.CanCreate
	}
	if !canCreate(clients["writer"]) || canCreate(clients["changer"]) || canCreate(clients["remover"]) {
		t.Fatal("the blog offers new posts to the wrong people")
	}
	// writing alone: a new post, but not changing or deleting it afterwards
	w := post(clients["writer"])
	if save(clients["writer"], w) != 403 || del(clients["writer"], w) != 403 {
		t.Fatal("writing alone changes or deletes the own post")
	}
	for _, n := range []string{"changer", "remover"} {
		if code := clients[n].do("POST", "/api/v1/elements", map[string]any{"via": blog.ID, "category_id": home.ID, "type": "core.html", "title": "x"}, nil); code != 403 {
			t.Fatalf("%s writes a post without the permission: %d", n, code)
		}
	}
	// the own ones: the owner's post, never the writer's
	o := post(clients["owner"])
	if save(clients["owner"], w) != 403 || del(clients["owner"], w) != 403 {
		t.Fatal("changing or deleting one's own reaches the posts of others")
	}
	if code := save(clients["owner"], o); code != 200 {
		t.Fatalf("changing the own post: %d", code)
	}
	// all of them: changing without deleting, deleting without changing
	if save(clients["changer"], w) != 200 || del(clients["changer"], w) != 403 {
		t.Fatal("changing all posts: wrong")
	}
	if save(clients["remover"], o) != 403 || del(clients["remover"], w) != 204 {
		t.Fatal("deleting all posts: wrong")
	}
	if code := del(clients["owner"], o); code != 204 {
		t.Fatalf("deleting the own post: %d", code)
	}
}
