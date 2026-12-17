package server_test

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKDeadlines (workflows): the deadline of a step stands in the
// calendar of the people directly assigned (decision of 17.12.2026), not
// of the members of an assigned group; a reassignment moves it to the new
// person, and it goes when the step is done.
func TestSDKDeadlines(t *testing.T) {
	ctx := context.Background()
	program := filepath.Join(t.TempDir(), "hello")
	build := exec.Command("go", "build", "-o", program, "./examples/hello")
	build.Dir = "../../sdk"
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	manifest, err := filepath.Abs("../../sdk/examples/hello/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest}}
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)
	const pw = "Passw0rd!Passw0rd"
	people := map[string]*client{}
	for _, n := range []string{"fred", "gus", "hal", "ben"} {
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": pw, "display_name": n, "email": n + "@example.com", "roles": []int64{}}, nil, 201)
		c := e.client()
		c.login(n, pw)
		people[n] = c
	}
	// everyone but fred writes into the calendar of the example service
	for _, n := range []string{"gus", "hal", "ben"} {
		people[n].must("PUT", "/api/v1/me/connections/example.hello/service-key/key", map[string]any{"key": n + "-key"}, nil, 204)
		people[n].must("PUT", "/api/v1/me/calendar", map[string]any{"plugin": "example.hello", "provider": "service-key"}, nil, 204)
	}
	var team struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/groups", map[string]any{"name": "team"}, &team, 201)
	var benID int64
	if err := e.app.DB.QueryRow(ctx, `SELECT id FROM users WHERE username = 'ben'`).Scan(&benID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.DB.Exec(ctx, `INSERT INTO user_groups (user_id, group_id) VALUES ($1, $2)`, benID, team.ID); err != nil {
		t.Fatal(err)
	}
	var w cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Workflows"}}, &w, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", w.ID), map[string]any{"subject_type": "authenticated", "permissions": 1}, nil, 201)
	var fredID int64
	if err := e.app.DB.QueryRow(ctx, `SELECT id FROM users WHERE username = 'fred'`).Scan(&fredID); err != nil {
		t.Fatal(err)
	}
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", w.ID), map[string]any{"subject_type": "user", "subject_id": fredID, "preset": "editor"}, nil, 201)
	var wf elem
	people["fred"].must("POST", "/api/v1/elements", map[string]any{"category_id": w.ID, "type": "workflow.process", "title": "Leave", "body": map[string]any{
		"fields": []any{}, "steps": []map[string]any{
			{"id": "check", "name": "Approve leave", "assignees": []map[string]string{{"type": "user", "value": "gus"}, {"type": "group", "value": "team"}},
				"actions":  []map[string]any{{"id": "ok", "label": "OK", "next": "done"}},
				"deadline": map[string]any{"hours": 48, "escalate": map[string]any{"action": "reassign", "assignee": map[string]string{"type": "user", "value": "hal"}}}},
			{"id": "done", "name": "Done", "type": "end", "outcome": "success"},
		}}}, &wf, 201)
	var c struct {
		ID int64 `json:"id"`
	}
	people["fred"].must("POST", fmt.Sprintf("/api/v1/x/workflow.process/elements/%d/instances", wf.ID), map[string]any{"data": map[string]any{}}, &c, 201)
	deliver := func() {
		t.Helper()
		if err := e.app.Workers.RunOnce(ctx, "plugin.calendar.deliver"); err != nil {
			t.Fatal(err)
		}
	}
	calendarOf := func(who string) []string {
		t.Helper()
		var g struct {
			Calendar map[string][]string `json:"calendar"`
		}
		admin.must("GET", "/api/v1/x/example.hello/greeting", nil, &g, 200)
		return g.Calendar[who]
	}
	deliver()
	got := calendarOf("gus")
	if len(got) != 1 || !strings.HasPrefix(got[0], fmt.Sprintf("workflow-%d-check-", c.ID)) || !strings.Contains(got[0], " Deadline: Approve leave – ") {
		t.Fatalf("gus's calendar: %v", got)
	}
	if got := calendarOf("ben"); len(got) != 0 {
		t.Fatalf("a member of the assigned group got the deadline: %v", got)
	}
	// the deadline passes: hal takes over, gus's event goes
	if _, err := e.app.DB.Exec(ctx, `UPDATE plugin_workflow_instances SET due_at = now() - interval '1 minute', check_at = now() - interval '1 minute' WHERE id = $1`, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Workers.RunOnce(ctx, "workflow.process.timers"); err != nil {
		t.Fatal(err)
	}
	deliver()
	if got := calendarOf("gus"); len(got) != 0 {
		t.Fatalf("gus is no longer assigned: %v", got)
	}
	if got := calendarOf("hal"); len(got) != 1 {
		t.Fatalf("hal took over: %v", got)
	}
	// done: the event goes
	people["hal"].must("POST", fmt.Sprintf("/api/v1/x/workflow.process/instances/%d/actions", c.ID), map[string]any{"action": "ok"}, nil, 200)
	deliver()
	if got := calendarOf("hal"); len(got) != 0 {
		t.Fatalf("after the step: %v", got)
	}
	var left int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM plugin_workflow_deadlines`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("deadlines noted after the end: %d %v", left, err)
	}
}
