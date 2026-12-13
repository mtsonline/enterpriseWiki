package server_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// TestCategoryGroups: whoever manages the members of a category creates
// groups there and fills them; a group counts only in its scope; publishing
// it for the site needs core.groups.publish; the administration routes leave
// it to its category; it never has roles (decision of the owner of
// 04.12.2026).
func TestCategoryGroups(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var mkt, camp, fin cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Marketing"}}, &mkt, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"parent_id": mkt.ID, "titles": map[string]string{"en": "Campaigns"}}, &camp, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Finance"}}, &fin, 201)
	pw := "Passw0rd!Passw0rd"
	ids := map[string]int64{}
	for _, n := range []string{"mia", "bob", "eve"} {
		var u struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": pw, "display_name": n, "email": n + "@example.com"}, &u, 201)
		ids[n] = u.ID
	}
	// mia: the part members of Marketing (with view); she may list everybody
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", mkt.ID), map[string]any{"subject_type": "user", "subject_id": ids["mia"], "permissions": 1,
		"actions": []string{"core.categories.members"}}, nil, 201)
	var role struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Finders", "permissions": []string{"core.users.list_all"}}, &role, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", ids["mia"]), map[string]any{"roles": []int64{role.ID}}, nil, 200)
	mia, bob, eve := e.client(), e.client(), e.client()
	mia.login("mia", pw)
	bob.login("bob", pw)
	eve.login("eve", pw)

	type group struct {
		ID      int64  `json:"id"`
		Name    string `json:"name"`
		Scope   string `json:"scope"`
		Members []struct {
			ID int64 `json:"id"`
		} `json:"members"`
	}
	var g group
	mia.must("POST", fmt.Sprintf("/api/v1/categories/%d/groups", mkt.ID), map[string]any{"name": "Editors"}, &g, 201)
	if g.Scope != "category" {
		t.Fatalf("default scope: %+v", g)
	}
	// the same name twice, the separator, publishing without the permission,
	// a category without the part
	mia.must("POST", fmt.Sprintf("/api/v1/categories/%d/groups", mkt.ID), map[string]any{"name": "editors"}, nil, 409)
	mia.must("POST", fmt.Sprintf("/api/v1/categories/%d/groups", mkt.ID), map[string]any{"name": "A / B"}, nil, 400)
	mia.must("POST", fmt.Sprintf("/api/v1/categories/%d/groups", mkt.ID), map[string]any{"name": "All", "scope": "global"}, nil, 403)
	if code := mia.do("POST", fmt.Sprintf("/api/v1/categories/%d/groups", fin.ID), map[string]any{"name": "Editors"}, nil); code != 403 && code != 404 {
		t.Fatalf("group in a category without the part: %d", code)
	}
	if code := eve.do("PUT", fmt.Sprintf("/api/v1/category-groups/%d/members/%d", g.ID, ids["eve"]), nil, nil); code != 404 {
		t.Fatalf("eve changed the group: %d", code)
	}
	mia.must("PUT", fmt.Sprintf("/api/v1/category-groups/%d/members/%d", g.ID, ids["bob"]), nil, nil, 204)
	var list []group
	mia.must("GET", fmt.Sprintf("/api/v1/categories/%d/groups", mkt.ID), nil, &list, 200)
	if len(list) != 1 || len(list[0].Members) != 1 || list[0].Members[0].ID != ids["bob"] {
		t.Fatalf("members: %+v", list)
	}
	// the group counts in its category only
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", mkt.ID), map[string]any{"subject_type": "group", "subject_id": g.ID, "permissions": 1}, nil, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", camp.ID), map[string]any{"subject_type": "group", "subject_id": g.ID, "permissions": 1}, nil, 400)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", fin.ID), map[string]any{"subject_type": "group", "subject_id": g.ID, "permissions": 1}, nil, 400)
	bob.must("GET", fmt.Sprintf("/api/v1/categories/%d", mkt.ID), nil, nil, 200) // through the group
	if code := eve.do("GET", fmt.Sprintf("/api/v1/categories/%d", mkt.ID), nil, nil); code != 404 {
		t.Fatalf("eve sees Marketing: %d", code)
	}
	// rules below may name it once it applies below; narrowing is refused
	// while such a rule exists
	var usable []struct {
		ID int64 `json:"id"`
	}
	bob.must("GET", fmt.Sprintf("/api/v1/categories/%d/usable-groups", camp.ID), nil, &usable, 200)
	if len(usable) != 0 {
		t.Fatalf("usable below before subtree: %+v", usable)
	}
	mia.must("PUT", fmt.Sprintf("/api/v1/category-groups/%d", g.ID), map[string]any{"name": "Editors", "scope": "subtree"}, &g, 200)
	bob.must("GET", fmt.Sprintf("/api/v1/categories/%d/usable-groups", camp.ID), nil, &usable, 200)
	if len(usable) != 1 || usable[0].ID != g.ID {
		t.Fatalf("usable below: %+v", usable)
	}
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", camp.ID), map[string]any{"subject_type": "group", "subject_id": g.ID, "permissions": 1}, nil, 201)
	mia.must("PUT", fmt.Sprintf("/api/v1/category-groups/%d", g.ID), map[string]any{"name": "Editors", "scope": "category"}, nil, 409)
	// the administration leaves it to its category; no roles
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/groups/%d", g.ID), map[string]any{"name": "Editors", "roles": []int64{role.ID}}, nil, 409)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/groups/%d/members/%d", g.ID, ids["eve"]), nil, nil, 409)
	admin.must("DELETE", fmt.Sprintf("/api/v1/admin/groups/%d", g.ID), nil, nil, 409)
	if _, err := e.app.DB.Exec(t.Context(), `INSERT INTO group_roles(group_id, role_id) VALUES ($1,$2)`, g.ID, role.ID); err == nil {
		t.Fatal("the database gave a group of a category a role")
	}
	// a site group may not look like a group of a category
	admin.must("POST", "/api/v1/admin/groups", map[string]any{"name": "Marketing / Editors"}, nil, 400)
	// a name means the group of the site with that name, never a group of a
	// category with the same name (workflows, forms, watches name groups)
	var site struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/groups", map[string]any{"name": "Editors"}, &site, 201)
	var wa struct {
		SubjectID int64 `json:"subject_id"`
	}
	admin.must("POST", "/api/v1/admin/watch-assignments", map[string]any{"subject_type": "group", "subject_name": "Editors",
		"target_type": "category", "target_id": fin.ID}, &wa, 201)
	if wa.SubjectID != site.ID {
		t.Fatalf("the name Editors found group %d, the group of the site is %d", wa.SubjectID, site.ID)
	}
	// not published: not among the groups of the site, not for sharing elsewhere
	listed := func(c *client) bool {
		var list []struct {
			ID int64 `json:"id"`
		}
		c.must("GET", "/api/v1/groups", nil, &list, 200)
		return slices.ContainsFunc(list, func(x struct {
			ID int64 `json:"id"`
		}) bool {
			return x.ID == g.ID
		})
	}
	if listed(bob) {
		t.Fatal("a group of a category is listed for the site")
	}
	// published by who may: listed with its category, usable everywhere
	admin.must("PUT", fmt.Sprintf("/api/v1/category-groups/%d", g.ID), map[string]any{"name": "Editors", "scope": "global"}, &g, 200)
	if !listed(bob) {
		t.Fatal("a published group is not listed")
	}
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", fin.ID), map[string]any{"subject_type": "group", "subject_id": g.ID, "permissions": 1}, nil, 201)
	// taking it back needs the permission too
	mia.must("PUT", fmt.Sprintf("/api/v1/category-groups/%d", g.ID), map[string]any{"name": "Editors", "scope": "subtree"}, nil, 403)
	// removing a member takes the access away
	mia.must("DELETE", fmt.Sprintf("/api/v1/category-groups/%d/members/%d", g.ID, ids["bob"]), nil, nil, 204)
	if code := bob.do("GET", fmt.Sprintf("/api/v1/categories/%d", fin.ID), nil, nil); code != 404 {
		t.Fatalf("bob still sees Finance: %d", code)
	}
	// deleting the category for good takes its groups and their rules along
	admin.must("DELETE", fmt.Sprintf("/api/v1/categories/%d", mkt.ID), nil, nil, 204)
	admin.must("DELETE", fmt.Sprintf("/api/v1/trash/category/%d", mkt.ID), nil, nil, 204)
	var left int
	if err := e.app.DB.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM groups WHERE id=$1) + (SELECT count(*) FROM acl_rules WHERE subject_type='group' AND subject_id=$1)`, g.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("left after deleting the category: %d %v", left, err)
	}
}

// TestCategoryGroupNotForProviders: a sign-in provider finds its groups by
// name among the groups of the site only, never a group of a category with
// the same name.
func TestCategoryGroupNotForProviders(t *testing.T) {
	e := setup(t)
	idp := newFakeOIDC(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var mkt cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Marketing"}}, &mkt, 201)
	var g struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/groups", mkt.ID), map[string]any{"name": "Sales", "scope": "global"}, &g, 201)
	e.setPluginSettings(t, "auth.oidc", map[string]any{"name": "Company SSO", "issuer": idp.srv.URL, "client_id": "wiki", "client_secret": "s3cret",
		"keep_unmapped_groups": false, "group_mapping": map[string]any{"sales": "Sales"}})
	c := e.client()
	idp.login(t, e, c)
	var me meResp
	c.must("GET", "/api/v1/auth/me", nil, &me, 200)
	if me.User == nil || len(me.User.Groups) != 1 || me.User.Groups[0] == g.ID {
		t.Fatalf("groups of the provider: %+v (group of the category %d)", me.User, g.ID)
	}
	if names := groupNames(t, e, me.User.Groups); len(names) != 1 || names[0] != "Sales" {
		t.Fatalf("group names: %v", names)
	}
	var members int
	if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM user_groups WHERE group_id=$1`, g.ID).Scan(&members); err != nil || members != 0 {
		t.Fatalf("members of the group of the category: %d %v", members, err)
	}
}

