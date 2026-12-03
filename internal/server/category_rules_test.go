package server_test

import (
	"fmt"
	"testing"
)

// TestNewCategoryRules: a new category takes its first rules (the tab
// "Permissions" of the dialog "New category", decision of the project
// owner, 03.12.2026). They are checked like every rule: no permission the
// creator lacks, guests view only, no subject twice, a limited number;
// people may be named. Nothing is created when a rule is refused.
func TestNewCategoryRules(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	type idOnly struct {
		ID int64 `json:"id"`
	}
	var mgr, bob, grp idOnly
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "mgr", "password": "Passw0rd!Passw0rd"}, &mgr, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "bob", "password": "Passw0rd!Passw0rd"}, &bob, 201)
	admin.must("POST", "/api/v1/admin/groups", map[string]any{"name": "Editors team"}, &grp, 201)
	type rule struct {
		SubjectType string `json:"subject_type"`
		SubjectID   *int64 `json:"subject_id"`
		Permissions int    `json:"permissions"`
		CreatedBy   *int64 `json:"granted_by"`
	}
	type aclView struct {
		Own []rule `json:"own"`
	}
	own := func(id int64) []rule {
		var v aclView
		admin.must("GET", fmt.Sprintf("/api/v1/categories/%d/acl", id), nil, &v, 200)
		return v.Own
	}
	has := func(rs []rule, typ string, sid *int64, perms int) bool {
		for _, r := range rs {
			if r.SubjectType == typ && r.Permissions == perms && ((sid == nil) == (r.SubjectID == nil)) && (sid == nil || *sid == *r.SubjectID) {
				return true
			}
		}
		return false
	}

	// top level: the rules of the dialog, a person by name
	var top idOnly
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Top"}, "rules": []map[string]any{
		{"subject_type": "authenticated", "permissions": 1},
		{"subject_type": "group", "subject_id": grp.ID, "permissions": 3},
		{"subject_type": "user", "subject_name": "bob", "preset": "reader"},
	}}, &top, 201)
	rs := own(top.ID)
	if !has(rs, "authenticated", nil, 1) || !has(rs, "group", &grp.ID, 3) || !has(rs, "user", &bob.ID, 1) {
		t.Fatalf("first rules of a top-level category: %+v", rs)
	}
	// without rules: only the creator
	var bare idOnly
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Bare"}}, &bare, 201)
	if rs := own(bare.ID); len(rs) != 1 || rs[0].SubjectType != "user" {
		t.Fatalf("a top-level category without rules: %+v", rs)
	}

	// below: mgr manages Top and gives only what mgr has
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", top.ID), map[string]any{"subject_type": "user", "subject_id": mgr.ID, "permissions": 1 | 2 | 4 | 8 | 16}, nil, 201)
	m := e.client()
	m.login("mgr", "Passw0rd!Passw0rd")
	bad := []map[string]any{
		{"subject_type": "guest", "permissions": 3},                                                     // guests view only
		{"subject_type": "authenticated", "permissions": 1, "actions": []string{"content.forms.admin"}}, // not mgr's
		{"subject_type": "nobody", "permissions": 1},                                                    // unknown subject
	}
	for _, r := range bad {
		if code := m.do("POST", "/api/v1/categories", map[string]any{"parent_id": top.ID, "titles": map[string]string{"en": "Bad"}, "rules": []map[string]any{r}}, nil); code != 400 {
			t.Fatalf("rule %v: %d", r, code)
		}
	}
	twice := []map[string]any{{"subject_type": "authenticated", "permissions": 1}, {"subject_type": "authenticated", "permissions": 3}}
	if code := m.do("POST", "/api/v1/categories", map[string]any{"parent_id": top.ID, "titles": map[string]string{"en": "Twice"}, "rules": twice}, nil); code != 400 {
		t.Fatalf("a subject twice: %d", code)
	}
	many := make([]map[string]any, 101)
	for i := range many {
		many[i] = map[string]any{"subject_type": "authenticated", "permissions": 1}
	}
	if code := m.do("POST", "/api/v1/categories", map[string]any{"parent_id": top.ID, "titles": map[string]string{"en": "Many"}, "rules": many}, nil); code != 400 {
		t.Fatalf("101 rules: %d", code)
	}
	// nothing was created by the refused requests
	var subs []struct {
		Titles map[string]string `json:"titles"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/categories?parent=%d", top.ID), nil, &subs, 200)
	if len(subs) != 0 {
		t.Fatalf("refused requests created categories: %+v", subs)
	}
	// a person mgr may not choose (no permission to list people), as with
	// every rule
	if code := m.do("POST", "/api/v1/categories", map[string]any{"parent_id": top.ID, "titles": map[string]string{"en": "Hidden"},
		"rules": []map[string]any{{"subject_type": "user", "subject_id": bob.ID, "permissions": 1}}}, nil); code != 400 && code != 403 && code != 404 {
		t.Fatalf("a person mgr may not choose: %d", code)
	}
	// a valid one: given by mgr (limited by mgr's permissions later on)
	var sub idOnly
	m.must("POST", "/api/v1/categories", map[string]any{"parent_id": top.ID, "titles": map[string]string{"en": "Sub"}, "rules": []map[string]any{
		{"subject_type": "authenticated", "permissions": 3}}}, &sub, 201)
	rs = own(sub.ID)
	if len(rs) != 1 || !has(rs, "authenticated", nil, 3) || rs[0].CreatedBy == nil || *rs[0].CreatedBy != mgr.ID {
		t.Fatalf("first rules of a subcategory: %+v", rs)
	}
	// without rules a subcategory takes those from above
	var plain idOnly
	m.must("POST", "/api/v1/categories", map[string]any{"parent_id": top.ID, "titles": map[string]string{"en": "Plain"}}, &plain, 201)
	if rs := own(plain.ID); len(rs) != 0 {
		t.Fatalf("a subcategory without rules: %+v", rs)
	}
}
