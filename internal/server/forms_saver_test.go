package server_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/mtsonline/enterprisewiki/plugins/content_forms"
)

// TestFormTargetsRunAsSaver (security review T2, U1): the targets of a form
// run with the rights of the person who last changed its definition –
// whose rights saving checked for every target – not with the rights of
// the person who created it. A manager who adds a target to an
// administrator's form does not borrow the administrator's rights, and an
// administrator who then changes only the title or the introduction does
// not lend the manager theirs.
func TestFormTargetsRunAsSaver(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	const pw = "Passw0rd!Passw0rd"
	var eve idResp
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "eve", "password": pw, "display_name": "Eve", "roles": []int64{}}, &eve, 201)
	var forms, requests cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Forms"}}, &forms, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Requests"}}, &requests, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", forms.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", forms.ID), map[string]any{"subject_type": "user", "subject_id": eve.ID, "preset": "manager"}, nil, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", requests.ID), map[string]any{"subject_type": "user", "subject_id": eve.ID, "preset": "editor"}, nil, 201)
	admin.must("POST", "/api/v1/x/core.properties/defs", map[string]any{"key": "topic", "type": "text", "labels": map[string]string{"en": "Topic"}}, nil, 201)
	ev := e.client()
	ev.login("eve", pw)
	var db elem
	ev.must("POST", "/api/v1/elements", map[string]any{"category_id": requests.ID, "type": "content.propdb", "title": "Requests", "body": map[string]any{"source": fmt.Sprintf("category:%d", requests.ID)}}, &db, 201)

	def := map[string]any{"submit_label": "Send", "success_message": "Thanks!",
		"fields":  []map[string]any{{"id": "name", "type": "text", "label": "Name", "required": true}},
		"targets": map[string]any{"store": true}}
	var form elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": forms.ID, "type": "content.forms", "title": "Contact", "body": def}, &form, 201)
	// eve, who manages the category, adds a target she may use herself
	def["targets"] = map[string]any{"store": true, "propdb": map[string]any{"element_id": db.ID, "title": "{{field.name}}"}}
	ev.must("PUT", fmt.Sprintf("/api/v1/elements/%d", form.ID), map[string]any{"title": "Contact", "body": def, "base_rev": 1}, nil, 200)
	// the administrator changes only the title and the introduction: the
	// targets stay eve's (security review U1: no rights lent by a text
	// change)
	def["intro"] = "Write to us."
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", form.ID), map[string]any{"title": "Contact us", "body": def, "base_rev": 2}, nil, 200)
	definer := func(rev int) int64 {
		t.Helper()
		var d *int64
		if err := e.app.DB.QueryRow(ctx, `SELECT definer_id FROM element_revisions WHERE element_id=$1 AND rev=$2`, form.ID, rev).Scan(&d); err != nil || d == nil {
			t.Fatalf("definer of revision %d: %v %v", rev, d, err)
		}
		return *d
	}
	if d := definer(3); d != eve.ID {
		t.Fatalf("revision 3 (text only) runs as %d, want eve (%d)", d, eve.ID)
	}

	old := content_forms.MinAge
	content_forms.MinAge = 0
	t.Cleanup(func() { content_forms.MinAge = old })
	guest := e.client()
	var st formStart
	guest.must("GET", fmt.Sprintf("/api/v1/x/content.forms/elements/%d/start", form.ID), nil, &st, 200)
	if code, body := guest.submitForm(t, form.ID, map[string]any{"token": st.Token, "values": map[string]any{"name": "Ann"}}, nil); code != 201 {
		t.Fatalf("submit: %d %s", code, body)
	}
	if err := e.app.Workers.RunOnce(ctx, "content.forms.deliver"); err != nil {
		t.Fatal(err)
	}
	var by int64
	if err := e.app.DB.QueryRow(ctx, `SELECT created_by FROM elements WHERE category_id=$1 AND type='core.html'`, requests.ID).Scan(&by); err != nil {
		t.Fatalf("the entry of the target: %v", err)
	}
	if by != eve.ID {
		t.Fatalf("the target ran as account %d, want eve (%d), who saved the targets", by, eve.ID)
	}
	// a change of the definition (a field) makes the administrator the
	// person
	def["fields"] = []map[string]any{{"id": "name", "type": "text", "label": "Name", "required": false}}
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", form.ID), map[string]any{"title": "Contact us", "body": def, "base_rev": 3}, nil, 200)
	var adminID int64
	if err := e.app.DB.QueryRow(ctx, `SELECT id FROM users WHERE username='admin'`).Scan(&adminID); err != nil {
		t.Fatal(err)
	}
	if d := definer(4); d != adminID {
		t.Fatalf("revision 4 (a field changed by the administrator) runs as %d, want %d", d, adminID)
	}
}
