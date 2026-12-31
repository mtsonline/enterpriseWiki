package server_test

import (
	"fmt"
	"testing"
)

type userFieldResp struct {
	Key        string            `json:"key"`
	Labels     map[string]string `json:"labels"`
	Type       string            `json:"type"`
	Visibility string            `json:"visibility"`
	EditableBy string            `json:"editable_by"`
	Builtin    bool              `json:"builtin"`
	ArchivedAt *string           `json:"archived_at"`
}

// TestUserFields: the administration adds, changes, archives, restores
// and deletes fields of all accounts; the profile checks the values by
// their field, a field for administrators only is locked for the person,
// archiving keeps the values and deleting removes them; the person page
// shows a value only as its visibility says.
func TestUserFields(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	const pw = "Passw0rd!Passw0rd"
	var team idResp
	admin.must("POST", "/api/v1/admin/groups", map[string]any{"name": "Fields team"}, &team, 201)
	ids := map[string]int64{}
	clients := map[string]*client{}
	for _, name := range []string{"fia", "finn"} {
		var id idResp
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": name, "password": pw, "display_name": name, "email": name + "@example.com", "groups": []int64{team.ID}}, &id, 201)
		ids[name] = id.ID
		clients[name] = e.client()
		clients[name].login(name, pw)
	}
	fia, finn := clients["fia"], clients["finn"]

	// the defaults
	var list []userFieldResp
	fia.must("GET", "/api/v1/user-fields", nil, &list, 200)
	keys := map[string]userFieldResp{}
	for _, f := range list {
		keys[f.Key] = f
	}
	for _, k := range []string{"title_before", "first_name", "last_name", "title_after", "job_title", "department", "phone", "mobile", "office", "about"} {
		if f, ok := keys[k]; !ok || !f.Builtin {
			t.Fatalf("default field %s: %+v", k, list)
		}
	}
	fia.must("GET", "/api/v1/admin/user-fields", nil, nil, 403)

	// new fields: only by who manages accounts, checked
	fia.must("POST", "/api/v1/admin/user-fields", map[string]any{"key": "shoe_size", "labels": map[string]string{"en": "Shoe size"}}, nil, 403)
	for _, bad := range []map[string]any{
		{"key": "Bad Key", "labels": map[string]string{"en": "x"}},
		{"key": "email", "labels": map[string]string{"en": "x"}},
		{"key": "nolabel"},
		{"key": "team", "labels": map[string]string{"en": "Team"}, "type": "select"},
		{"key": "shout", "labels": map[string]string{"en": "Two\nlines"}},
		{"key": "wide", "labels": map[string]string{"en": "x"}, "visibility": "world"},
	} {
		admin.must("POST", "/api/v1/admin/user-fields", bad, nil, 400)
	}
	admin.must("POST", "/api/v1/admin/user-fields", map[string]any{"key": "staff_no", "labels": map[string]string{"en": "Staff number", "de": "Personalnummer"},
		"visibility": "nobody", "editable_by": "admins"}, nil, 201)
	admin.must("POST", "/api/v1/admin/user-fields", map[string]any{"key": "team", "labels": map[string]string{"en": "Team"}, "type": "select",
		"options": []map[string]any{{"value": "north"}, {"value": "south"}}}, nil, 201)
	admin.must("POST", "/api/v1/admin/user-fields", map[string]any{"key": "team", "labels": map[string]string{"en": "Again"}}, nil, 409)

	// values: checked by their field; a field for administrators is locked for the person
	fia.must("PUT", "/api/v1/me/profile", map[string]string{"first_name": "Fia", "team": "north", "phone": "+43 1 234"}, nil, 200)
	fia.must("PUT", "/api/v1/me/profile", map[string]string{"team": "west"}, nil, 400)
	fia.must("PUT", "/api/v1/me/profile", map[string]string{"phone": "call me"}, nil, 400)
	fia.must("PUT", "/api/v1/me/profile", map[string]string{"first_name": "Fia\nBcc: x@example.com"}, nil, 400)
	fia.must("PUT", "/api/v1/me/profile", map[string]string{"staff_no": "42"}, nil, 403)
	fia.must("PUT", "/api/v1/me/profile", map[string]string{"shoe_size": "38"}, nil, 400)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d/profile", ids["fia"]), map[string]string{"staff_no": "42"}, nil, 200)
	// a form sends every field: unchanged values of locked fields pass
	fia.must("PUT", "/api/v1/me/profile", map[string]string{"staff_no": "42", "first_name": "Fia"}, nil, 200)

	// visibility: the person and administrators see everything, others by the field
	get := func(cl *client, id int64) personResp {
		t.Helper()
		var p personResp
		cl.must("GET", fmt.Sprintf("/api/v1/people/%d", id), nil, &p, 200)
		return p
	}
	if p := get(finn, ids["fia"]); p.Card["first_name"] != "Fia" || p.Card["team"] != "north" || p.Card["staff_no"] != "" {
		t.Fatalf("finn sees fia: %+v", p.Card)
	}
	if p := get(fia, ids["fia"]); p.Card["staff_no"] != "42" {
		t.Fatalf("fia sees herself: %+v", p.Card)
	}
	if p := get(admin, ids["fia"]); p.Card["staff_no"] != "42" {
		t.Fatalf("the administrator sees fia: %+v", p.Card)
	}

	// archived: hidden everywhere, values kept, back after restoring
	admin.must("POST", "/api/v1/admin/user-fields/team/archive", nil, nil, 204)
	if p := get(finn, ids["fia"]); p.Card["team"] != "" {
		t.Fatalf("an archived field is shown: %+v", p.Card)
	}
	fia.must("PUT", "/api/v1/me/profile", map[string]string{"team": "south"}, nil, 400)
	admin.must("POST", "/api/v1/admin/user-fields/team/restore", nil, nil, 204)
	if p := get(finn, ids["fia"]); p.Card["team"] != "north" {
		t.Fatalf("the value did not come back: %+v", p.Card)
	}

	// deleting for good: only an archived field, then its values are gone
	var gone struct {
		Accounts int64 `json:"accounts"`
	}
	admin.must("DELETE", "/api/v1/admin/user-fields/team", nil, nil, 409)
	admin.must("POST", "/api/v1/admin/user-fields/team/archive", nil, nil, 204)
	admin.must("DELETE", "/api/v1/admin/user-fields/team", nil, &gone, 200)
	if gone.Accounts != 1 {
		t.Fatalf("accounts with a value: %d", gone.Accounts)
	}
	var prof struct {
		Profile map[string]string `json:"profile"`
	}
	fia.must("GET", "/api/v1/me/profile", nil, &prof, 200)
	if _, ok := prof.Profile["team"]; ok || prof.Profile["first_name"] != "Fia" {
		t.Fatalf("the profile after deleting: %+v", prof.Profile)
	}
	// a new field of the same key starts empty
	admin.must("POST", "/api/v1/admin/user-fields", map[string]any{"key": "team", "labels": map[string]string{"en": "Team"}}, nil, 201)
	if p := get(finn, ids["fia"]); p.Card["team"] != "" {
		t.Fatalf("an old value came back: %+v", p.Card)
	}
}
