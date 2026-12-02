package server_test

import (
	"fmt"
	"testing"
)

// TestWorkflowRights: a workflow is an instance. Who creates it manages it
// through a rule of the workflow; "Create workflows" changes no workflow of
// another person; "Manage the workflow" on the category changes all of
// them, and a change to the workflow of someone else is logged and told to
// its creator.
func TestWorkflowRights(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	type idOnly struct {
		ID int64 `json:"id"`
	}
	var c idOnly
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Flows"}}, &c, 201)
	users := map[string]int64{}
	for _, u := range []string{"wes", "val", "mo"} {
		var x idOnly
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": u, "password": "Passw0rd!Passw0rd", "email": u + "@example.com"}, &x, 201)
		users[u] = x.ID
	}
	login := func(u string) *client {
		cl := e.client()
		cl.login(u, "Passw0rd!Passw0rd")
		return cl
	}
	acl := fmt.Sprintf("/api/v1/categories/%d/acl", c.ID)
	for _, u := range []string{"wes", "val"} {
		admin.must("POST", acl, map[string]any{"subject_type": "user", "subject_id": users[u], "permissions": 1 | 2 | 4 | 8, "actions": []string{"workflow.process.create"}}, nil, 201)
	}
	admin.must("POST", acl, map[string]any{"subject_type": "user", "subject_id": users["mo"], "permissions": 1, "actions": []string{"workflow.process.manage"}}, nil, 201)
	wes, val, mo := login("wes"), login("val"), login("mo")
	def := func(name string) map[string]any {
		return map[string]any{"description": "", "fields": []any{}, "steps": []map[string]any{
			{"id": "done", "name": name, "actions": []any{}, "outcome": "success"}}}
	}
	var wf struct {
		ID  int64 `json:"id"`
		Rev int   `json:"rev"`
	}
	wes.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "workflow.process", "title": "Leave", "body": def("Done")}, &wf, 201)
	el := fmt.Sprintf("/api/v1/elements/%d", wf.ID)
	var rights struct {
		Mine []string `json:"mine"`
	}
	wes.must("GET", el+"/rights", nil, &rights, 200)
	if len(rights.Mine) != 2 { // manage and the cases it includes
		t.Fatalf("the creator manages the workflow: %+v", rights)
	}
	wes.must("PUT", el, map[string]any{"title": "Leave", "body": def("Finished"), "base_rev": wf.Rev}, &wf, 200)
	if code := val.do("PUT", el, map[string]any{"title": "Taken", "body": def("Mine"), "base_rev": wf.Rev}, nil); code != 403 {
		t.Fatalf("another creator changed the workflow: %d", code)
	}
	if code := val.do("GET", fmt.Sprintf("/api/v1/x/workflow.process/elements/%d/triggers", wf.ID), nil, nil); code != 403 {
		t.Fatalf("another creator listed the triggers: %d", code)
	}
	// managing on the category: a change to the workflow of someone else, logged and told
	mo.must("PUT", el, map[string]any{"title": "Leave", "body": def("Closed"), "base_rev": wf.Rev}, nil, 200)
	var log struct {
		Items []struct {
			Action string `json:"action"`
		} `json:"entries"`
	}
	admin.must("GET", "/api/v1/admin/audit/search?action=workflow.admin_change", nil, &log, 200)
	found := false
	for _, it := range log.Items {
		found = found || it.Action == "workflow.admin_change"
	}
	if !found {
		t.Fatalf("the change to the workflow of someone else is not logged: %+v", log)
	}
}
