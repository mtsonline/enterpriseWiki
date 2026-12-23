package server_test

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// TestWorkflowDeadlineChange ("find a time" for deadlines, decision of the
// project owner, 23.12.2026): a date field that sets the deadline of a
// later step names the people assigned directly to that step, in the
// start form and in the form of a step; those who manage the cases change
// the deadline of the current step (with the people of "find a time"),
// others may not; the warnings start again, an escalation is undone, the
// change is an event of the case and in the audit log.
func TestWorkflowDeadlineChange(t *testing.T) {
	ctx := context.Background()
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	const pw = "Passw0rd!Passw0rd"
	people := map[string]*client{}
	ids := map[string]int64{}
	for _, n := range []string{"mia", "gus"} {
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": pw, "display_name": "Person " + n, "email": n + "@example.com", "roles": []int64{}}, nil, 201)
		c := e.client()
		c.login(n, pw)
		people[n] = c
		var id int64
		if err := e.app.DB.QueryRow(ctx, `SELECT id FROM users WHERE username = $1`, n).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids[n] = id
	}
	var w cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Workflows"}}, &w, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", w.ID), map[string]any{"subject_type": "authenticated", "permissions": 1}, nil, 201)
	var wf elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": w.ID, "type": "workflow.process", "title": "Order", "body": map[string]any{
		"fields": []map[string]any{{"id": "first", "label": "First answer", "type": "date"}, {"id": "until", "label": "Answer until", "type": "date", "later": true}},
		"steps": []map[string]any{
			{"id": "plan", "name": "Plan", "assignees": []map[string]string{{"type": "starter"}},
				"form":     []map[string]string{{"field": "until", "mode": "required"}},
				"actions":  []map[string]any{{"id": "ok", "label": "OK", "next": "check"}},
				"deadline": map[string]any{"field": "first"}},
			{"id": "check", "name": "Check", "assignees": []map[string]string{{"type": "user", "value": "gus"}},
				"actions":  []map[string]any{{"id": "ok", "label": "OK", "next": "done"}},
				"deadline": map[string]any{"field": "until", "warn": []int{24}}},
			{"id": "done", "name": "Done", "type": "end", "outcome": "success"},
		}}}, &wf, 201)
	base := "/api/v1/x/workflow.process"
	type person struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	// the start form: the date that sets the deadline of "plan" names its
	// assignee, the one who starts
	var list struct {
		FieldPeople map[string][]person `json:"field_people"`
	}
	people["mia"].must("GET", fmt.Sprintf("%s/elements/%d/instances", base, wf.ID), nil, &list, 200)
	if got := list.FieldPeople["first"]; len(got) != 1 || got[0].ID != ids["mia"] || got[0].Name != "Person mia" {
		t.Fatalf("people of the start form: %v", list.FieldPeople)
	}
	first := time.Now().AddDate(0, 0, 3).Format(time.DateOnly)
	var c struct {
		ID int64 `json:"id"`
	}
	people["mia"].must("POST", fmt.Sprintf("%s/elements/%d/instances", base, wf.ID), map[string]any{"data": map[string]any{"first": first}}, &c, 201)
	type view struct {
		CanSetDeadline bool                `json:"can_set_deadline"`
		DeadlinePeople []person            `json:"deadline_people"`
		FieldPeople    map[string][]person `json:"field_people"`
		DueAt          *time.Time          `json:"due_at"`
		Escalated      bool                `json:"escalated"`
		Events         []struct {
			Action string `json:"action"`
			Note   string `json:"note"`
		} `json:"events"`
	}
	// the form of "plan": the date that sets the deadline of "check" names gus
	var v view
	people["mia"].must("GET", fmt.Sprintf("%s/instances/%d", base, c.ID), nil, &v, 200)
	if got := v.FieldPeople["until"]; len(got) != 1 || got[0].ID != ids["gus"] {
		t.Fatalf("people of the form of the step: %v", v.FieldPeople)
	}
	if v.CanSetDeadline || len(v.DeadlinePeople) != 0 {
		t.Fatalf("the starter may change the deadline: %+v", v)
	}
	until := time.Now().AddDate(0, 0, 5).Format(time.DateOnly)
	people["mia"].must("POST", fmt.Sprintf("%s/instances/%d/actions", base, c.ID), map[string]any{"action": "ok", "data": map[string]any{"until": until}}, nil, 200)

	// who may not manage the cases may not change the deadline
	due := time.Now().Add(72 * time.Hour).UTC().Truncate(time.Minute)
	path := fmt.Sprintf("%s/instances/%d/deadline", base, c.ID)
	for name, cl := range map[string]*client{"the starter": people["mia"], "the assignee": people["gus"]} {
		if code := cl.do("POST", path, map[string]any{"due_at": due}, nil); code != 403 {
			t.Errorf("%s changes the deadline: %d, want 403", name, code)
		}
	}
	admin.must("GET", fmt.Sprintf("%s/instances/%d", base, c.ID), nil, &v, 200)
	if !v.CanSetDeadline || len(v.DeadlinePeople) != 1 || v.DeadlinePeople[0].ID != ids["gus"] || v.DueAt == nil {
		t.Fatalf("the administrator's view: %+v", v)
	}
	for name, at := range map[string]time.Time{"in the past": time.Now().Add(-time.Hour), "too far ahead": time.Now().AddDate(3, 0, 0)} {
		if code := admin.do("POST", path, map[string]any{"due_at": at}, nil); code != 400 {
			t.Errorf("a deadline %s: %d, want 400", name, code)
		}
	}
	// an escalated case: the new deadline undoes the escalation
	if _, err := e.app.DB.Exec(ctx, `UPDATE plugin_workflow_instances SET escalated = true, warned = 1, check_at = NULL WHERE id = $1`, c.ID); err != nil {
		t.Fatal(err)
	}
	admin.must("POST", path, map[string]any{"due_at": due, "note": "everyone is free then"}, &v, 200)
	if v.DueAt == nil || !v.DueAt.Equal(due) || v.Escalated {
		t.Fatalf("after the change: %+v", v)
	}
	var warned int
	var check *time.Time
	if err := e.app.DB.QueryRow(ctx, `SELECT warned, check_at FROM plugin_workflow_instances WHERE id = $1`, c.ID).Scan(&warned, &check); err != nil {
		t.Fatal(err)
	}
	if warned != 0 || check == nil || !check.Equal(due.Add(-24*time.Hour)) {
		t.Fatalf("the warnings start again: warned %d, next check %v", warned, check)
	}
	admin.must("GET", fmt.Sprintf("%s/instances/%d", base, c.ID), nil, &v, 200)
	noted := 0
	for _, ev := range v.Events {
		if ev.Action == "deadline" && ev.Note == "everyone is free then" {
			noted++
		}
	}
	if noted != 1 {
		t.Fatalf("the event of the change: %+v", v.Events)
	}
	var audited int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'workflow.deadline' AND entity_id = $1`, c.ID).Scan(&audited); err != nil || audited != 1 {
		t.Fatalf("audit entries: %d %v", audited, err)
	}
	// a closed case keeps its deadline
	people["gus"].must("POST", fmt.Sprintf("%s/instances/%d/actions", base, c.ID), map[string]any{"action": "ok"}, nil, 200)
	if code := admin.do("POST", path, map[string]any{"due_at": due}, nil); code != 409 {
		t.Errorf("the deadline of a closed case: %d, want 409", code)
	}
}