// TestCategoryGroupsEverywhere: outside the rules a group of a category is
// used only where it applies too – sharing, assigned watches, workflows,
// team pages – and a step that changes memberships never changes it.
func TestCategoryGroupsEverywhere(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var mkt, fin cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Marketing"}}, &mkt, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Finance"}}, &fin, 201)
	var g struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/groups", mkt.ID), map[string]any{"name": "Editors"}, &g, 201)
	var inMkt, inFin elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": mkt.ID, "type": "core.html", "title": "Plan", "body": htmlBody("<p>x</p>")}, &inMkt, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": fin.ID, "type": "core.html", "title": "Budget", "body": htmlBody("<p>x</p>")}, &inFin, 201)
	// sharing
	admin.must("POST", "/api/v1/x/core.share/check", map[string]any{"target_type": "element", "target_id": inMkt.ID, "groups": []int64{g.ID}}, nil, 200)
	admin.must("POST", "/api/v1/x/core.share/check", map[string]any{"target_type": "element", "target_id": inFin.ID, "groups": []int64{g.ID}}, nil, 400)
	// assigned watches
	admin.must("POST", "/api/v1/admin/watch-assignments", map[string]any{"subject_type": "group", "subject_id": g.ID, "target_type": "category", "target_id": mkt.ID}, nil, 201)
	admin.must("POST", "/api/v1/admin/watch-assignments", map[string]any{"subject_type": "group", "subject_id": g.ID, "target_type": "element", "target_id": inFin.ID}, nil, 400)
	// workflows: as assignees where they apply, never in a step that changes memberships
	wf := func(cat int64, steps []map[string]any) int {
		return admin.do("POST", "/api/v1/elements", map[string]any{"category_id": cat, "type": "workflow.process", "title": "Flow",
			"body": map[string]any{"description": "", "fields": []any{}, "steps": steps}}, nil)
	}
	step := []map[string]any{
		{"id": "check", "name": "Check", "assignees": []map[string]string{{"type": "group", "value": fmt.Sprintf("#%d", g.ID)}},
			"actions": []map[string]any{{"id": "ok", "label": "OK", "next": "done"}}},
		{"id": "done", "name": "Done", "type": "end", "outcome": "success"}}
	if code := wf(mkt.ID, step); code != 201 {
		t.Fatalf("workflow in Marketing: %d", code)
	}
	if code := wf(fin.ID, step); code != 400 {
		t.Fatalf("workflow in Finance: %d", code)
	}
	member := []map[string]any{
		{"id": "join", "name": "Join", "type": "membership", "membership": map[string]any{"mode": "add", "group": g.ID, "user": "starter"}, "next": "done"},
		{"id": "done", "name": "Done", "type": "end", "outcome": "success"}}
	if code, res := admin.rawJSON("POST", "/api/v1/elements", map[string]any{"category_id": mkt.ID, "type": "workflow.process", "title": "Flow",
		"body": map[string]any{"description": "", "fields": []any{}, "steps": member}}); code != 400 || !strings.Contains(fmt.Sprint(res), "belongs to a category") {
		t.Fatalf("a step changes the members of a group of a category: %d %v", code, res)
	}
	// team pages
	team := func(cat int64) int {
		return admin.do("POST", "/api/v1/elements", map[string]any{"category_id": cat, "type": "content.team", "title": "Team",
			"body": map[string]any{"groups": []int64{g.ID}, "fields": []string{"job_title"}, "description": map[string]string{"format": "markdown", "source": ""}}}, nil)
	}
	if code := team(mkt.ID); code != 201 {
		t.Fatalf("team page in Marketing: %d", code)
	}
	if code := team(fin.ID); code != 400 {
		t.Fatalf("team page in Finance: %d", code)
	}
}
