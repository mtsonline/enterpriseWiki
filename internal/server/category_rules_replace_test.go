package server_test

import (
	"fmt"
	"testing"
)

// TestReplaceCategoryRules: the tab Permissions of the settings saves the
// own rules of a category at once (decision of the project owner,
// 03.12.2026). A rule left as it is keeps its grantor, a changed or new one
// is given by the caller, a missing one is removed; nothing is saved when
// one rule is refused or the rules changed meanwhile.
func TestReplaceCategoryRules(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	type idOnly struct {
		ID int64 `json:"id"`
	}
	var mgr, bob, grp idOnly
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "mgr", "password": "Passw0rd!Passw0rd"}, &mgr, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "bob", "password": "Passw0rd!Passw0rd"}, &bob, 201)
	admin.must("POST", "/api/v1/admin/groups", map[string]any{"name": "Readers team"}, &grp, 201)
	type rule struct {
		ID          int64    `json:"id"`
		CategoryID  int64    `json:"category_id"`
		SubjectType string   `json:"subject_type"`
		SubjectID   *int64   `json:"subject_id"`
		Permissions int      `json:"permissions"`
		Actions     []string `json:"actions"`
		GrantedBy   *int64   `json:"granted_by"`
	}
	type aclView struct {
		Own       []rule `json:"own"`
		Inherited []rule `json:"inherited"`
	}
	get := func(id int64) aclView {
		var v aclView
		admin.must("GET", fmt.Sprintf("/api/v1/categories/%d/acl", id), nil, &v, 200)
		return v
	}
	find := func(rs []rule, typ string) *rule {
		for i := range rs {
			if rs[i].SubjectType == typ {
				return &rs[i]
			}
		}
		return nil
	}
	var top, sub idOnly
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Top"}, "rules": []map[string]any{
		{"subject_type": "authenticated", "permissions": 1},
		{"subject_type": "user", "subject_id": mgr.ID, "preset": "manager"},
	}}, &top, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Sub"}, "parent_id": top.ID}, &sub, 201)
	before := get(top.ID)
	auth := find(before.Own, "authenticated")
	var mgrRule *rule
	for i := range before.Own {
		if before.Own[i].SubjectType == "user" && *before.Own[i].SubjectID == mgr.ID {
			mgrRule = &before.Own[i]
		}
	}
	if auth == nil || mgrRule == nil {
		t.Fatalf("rules: %+v", before.Own)
	}
	path := fmt.Sprintf("/api/v1/categories/%d/acl", top.ID)

	// the manager saves: keeps his own rule, gives the signed-in people
	// edit, removes nothing else, adds a group – by the manager as grantor
	m := e.client()
	m.login("mgr", "Passw0rd!Passw0rd")
	var after aclView
	m.must("PUT", path, map[string]any{"rules": []map[string]any{
		{"id": mgrRule.ID, "permissions": mgrRule.Permissions, "actions": mgrRule.Actions},
		{"id": auth.ID, "permissions": 3},
		{"subject_type": "guest", "permissions": 1},
	}}, &after, 200)
	if len(after.Own) != 3 {
		t.Fatalf("own after: %+v", after.Own)
	}
	if r := find(after.Own, "authenticated"); r == nil || r.Permissions != 3 || r.GrantedBy == nil || *r.GrantedBy != mgr.ID {
		t.Fatalf("changed rule: %+v", r)
	}
	if r := find(after.Own, "guest"); r == nil || r.GrantedBy == nil || *r.GrantedBy != mgr.ID {
		t.Fatalf("new rule: %+v", r)
	}
	for _, r := range after.Own {
		if r.ID == mgrRule.ID && (r.GrantedBy == nil) != (mgrRule.GrantedBy == nil) || r.ID == mgrRule.ID && r.GrantedBy != nil && *r.GrantedBy != *mgrRule.GrantedBy {
			t.Fatalf("a rule left as it is keeps its grantor: %+v, was %+v", r, *mgrRule)
		}
	}

	// refused as a whole: guests more than view, two rules for one subject,
	// an id that is not an own rule (stale state), more than the caller has
	cur := get(top.ID).Own
	keepAll := func(extra ...map[string]any) []map[string]any {
		out := []map[string]any{}
		for _, r := range cur {
			out = append(out, map[string]any{"id": r.ID, "permissions": r.Permissions, "actions": r.Actions})
		}
		return append(out, extra...)
	}
	admin.must("PUT", path, map[string]any{"rules": keepAll(map[string]any{"subject_type": "guest", "permissions": 3})}, nil, 400)
	admin.must("PUT", path, map[string]any{"rules": keepAll(map[string]any{"subject_type": "guest", "permissions": 1})}, nil, 400)
	// a group the manager may not choose: refused like a single new rule
	m.must("PUT", path, map[string]any{"rules": keepAll(map[string]any{"subject_type": "group", "subject_id": grp.ID, "permissions": 1})}, nil, 400)
	admin.must("PUT", path, map[string]any{"rules": []map[string]any{{"id": 999999, "permissions": 1}}}, nil, 409)
	// a rule for guests changed to more than view
	var guestChanged []map[string]any
	for _, r := range cur {
		it := map[string]any{"id": r.ID, "permissions": r.Permissions, "actions": r.Actions}
		if r.SubjectType == "guest" {
			it["permissions"] = 3
		}
		guestChanged = append(guestChanged, it)
	}
	admin.must("PUT", path, map[string]any{"rules": guestChanged}, nil, 400)
	b := e.client()
	b.login("bob", "Passw0rd!Passw0rd")
	b.must("PUT", path, map[string]any{"rules": []map[string]any{}}, nil, 403)
	if got := get(top.ID).Own; len(got) != 3 {
		t.Fatalf("refused requests changed the rules: %+v", got)
	}
	// a rule missing from the list is removed
	var rest []map[string]any
	for _, r := range cur {
		if r.SubjectType != "guest" {
			rest = append(rest, map[string]any{"id": r.ID, "permissions": r.Permissions, "actions": r.Actions})
		}
	}
	admin.must("PUT", path, map[string]any{"rules": rest}, &after, 200)
	if len(after.Own) != 2 || find(after.Own, "guest") != nil {
		t.Fatalf("removed: %+v", after.Own)
	}

	// taking over from above: unchanged rules keep their grantors, a changed
	// one is given by the caller; only while there are no own rules
	inh := get(sub.ID).Inherited
	var items []map[string]any
	for _, r := range inh {
		if r.CategoryID != top.ID {
			continue
		}
		it := map[string]any{"from": r.ID, "permissions": r.Permissions, "actions": r.Actions}
		if r.SubjectType == "authenticated" {
			it["permissions"] = 1
		}
		items = append(items, it)
	}
	var subView aclView
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d/acl", sub.ID), map[string]any{"rules": items}, &subView, 200)
	if len(subView.Own) != len(items) {
		t.Fatalf("taken over: %+v", subView.Own)
	}
	for _, r := range subView.Own {
		switch r.SubjectType {
		case "authenticated":
			if r.Permissions != 1 || r.GrantedBy == nil || *r.GrantedBy == mgr.ID {
				t.Fatalf("changed while taking over: %+v", r)
			}
		default:
			if r.GrantedBy == nil || *r.GrantedBy != *mgrRule.GrantedBy {
				t.Fatalf("taken over unchanged keeps its grantor: %+v", r)
			}
		}
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d/acl", sub.ID), map[string]any{"rules": items}, nil, 400)
}
