package server_test

import (
	"fmt"
	"testing"
)

// TestAccessGrantKeepsInherited: granting a request for access on a category
// without rules of its own must not cut off those who have access through
// the rules above (the first rule of a category replaces the inherited ones).
func TestAccessGrantKeepsInherited(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var space, sub cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Finance"}}, &space, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"parent_id": space.ID, "titles": map[string]string{"en": "Budgets"}}, &sub, 201)
	var mgr, reader, req struct {
		ID int64 `json:"id"`
	}
	for _, u := range []struct {
		name string
		out  any
	}{{"fred", &mgr}, {"ida", &reader}, {"rosa", &req}} {
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": u.name, "password": "Passw0rd!Passw0rd", "display_name": u.name, "email": u.name + "@example.com"}, u.out, 201)
	}
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", space.ID), map[string]any{"subject_type": "user", "subject_id": mgr.ID, "preset": "manager"}, nil, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", space.ID), map[string]any{"subject_type": "user", "subject_id": reader.ID, "preset": "reader"}, nil, 201)
	fred, ida, rosa := e.client(), e.client(), e.client()
	fred.login("fred", "Passw0rd!Passw0rd")
	ida.login("ida", "Passw0rd!Passw0rd")
	rosa.login("rosa", "Passw0rd!Passw0rd")
	ida.must("GET", fmt.Sprintf("/api/v1/categories/%d", sub.ID), nil, nil, 200)
	rosa.must("POST", "/api/v1/access-requests", map[string]any{"type": "category", "id": sub.ID}, nil, 202)
	var open []struct {
		ID int64 `json:"id"`
	}
	fred.must("GET", fmt.Sprintf("/api/v1/categories/%d/access-requests", sub.ID), nil, &open, 200)
	if len(open) != 1 {
		t.Fatalf("open requests: %+v", open)
	}
	fred.must("POST", fmt.Sprintf("/api/v1/access-requests/%d", open[0].ID), map[string]any{"grant": true, "preset": "reader"}, nil, 204)
	rosa.must("GET", fmt.Sprintf("/api/v1/categories/%d", sub.ID), nil, nil, 200)
	ida.must("GET", fmt.Sprintf("/api/v1/categories/%d", sub.ID), nil, nil, 200) // still there

	// a page without rules of its own: the request goes to its category
	// (which has rules of its own here), everybody keeps their access
	var page elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": space.ID, "type": "core.html", "title": "Plan", "body": htmlBody("<p>x</p>")}, &page, 201)
	var ole struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "ole", "password": "Passw0rd!Passw0rd", "display_name": "ole", "email": "ole@example.com"}, &ole, 201)
	olec := e.client()
	olec.login("ole", "Passw0rd!Passw0rd")
	ida.must("GET", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, nil, 200)
	olec.must("POST", "/api/v1/access-requests", map[string]any{"type": "element", "id": page.ID}, nil, 202)
	fred.must("GET", fmt.Sprintf("/api/v1/categories/%d/access-requests", space.ID), nil, &open, 200)
	if len(open) != 1 {
		t.Fatalf("open requests for the page: %+v", open)
	}
	fred.must("POST", fmt.Sprintf("/api/v1/access-requests/%d", open[0].ID), map[string]any{"grant": true, "preset": "reader"}, nil, 204)
	olec.must("GET", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, nil, 200)
	ida.must("GET", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, nil, 200) // still there
}
