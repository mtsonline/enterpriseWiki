package server_test

import (
	"fmt"
	"testing"
)

// TestReplaceElementRules: the dialog Rights of a page saves its rules
// together with its classification at once (decision of the project owner,
// 03.12.2026). Every rule is checked as when added one by one; a rule left
// as it is keeps its grantor; rules of the category taken over unchanged
// keep theirs; nobody takes away their own permission to give rights;
// refused or stale lists change nothing.
func TestReplaceElementRules(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	type obj struct {
		ID int64 `json:"id"`
	}
	var cat, staff, page obj
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Board"}}, &cat, 201)
	admin.must("POST", "/api/v1/admin/groups", map[string]any{"name": "Staff"}, &staff, 201)
	users := map[string]int64{}
	for _, n := range []string{"rea", "gra"} {
		var u obj
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": "Passw0rd!Passw0rd"}, &u, 201)
		users[n] = u.ID
		admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"groups": []int64{staff.ID}}, nil, 200)
	}
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", cat.ID), map[string]any{"subject_type": "user", "subject_id": users["rea"], "permissions": 1}, nil, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": cat.ID, "type": "core.html", "title": "Plan", "body": htmlBody("<p>x</p>")}, &page, 201)
	path := fmt.Sprintf("/api/v1/elements/%d/acl", page.ID)
	type rule struct {
		ID          int64    `json:"id"`
		SubjectType string   `json:"subject_type"`
		SubjectID   *int64   `json:"subject_id"`
		Permissions int      `json:"permissions"`
		Actions     []string `json:"actions"`
		GrantedBy   *int64   `json:"granted_by"`
	}
	type view struct {
		Classification int    `json:"classification"`
		Rules          []rule `json:"rules"`
		FromCategory   []rule `json:"from_category"`
	}
	var v view
	admin.must("GET", path, nil, &v, 200)
	if len(v.Rules) != 0 || len(v.FromCategory) == 0 {
		t.Fatalf("before: %+v", v)
	}
	// taken over unchanged, plus gra may give rights, and a classification: one request
	items := []map[string]any{}
	var reaRule rule
	for _, r := range v.FromCategory {
		items = append(items, map[string]any{"from": r.ID, "permissions": r.Permissions & (1 | 2 | 8), "actions": r.Actions})
		if r.SubjectID != nil && *r.SubjectID == users["rea"] {
			reaRule = r
		}
	}
	items = append(items, map[string]any{"subject_type": "user", "subject_id": users["gra"], "permissions": 1 | 32})
	admin.must("PUT", path, map[string]any{"classification": 1, "rules": items}, &v, 200)
	if v.Classification != 1 || len(v.Rules) != len(items) {
		t.Fatalf("after: %+v", v)
	}
	for _, r := range v.Rules {
		if r.SubjectID != nil && *r.SubjectID == users["rea"] && fmt.Sprint(*r.GrantedBy) != fmt.Sprint(*reaRule.GrantedBy) {
			t.Fatalf("taken over unchanged keeps its grantor: %+v", r)
		}
	}
	gra := e.client()
	gra.login("gra", "Passw0rd!Passw0rd")
	cur := func() []map[string]any {
		var x view
		admin.must("GET", path, nil, &x, 200)
		out := []map[string]any{}
		for _, r := range x.Rules {
			out = append(out, map[string]any{"id": r.ID, "permissions": r.Permissions, "actions": r.Actions, "subject_id": r.SubjectID})
		}
		return out
	}
	// gra would take away their own permission to give rights: refused
	var withoutGra []map[string]any
	for _, r := range cur() {
		if id, _ := r["subject_id"].(*int64); id == nil || *id != users["gra"] {
			withoutGra = append(withoutGra, r)
		}
	}
	gra.must("PUT", path, map[string]any{"rules": withoutGra}, nil, 400)
	// guests more than view, a stale id, two rules for one subject: refused
	admin.must("PUT", path, map[string]any{"rules": append(cur(), map[string]any{"subject_type": "guest", "permissions": 3})}, nil, 400)
	admin.must("PUT", path, map[string]any{"rules": []map[string]any{{"id": 999999, "permissions": 1}}}, nil, 409)
	admin.must("PUT", path, map[string]any{"rules": append(cur(), map[string]any{"subject_type": "user", "subject_id": users["gra"], "permissions": 1})}, nil, 400)
	// a group gra may not choose (not one of theirs)
	var hidden struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/groups", map[string]any{"name": "Hidden"}, &hidden, 201)
	gra.must("PUT", path, map[string]any{"rules": append(cur(), map[string]any{"subject_type": "group", "subject_id": hidden.ID, "permissions": 1})}, nil, 400)
	// gra gives what they do not have: refused (no edit)
	gra.must("PUT", path, map[string]any{"rules": append(cur(), map[string]any{"subject_type": "authenticated", "permissions": 3})}, nil, 400)
	// rea has no permission to give rights at all
	rea := e.client()
	rea.login("rea", "Passw0rd!Passw0rd")
	if c := rea.do("PUT", path, map[string]any{"rules": []map[string]any{}}, nil); c != 403 && c != 404 {
		t.Fatalf("rea: %d", c)
	}
	if got := len(cur()); got != len(items) {
		t.Fatalf("refused requests changed the rules: %d", got)
	}
	// the classification alone leaves the rules as they are
	admin.must("PUT", path, map[string]any{"classification": 0}, &v, 200)
	if len(v.Rules) != len(items) {
		t.Fatalf("classification only: %+v", v)
	}
	// all removed by the administrator: the rules of the category apply again
	admin.must("PUT", path, map[string]any{"rules": []map[string]any{}}, &v, 200)
	if len(v.Rules) != 0 || len(v.FromCategory) == 0 {
		t.Fatalf("emptied: %+v", v)
	}
}
