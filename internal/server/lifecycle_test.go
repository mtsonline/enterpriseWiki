package server_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestElementExpiry covers the expiry date of elements (decision of the
// project owner, 11.12.2026; the first part of the lifecycle rules): who
// may edit sets it, checked as for the action (moving, the trash); the
// notice before it goes to the creator and the person who set it; at the
// date the action runs with the rights of that person, and does not run
// when the person has lost them.
func TestElementExpiry(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var c, archive cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Notices"}}, &c, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Archive"}}, &archive, 201)
	var ed struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "eda", "password": "Eda-Passw0rd!xy"}, &ed, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "user", "subject_id": ed.ID, "permissions": 1 | 2 | 4}, nil, 201)
	eda := e.client()
	eda.login("eda", "Eda-Passw0rd!xy")
	mk := func(cl *client, title string) int64 {
		var p elem
		cl.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": title, "body": htmlBody("<p>x</p>")}, &p, 201)
		return p.ID
	}
	hideMe, tagMe, moveMe, trashMe := mk(eda, "Summer party"), mk(admin, "Old prices"), mk(admin, "Project 2025"), mk(admin, "Draft rules")
	future := time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)
	set := func(cl *client, id int64, body map[string]any, want int) {
		t.Helper()
		body["due_at"] = future
		cl.must("PUT", fmt.Sprintf("/api/v1/elements/%d/lifecycle", id), body, nil, want)
	}
	// what is refused
	set(admin, tagMe, map[string]any{"action": "explode"}, 400)
	set(admin, tagMe, map[string]any{"action": "tag", "tag": ""}, 400)
	set(admin, moveMe, map[string]any{"action": "move", "target_category": c.ID}, 400)
	set(admin, moveMe, map[string]any{"action": "move"}, 400)
	set(admin, hideMe, map[string]any{"action": "hide", "notify_days": 400}, 400)
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d/lifecycle", hideMe), map[string]any{"action": "hide", "due_at": "2001-01-01T00:00:00Z"}, nil, 400)
	// eda may not move into the archive: refused when she sets it
	set(eda, hideMe, map[string]any{"action": "move", "target_category": archive.ID}, 403)
	// a reader may not set it
	var rd struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "rolf", "password": "Rolf-Passw0rd!xy"}, &rd, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "user", "subject_id": rd.ID, "permissions": 1}, nil, 201)
	rolf := e.client()
	rolf.login("rolf", "Rolf-Passw0rd!xy")
	set(rolf, hideMe, map[string]any{"action": "hide"}, 403)
	if c := rolf.do("GET", fmt.Sprintf("/api/v1/elements/%d/lifecycle", hideMe), nil, nil); c != 403 {
		t.Fatalf("a reader read the expiry date: %d", c)
	}

	// the dates: eda hides her page, the admin tags, moves and trashes
	set(eda, hideMe, map[string]any{"action": "hide", "notify_days": 3}, 200)
	set(admin, tagMe, map[string]any{"action": "tag", "tag": "Outdated"}, 200)
	set(admin, moveMe, map[string]any{"action": "move", "target_category": archive.ID, "notify_days": 0}, 200)
	set(admin, trashMe, map[string]any{"action": "trash"}, 200)
	var got struct {
		Lifecycle *struct {
			Action     string `json:"action"`
			Tag        string `json:"tag"`
			NotifyDays int    `json:"notify_days"`
			SetBy      string `json:"set_by"`
		} `json:"lifecycle"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d/lifecycle", tagMe), nil, &got, 200)
	if got.Lifecycle == nil || got.Lifecycle.Action != "tag" || got.Lifecycle.Tag != "outdated" || got.Lifecycle.NotifyDays != 7 {
		t.Fatalf("expiry of tagMe: %+v", got.Lifecycle)
	}

	run := func() {
		t.Helper()
		if err := e.app.Workers.RunOnce(context.Background(), "elements.lifecycle"); err != nil {
			t.Fatal(err)
		}
	}
	db := func(sql string, args ...any) {
		t.Helper()
		if _, err := e.app.DB.Exec(context.Background(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	// the notice ahead: the hidden page of eda is due in 2 days, 3 days notice → eda (creator and setter) is told once
	run()
	inbox := func(cl *client) string {
		t.Helper()
		var p struct {
			Items []struct {
				Title string `json:"title"`
			} `json:"items"`
		}
		cl.must("GET", "/api/v1/me/inbox", nil, &p, 200)
		var b strings.Builder
		for _, it := range p.Items {
			b.WriteString(it.Title + "\n")
		}
		return b.String()
	}
	if n := strings.Count(inbox(eda), "“Summer party” expires on"); n != 1 {
		t.Fatalf("notices for eda: %d\n%s", n, inbox(eda))
	}
	run()
	if n := strings.Count(inbox(eda), "“Summer party” expires on"); n != 1 {
		t.Fatalf("the notice came twice")
	}

	// eda loses the right to edit before her date: nothing happens, the failure is logged
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"rules": []map[string]any{
		{"subject_type": "user", "subject_id": ed.ID, "permissions": 1}, {"subject_type": "user", "subject_id": rd.ID, "permissions": 1}}}, nil, 200)
	db(`UPDATE element_lifecycle SET due_at = now() - interval '1 second'`)
	run()
	type view struct {
		Hidden     bool     `json:"hidden"`
		Tags       []string `json:"tags"`
		CategoryID int64    `json:"category_id"`
	}
	var v view
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", hideMe), nil, &v, 200)
	if v.Hidden {
		t.Fatalf("hidden although eda may no longer edit it")
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", tagMe), nil, &v, 200)
	if len(v.Tags) != 1 || v.Tags[0] != "outdated" {
		t.Fatalf("tags at the date: %+v", v.Tags)
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", moveMe), nil, &v, 200)
	if v.CategoryID != archive.ID {
		t.Fatalf("not moved into the archive: %+v", v)
	}
	if c := admin.do("GET", fmt.Sprintf("/api/v1/elements/%d", trashMe), nil, nil); c != 404 {
		t.Fatalf("not in the trash: %d", c)
	}
	var left int
	if err := e.app.DB.QueryRow(context.Background(), `SELECT count(*) FROM element_lifecycle`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("dates left after the run: %d %v", left, err)
	}
	var failed int
	if err := e.app.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action='element.lifecycle_failed' AND entity_id=$1`, hideMe).Scan(&failed); err != nil || failed != 1 {
		t.Fatalf("failure not in the audit log: %d %v", failed, err)
	}
}
