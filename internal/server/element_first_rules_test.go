package server_test

import (
	"fmt"
	"testing"
)

// TestNewElementRules: a new element takes its first rules and the first
// permissions of its instance (the tabs of the editor when it creates an
// element, decision of the project owner, 03.12.2026). Own rules of a page
// need the permission to give rights there; instance permissions only
// what the creator may give; a refused rule creates nothing.
func TestNewElementRules(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	type idOnly struct {
		ID int64 `json:"id"`
	}
	var cat, ed, rd idOnly
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Team"}}, &cat, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "ed", "password": "Passw0rd!Passw0rd"}, &ed, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "rd", "password": "Passw0rd!Passw0rd"}, &rd, 201)
	acl := fmt.Sprintf("/api/v1/categories/%d/acl", cat.ID)
	// ed creates pages and blogs (create), rd reads
	admin.must("POST", acl, map[string]any{"subject_type": "user", "subject_id": ed.ID, "permissions": 1 | 2 | 4 | 8}, nil, 201)
	admin.must("POST", acl, map[string]any{"subject_type": "user", "subject_id": rd.ID, "permissions": 1}, nil, 201)
	edC, rdC := e.client(), e.client()
	edC.login("ed", "Passw0rd!Passw0rd")
	rdC.login("rd", "Passw0rd!Passw0rd")
	page := func(c *client, title string, extra map[string]any, want int) int64 {
		body := map[string]any{"category_id": cat.ID, "type": "core.html", "title": title, "body": map[string]string{"format": "html", "source": "<p>x</p>"}}
		for k, v := range extra {
			body[k] = v
		}
		var x idOnly
		c.must("POST", "/api/v1/elements", body, &x, want)
		return x.ID
	}

	// the administration: a page only rd may see (and the administration)
	only := page(admin, "Only rd", map[string]any{"rules": []map[string]any{{"subject_type": "user", "subject_name": "rd", "permissions": 1}}}, 201)
	rdC.must("GET", fmt.Sprintf("/api/v1/elements/%d", only), nil, nil, 200)
	if code := edC.do("GET", fmt.Sprintf("/api/v1/elements/%d", only), nil, nil); code != 404 {
		t.Fatalf("the rules of the new page let ed in: %d", code)
	}
	// rules that are refused create nothing
	var before int
	if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM elements`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	for _, rules := range [][]map[string]any{
		{{"subject_type": "guest", "permissions": 3}},                                                              // guests view only
		{{"subject_type": "authenticated", "permissions": 2}},                                                      // always with view
		{{"subject_type": "authenticated", "permissions": 1}, {"subject_type": "authenticated", "permissions": 3}}, // twice
	} {
		page(admin, "Refused", map[string]any{"rules": rules}, 400)
	}
	// ed may create pages but not give rights on them
	page(edC, "Ed's", map[string]any{"rules": []map[string]any{{"subject_type": "authenticated", "permissions": 1}}}, 403)
	var after int
	if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM elements`).Scan(&after); err != nil || after != before {
		t.Fatalf("refused requests created elements: %d → %d %v", before, after, err)
	}

	// a blog by ed with the first permissions of its instance: ed may give
	// "manage" (the creator's) and keeps it by listing themselves
	var blog idOnly
	edC.must("POST", "/api/v1/elements", map[string]any{"category_id": cat.ID, "type": "content.blog", "title": "News", "body": map[string]any{"category_id": cat.ID},
		"instance_rules": []map[string]any{
			{"subject_type": "user", "subject_id": ed.ID, "actions": []string{"content.blog.manage"}},
			{"subject_type": "authenticated", "actions": []string{"content.blog.manage"}},
		}}, &blog, 201)
	var rights struct {
		Rules []struct {
			SubjectType string   `json:"subject_type"`
			Actions     []string `json:"actions"`
		} `json:"rules"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d/rights", blog.ID), nil, &rights, 200)
	if len(rights.Rules) != 2 {
		t.Fatalf("first instance rules: %+v", rights.Rules)
	}
	// a permission ed does not have: refused
	if code := edC.do("POST", "/api/v1/elements", map[string]any{"category_id": cat.ID, "type": "content.blog", "title": "News 2", "body": map[string]any{"category_id": cat.ID},
		"instance_rules": []map[string]any{{"subject_type": "authenticated", "actions": []string{"content.blog.admin"}}}}, nil); code != 403 {
		t.Fatalf("an instance permission the creator lacks: %d", code)
	}
	// a page has no instance permissions
	page(admin, "No instance", map[string]any{"instance_rules": []map[string]any{{"subject_type": "authenticated", "actions": []string{"content.blog.manage"}}}}, 400)
}
