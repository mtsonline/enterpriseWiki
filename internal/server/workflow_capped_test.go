package server_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// TestWorkflowStarterCapped (security review T1): a step that runs as the
// person who started the case may only what the person who saved the
// workflow may as well. An editor's workflow that puts her into the
// administrators' group fails when an administrator starts it, and she
// stays an editor; the same workflow saved by an administrator works.
func TestWorkflowStarterCapped(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	run := func(jobs ...string) {
		t.Helper()
		for _, j := range jobs {
			if err := e.app.Workers.RunOnce(ctx, j); err != nil {
				t.Fatalf("%s: %v", j, err)
			}
		}
	}
	const pw = "Passw0rd!Passw0rd"
	var eve, grp idResp
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "eve", "password": pw, "display_name": "Eve", "roles": []int64{}}, &eve, 201)
	var roles []struct {
		ID      int64 `json:"id"`
		IsAdmin bool  `json:"is_admin"`
	}
	admin.must("GET", "/api/v1/roles", nil, &roles, 200)
	var adminRole int64
	for _, r := range roles {
		if r.IsAdmin {
			adminRole = r.ID
		}
	}
	admin.must("POST", "/api/v1/admin/groups", map[string]any{"name": "Admins by group"}, &grp, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/groups/%d", grp.ID), map[string]any{"name": "Admins by group", "roles": []int64{adminRole}}, nil, 200)
	var w cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Processes"}}, &w, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", w.ID), map[string]any{"subject_type": "user", "subject_id": eve.ID, "preset": "editor"}, nil, 201)
	body := map[string]any{"description": "", "fields": []map[string]any{},
		"steps": []map[string]any{
			{"id": "join", "name": "Join", "type": "membership", "next": "done", "run_as": "starter",
				"membership": map[string]any{"mode": "add", "group": grp.ID, "user": "eve"}},
			{"id": "done", "name": "Done", "type": "end", "outcome": "success"}}}
	ev := e.client()
	ev.login("eve", pw)
	var wf elem
	ev.must("POST", "/api/v1/elements", map[string]any{"category_id": w.ID, "type": "workflow.process", "title": "Harmless", "body": body}, &wf, 201)
	// the administrator starts it
	var c wfCase
	admin.must("POST", fmt.Sprintf("/api/v1/x/workflow.process/elements/%d/instances", wf.ID), map[string]any{"data": map[string]any{}}, &c, 201)
	run("workflow.process.timers")
	var x wfCase
	admin.must("GET", fmt.Sprintf("/api/v1/x/workflow.process/instances/%d", c.ID), nil, &x, 200)
	if x.Status != "open" || !strings.Contains(x.LastError, "403") {
		t.Fatalf("the step ran with the administrator's rights: %+v", x)
	}
	member := func() bool {
		var m bool
		_ = e.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM user_groups WHERE user_id=$1 AND group_id=$2)`, eve.ID, grp.ID).Scan(&m)
		return m
	}
	if member() {
		t.Fatal("eve made herself an administrator through a workflow")
	}
	// saved by the administrator, the same step works for the administrator
	var wfA elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": w.ID, "type": "workflow.process", "title": "Admin's", "body": body}, &wfA, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/x/workflow.process/elements/%d/instances", wfA.ID), map[string]any{"data": map[string]any{}}, &c, 201)
	run("workflow.process.timers")
	x = wfCase{}
	admin.must("GET", fmt.Sprintf("/api/v1/x/workflow.process/instances/%d", c.ID), nil, &x, 200)
	if x.Status != "done" || !member() {
		t.Fatalf("a step of an administrator's workflow, started by the administrator: %+v", x)
	}
}
