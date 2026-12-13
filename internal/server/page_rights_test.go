package server_test

import (
	"fmt"
	"slices"
	"testing"
)

// TestRestrictPages: core.elements.restrict on a category lets a person give
// rights on its pages they may view – at most what they have – without
// giving rights on the category; never on a page they may not view.
func TestRestrictPages(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Projects"}}, &c, 201)
	pw := "Passw0rd!Passw0rd"
	ids := map[string]int64{}
	for _, n := range []string{"rita", "sam"} {
		var u struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": pw, "display_name": n, "email": n + "@example.com"}, &u, 201)
		ids[n] = u.ID
	}
	var role struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Finders", "permissions": []string{"core.users.list_all"}}, &role, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", ids["rita"]), map[string]any{"roles": []int64{role.ID}}, nil, 200)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "user", "subject_id": ids["rita"], "permissions": 1,
		"actions": []string{"core.elements.restrict"}}, nil, 201)
	var open, closed elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Open", "body": htmlBody("<p>x</p>")}, &open, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Closed", "body": htmlBody("<p>x</p>")}, &closed, 201)
	// the closed page has rules of its own without rita
	admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl", closed.ID), map[string]any{"subject_type": "user", "subject_id": ids["sam"], "permissions": 1}, nil, 201)
	rita := e.client()
	rita.login("rita", pw)
	// rights on a page she may view: view for sam yes, edit (she lacks it) no
	rita.must("GET", fmt.Sprintf("/api/v1/elements/%d/acl", open.ID), nil, nil, 200)
	// a first rule of her own would lock her out (a rule she gives herself
	// does not carry her): she takes over the rules of the category first
	rita.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": ids["rita"], "permissions": 1 | 32}, nil, 400)
	var adopted struct {
		Rules []struct {
			Actions []string `json:"actions"`
		} `json:"rules"`
	}
	rita.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl/adopt", open.ID), nil, &adopted, 200)
	for _, r := range adopted.Rules {
		if slices.Contains(r.Actions, "core.elements.restrict") {
			t.Fatalf("a permission of categories was copied onto the page: %+v", adopted.Rules)
		}
	}
	rita.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": ids["sam"], "permissions": 1}, nil, 201)
	rita.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": ids["sam"], "permissions": 1 | 2}, nil, 400)
	// never the rules of the category, never a page she may not view
	if code := rita.do("GET", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), nil, nil); code != 403 {
		t.Fatalf("rules of the category: %d", code)
	}
	if code := rita.do("GET", fmt.Sprintf("/api/v1/elements/%d/acl", closed.ID), nil, nil); code != 404 && code != 403 {
		t.Fatalf("rights of a page she may not view: %d", code)
	}
	// given on categories only
	admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": ids["sam"], "permissions": 1,
		"actions": []string{"core.elements.restrict"}}, nil, 400)
}
