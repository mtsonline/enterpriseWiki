package server_test

import (
	"context"
	"fmt"
	"testing"
)

// TestFormRights: a form is an instance with permissions of its own. Who
// creates it manages it through a rule of the form (visible, revocable);
// "Create forms" alone changes no other form; "Manage the form" given on a
// category applies to all its forms (on the category Website to every
// form); managing a form sees and exports its submissions, deleting them needs its own
// permission.
func TestFormRights(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	type idOnly struct {
		ID int64 `json:"id"`
	}
	var c idOnly
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Forms"}}, &c, 201)
	users := map[string]int64{}
	for _, u := range []string{"ada", "bo", "cy"} {
		var x idOnly
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": u, "password": "Passw0rd!Passw0rd"}, &x, 201)
		users[u] = x.ID
	}
	login := func(u string) *client {
		cl := e.client()
		cl.login(u, "Passw0rd!Passw0rd")
		return cl
	}
	ada, bo := login("ada"), login("bo")
	acl := fmt.Sprintf("/api/v1/categories/%d/acl", c.ID)
	for _, u := range []string{"ada", "bo"} {
		admin.must("POST", acl, map[string]any{"subject_type": "user", "subject_id": users[u], "permissions": 1 | 2 | 4 | 8, "actions": []string{"content.forms.create"}}, nil, 201)
	}
	admin.must("POST", acl, map[string]any{"subject_type": "authenticated", "permissions": 1}, nil, 201)
	def := func(intro string) map[string]any {
		return map[string]any{"intro": intro, "fields": []map[string]any{{"id": "name", "type": "text", "label": "Name"}}, "targets": map[string]any{"store": true}}
	}
	var form struct {
		ID  int64 `json:"id"`
		Rev int   `json:"rev"`
	}
	ada.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "content.forms", "title": "Survey", "body": def("one")}, &form, 201)
	el := fmt.Sprintf("/api/v1/elements/%d", form.ID)
	// the creator manages the form through a rule of the form
	var rights struct {
		Mine  []string `json:"mine"`
		Rules []struct {
			SubjectID *int64   `json:"subject_id"`
			Actions   []string `json:"actions"`
		} `json:"rules"`
	}
	ada.must("GET", el+"/rights", nil, &rights, 200)
	if len(rights.Rules) != 1 || rights.Rules[0].SubjectID == nil || *rights.Rules[0].SubjectID != users["ada"] || rights.Rules[0].Actions[0] != "content.forms.manage" {
		t.Fatalf("rule of the creator: %+v", rights)
	}
	ada.must("PUT", el, map[string]any{"title": "Survey", "body": def("two"), "base_rev": form.Rev}, &form, 200)
	// "Create forms" and editing pages change no form of another person
	if code := bo.do("PUT", el, map[string]any{"title": "Taken", "body": def("three"), "base_rev": form.Rev}, nil); code != 403 {
		t.Fatalf("another creator changed the form: %d", code)
	}
	if code := bo.do("DELETE", el, nil, nil); code != 403 {
		t.Fatalf("another creator deleted the form: %d", code)
	}
	// managing sees and exports submissions, deleting needs its own permission
	// (a submission stored directly: sending one is tested in TestForms)
	if _, err := e.app.DB.Exec(context.Background(), `INSERT INTO plugin_form_submissions(element_id, data, user_id) VALUES ($1, '{"name": "Bo"}', $2)`, form.ID, users["bo"]); err != nil {
		t.Fatal(err)
	}
	var list struct {
		Items []struct {
			ID int64 `json:"id"`
		} `json:"items"`
	}
	ada.must("GET", fmt.Sprintf("/api/v1/x/content.forms/elements/%d/submissions", form.ID), nil, &list, 200)
	if len(list.Items) != 1 {
		t.Fatalf("submissions: %+v", list)
	}
	sub := fmt.Sprintf("/api/v1/x/content.forms/submissions/%d", list.Items[0].ID)
	if code := ada.do("DELETE", sub, nil, nil); code != 403 {
		t.Fatalf("managing the form deleted a submission: %d", code)
	}
	// the rule can be taken back: then the creator no longer changes the form
	admin.must("PUT", el+"/rights", map[string]any{"rules": []map[string]any{}}, nil, 200)
	if code := ada.do("PUT", el, map[string]any{"title": "Survey", "body": def("four"), "base_rev": form.Rev}, nil); code != 403 {
		t.Fatalf("creator without the rule changed the form: %d", code)
	}
	cy := login("cy")
	// (cy does not see the submissions: the answer does not reveal them)
	if code := cy.do("DELETE", sub, nil, nil); code != 404 {
		t.Fatalf("deleted a submission without the permission: %d", code)
	}
	// managing forms given on the category Website (0) is an administrator
	// permission: it reaches every form, also in categories with rules of
	// their own (decision of 02.12.2026) – but deletes no submissions
	admin.must("POST", "/api/v1/categories/0/acl", map[string]any{"subject_type": "user", "subject_id": users["cy"], "permissions": 1, "actions": []string{"content.forms.manage"}}, nil, 201)
	var saved struct {
		Rev int `json:"rev"`
	}
	cy.must("PUT", el, map[string]any{"title": "Survey", "body": def("five"), "base_rev": form.Rev}, &saved, 200)
	if code := cy.do("DELETE", sub, nil, nil); code != 404 && code != 403 {
		t.Fatalf("managing forms deleted a submission: %d", code)
	}
	// "Form administrator": everything, also deleting submissions
	admin.must("POST", acl, map[string]any{"subject_type": "user", "subject_id": users["cy"], "permissions": 1, "actions": []string{"content.forms.admin"}}, nil, 201)
	cy.must("DELETE", sub, nil, nil, 204)
}
