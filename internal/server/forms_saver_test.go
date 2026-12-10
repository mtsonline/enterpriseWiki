package server_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/mtsonline/enterprisewiki/plugins/content_forms"
)

// TestFormTargetsRunAsSaver (security review T2): the targets of a form run
// with the rights of the person who saved its current version – whose
// rights saving checked for every target – not with the rights of the
// person who created it. A manager who adds a target to an
// administrator's form does not borrow the administrator's rights.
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
}
