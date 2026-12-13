package server_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// TestTaskList: a task list brings the task properties into its category
// (once, with the rights to define them), lists its tasks by due date with
// the filters, and its permissions apply: contributors add and change their
// own tasks, readers only read, and only those with "assign" give tasks to
// other people (on every way: quick entry, properties API, page editor).
func TestTaskList(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	type obj struct {
		ID         int64 `json:"id"`
		CategoryID int64 `json:"category_id"`
	}
	var home, other, list obj
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Project"}}, &home, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Elsewhere"}}, &other, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": home.ID, "type": "core.tasks", "title": "To do",
		"body": map[string]any{"category_id": home.ID, "recursive": true, "view": "list"}}, &list, 201)

	// the definitions are there, once (a second list does not add them again)
	defKeys := func(cat int64) []string {
		var d struct {
			Defs []struct {
				Key string `json:"key"`
				Own bool   `json:"own"`
			} `json:"defs"`
		}
		admin.must("GET", fmt.Sprintf("/api/v1/x/core.properties/defs?category=%d", cat), nil, &d, 200)
		var keys []string
		for _, x := range d.Defs {
			if strings.HasPrefix(x.Key, "task_") && x.Own {
				keys = append(keys, x.Key)
			}
		}
		slices.Sort(keys)
		return keys
	}
	want := []string{"task_assignees", "task_due", "task_priority", "task_start", "task_status"}
	if got := defKeys(home.ID); !slices.Equal(got, want) {
		t.Fatalf("definitions: %v", got)
	}
	var second obj
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": home.ID, "type": "core.tasks", "title": "Board",
		"body": map[string]any{"category_id": home.ID, "view": "board"}}, &second, 201)
	if got := defKeys(home.ID); !slices.Equal(got, want) {
		t.Fatalf("definitions after a second list: %v", got)
	}

	ids := map[string]int64{}
	for _, u := range []string{"ann", "bob", "cy", "eve"} {
		var x obj
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": u, "password": "Passw0rd!Passw0rd"}, &x, 201)
		ids[u] = x.ID
	}
	login := func(u string) *client {
		c := e.client()
		c.login(u, "Passw0rd!Passw0rd")
		return c
	}
	for _, c := range []int64{home.ID, other.ID} {
		admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c), map[string]any{"subject_type": "authenticated", "permissions": 1}, nil, 201)
		// eve creates pages here, but may not define properties
		admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c), map[string]any{"subject_type": "user", "subject_id": ids["eve"], "permissions": 1 | 2 | 4}, nil, 201)
	}
	rules := []map[string]any{
		{"subject_type": "user", "subject_id": ids["ann"], "actions": []string{"core.tasks.contribute"}},
		{"subject_type": "user", "subject_id": ids["bob"], "actions": []string{"core.tasks.contribute", "core.tasks.assign"}},
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d/rights", list.ID), map[string]any{"rules": rules}, nil, 200)
	ann, bob, cy, eve := login("ann"), login("bob"), login("cy"), login("eve")

	add := func(c *client, body map[string]any, code int) int64 {
		t.Helper()
		var x obj
		if got := c.do("POST", fmt.Sprintf("/api/v1/x/core.tasks/elements/%d/tasks", list.ID), body, &x); got != code {
			t.Fatalf("adding %v: %d, want %d", body, got, code)
		}
		return x.ID
	}
	// ann adds tasks for herself, never for others
	annsTask := add(ann, map[string]any{"title": "Write the report", "due": "2040-03-01", "assignees": []int64{ids["ann"]}}, 201)
	add(ann, map[string]any{"title": "For Bob", "assignees": []int64{ids["bob"]}}, 403)
	// bob assigns others
	bobsTask := add(bob, map[string]any{"title": "Book the room", "due": "2040-01-15", "priority": "high", "assignees": []int64{ids["ann"], ids["bob"]}}, 201)
	// cy only reads
	add(cy, map[string]any{"title": "Nope"}, 403)
	add(ann, map[string]any{"title": " "}, 400)

	type listed struct {
		Rows []struct {
			ID      int64          `json:"id"`
			Title   string         `json:"title"`
			Values  map[string]any `json:"values"`
			CanEdit bool           `json:"can_edit"`
		} `json:"rows"`
		Total     int  `json:"total"`
		CanAssign bool `json:"can_assign"`
		Info      struct {
			CanCreate bool `json:"can_create"`
		} `json:"info"`
	}
	tasks := func(c *client, q string) listed {
		t.Helper()
		var l listed
		c.must("GET", fmt.Sprintf("/api/v1/x/core.tasks/elements/%d/tasks?%s", list.ID, q), nil, &l, 200)
		return l
	}
	titles := func(l listed) []string {
		var out []string
		for _, r := range l.Rows {
			out = append(out, r.Title)
		}
		return out
	}
	// by due date; new tasks are open
	l := tasks(cy, "")
	if got := titles(l); !slices.Equal(got, []string{"Book the room", "Write the report"}) || l.Info.CanCreate || l.CanAssign {
		t.Fatalf("list for a reader: %v create=%v assign=%v", got, l.Info.CanCreate, l.CanAssign)
	}
	if l.Rows[0].Values["task_status"] != "open" || l.Rows[0].CanEdit {
		t.Fatalf("first task: %+v", l.Rows[0])
	}
	l = tasks(ann, "")
	if !l.Info.CanCreate || l.CanAssign {
		t.Fatalf("ann: create=%v assign=%v", l.Info.CanCreate, l.CanAssign)
	}
	// she may change her own task (through the list), not Bob's
	for _, r := range l.Rows {
		if r.CanEdit != (r.ID == annsTask) {
			t.Fatalf("ann may edit %q: %v", r.Title, r.CanEdit)
		}
	}
	if got := titles(tasks(bob, "mine=1")); !slices.Equal(got, []string{"Book the room"}) {
		t.Fatalf("bob's tasks: %v", got)
	}
	if got := titles(tasks(ann, "mine=1")); !slices.Equal(got, []string{"Book the room", "Write the report"}) {
		t.Fatalf("ann's tasks: %v", got)
	}

	// done with one click (properties API): her own task yes, Bob's no
	setProps := func(c *client, id int64, values map[string]any) int {
		return c.do("PUT", fmt.Sprintf("/api/v1/x/core.properties/elements/%d", id), map[string]any{"values": values}, nil)
	}
	if code := setProps(ann, annsTask, map[string]any{"task_status": "done"}); code != 200 {
		t.Fatalf("marking the own task done: %d", code)
	}
	if code := setProps(ann, bobsTask, map[string]any{"task_status": "done"}); code != 403 {
		t.Fatalf("marking another's task done: %d", code)
	}
	if got := titles(tasks(cy, "")); !slices.Equal(got, []string{"Book the room"}) {
		t.Fatalf("open tasks: %v", got)
	}
	if got := titles(tasks(cy, "done=1")); len(got) != 2 {
		t.Fatalf("with finished tasks: %v", got)
	}
	if got := titles(tasks(cy, "status=done")); !slices.Equal(got, []string{"Write the report"}) {
		t.Fatalf("finished tasks: %v", got)
	}

	// assigning on the other ways: the properties API and the page editor
	if code := setProps(ann, annsTask, map[string]any{"task_assignees": []int64{ids["ann"], ids["cy"]}}); code != 403 {
		t.Fatalf("ann gives her task to cy: %d", code)
	}
	if code := setProps(ann, annsTask, map[string]any{"task_assignees": nil}); code != 200 {
		t.Fatalf("ann removes herself: %d", code)
	}
	var page struct {
		Rev int `json:"rev"`
	}
	ann.must("GET", fmt.Sprintf("/api/v1/elements/%d", annsTask), nil, &page, 200)
	edit := map[string]any{"title": "Write the report", "body": htmlBody("<p>x</p>"), "base_rev": page.Rev,
		"fields": map[string]any{"core.properties": map[string]any{"values": map[string]any{"task_assignees": []int64{ids["eve"]}}}}}
	if code := ann.do("PUT", fmt.Sprintf("/api/v1/elements/%d", annsTask), edit, nil); code != 403 {
		t.Fatalf("assigning in the page editor: %d", code)
	}
	if code := setProps(bob, bobsTask, map[string]any{"task_assignees": []int64{ids["cy"]}}); code != 200 {
		t.Fatalf("bob reassigns: %d", code)
	}

	// the people a task is assigned to complete it with the permission
	// "complete tasks assigned to oneself", without changing anything else
	status := func(c *client, id int64, st string) int {
		return c.do("PUT", fmt.Sprintf("/api/v1/x/core.tasks/tasks/%d/status", id), map[string]any{"status": st}, nil)
	}
	if code := status(cy, bobsTask, "done"); code != 403 {
		t.Fatalf("cy completes without the permission: %d", code)
	}
	rules = append(rules, map[string]any{"subject_type": "user", "subject_id": ids["cy"], "actions": []string{"core.tasks.complete_assigned"}})
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d/rights", list.ID), map[string]any{"rules": rules}, nil, 200)
	var cyList struct {
		CanComplete bool `json:"can_complete_assigned"`
	}
	cy.must("GET", fmt.Sprintf("/api/v1/x/core.tasks/elements/%d/tasks", list.ID), nil, &cyList, 200)
	if !cyList.CanComplete {
		t.Fatal("the list does not tell cy that she may complete her tasks")
	}
	if code := status(cy, annsTask, "done"); code != 403 {
		t.Fatalf("cy completes a task not assigned to her: %d", code)
	}
	if code := status(cy, bobsTask, "no such status"); code != 400 {
		t.Fatalf("an unknown status: %d", code)
	}
	if code := status(cy, bobsTask, "done"); code != 200 {
		t.Fatalf("cy completes her task: %d", code)
	}
	if got := titles(tasks(cy, "status=done")); !slices.Contains(got, "Book the room") {
		t.Fatalf("finished tasks after cy completed hers: %v", got)
	}
	if code := setProps(cy, bobsTask, map[string]any{"task_priority": "low"}); code != 403 {
		t.Fatalf("cy changes more than the status: %d", code)
	}
	if code := status(e.client(), bobsTask, "open"); code != 401 {
		t.Fatalf("a guest changes a status: %d", code)
	}
	if code := status(bob, bobsTask, "open"); code != 200 {
		t.Fatalf("bob (who may change the task) sets the status: %d", code)
	}

	// a new list where the properties are not defined: only with the
	// rights to define them
	if code := eve.do("POST", "/api/v1/elements", map[string]any{"category_id": other.ID, "type": "core.tasks", "title": "Eve's",
		"body": map[string]any{"category_id": other.ID}}, nil); code != 403 {
		t.Fatalf("task list without the rights to define the properties: %d", code)
	}
	if got := defKeys(other.ID); len(got) != 0 {
		t.Fatalf("definitions left behind: %v", got)
	}
	// where they apply already, everybody who creates pages may add a list
	eve.must("POST", "/api/v1/elements", map[string]any{"category_id": home.ID, "type": "core.tasks", "title": "Eve's",
		"body": map[string]any{"category_id": home.ID}}, nil, 201)
}
