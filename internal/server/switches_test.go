package server_test

import (
	"fmt"
	"testing"
)

// TestFeatureSwitches: comments and reactions switched off on a category
// (and below), on a page or for the whole site (decision of 22.12.2026).
// The nearest switch counts, off for the site overrules everything; off
// shows nothing and refuses new entries, what was stored stays.
func TestFeatureSwitches(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var top, sub cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Talk"}}, &top, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Sub"}, "parent_id": top.ID}, &sub, 201)
	pw := "Passw0rd!Passw0rd"
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "amy", "password": pw, "display_name": "Amy", "email": "amy@example.com"}, nil, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", top.ID), map[string]any{"subject_type": "authenticated", "permissions": 1 | 2 | 4,
		"actions": commenting}, nil, 201)
	amy := e.client()
	amy.login("amy", pw)
	var page elem
	amy.must("POST", "/api/v1/elements", map[string]any{"category_id": sub.ID, "type": "core.html", "title": "Plan", "body": htmlBody("<p>x</p>")}, &page, 201)
	comments := fmt.Sprintf("/api/v1/x/core.comments/elements/%d/comments", page.ID)
	reactions := fmt.Sprintf("/api/v1/x/core.reactions/element/%d", page.ID)
	type listed struct {
		Comments []struct {
			ID int64 `json:"id"`
		} `json:"comments"`
		Off bool `json:"off"`
	}
	list := func() listed {
		t.Helper()
		var l listed
		amy.must("GET", comments, nil, &l, 200)
		return l
	}
	amy.must("POST", comments, map[string]any{"body": "first"}, nil, 201)
	amy.must("POST", reactions, map[string]any{"emoji": "👍"}, nil, 200)

	// off on the category above: off below, nothing shown, nothing new
	if code := amy.do("PUT", fmt.Sprintf("/api/v1/categories/%d/switches", top.ID), map[string]any{"core.comments": false}, nil); code != 403 {
		t.Fatalf("switched off without managing the category: %d", code)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d/switches", top.ID), map[string]any{"core.comments": false, "core.reactions": false}, nil, 200)
	if l := list(); !l.Off || len(l.Comments) != 0 {
		t.Fatalf("comments switched off on the category: %+v", l)
	}
	if code := amy.do("POST", comments, map[string]any{"body": "second"}, nil); code != 403 {
		t.Fatalf("comment where they are off: %d", code)
	}
	var sum struct {
		Reactions []any `json:"reactions"`
		Off       bool  `json:"off"`
	}
	amy.must("GET", reactions, nil, &sum, 200)
	if !sum.Off || len(sum.Reactions) != 0 {
		t.Fatalf("reactions switched off: %+v", sum)
	}
	if code := amy.do("POST", reactions, map[string]any{"emoji": "🎉"}, nil); code != 403 {
		t.Fatalf("reaction where they are off: %d", code)
	}

	// the page switches comments on again (the nearest counts), who edits it may
	var states []struct {
		ID   string `json:"id"`
		Own  *bool  `json:"own"`
		On   bool   `json:"on"`
		From string `json:"from"`
	}
	amy.must("PUT", fmt.Sprintf("/api/v1/elements/%d/switches", page.ID), map[string]any{"core.comments": true}, &states, 200)
	for _, s := range states {
		if s.ID == "core.comments" && (!s.On || s.From != "element") || s.ID == "core.reactions" && (s.On || s.From != "category" || s.Own != nil) {
			t.Fatalf("switches of the page: %+v", states)
		}
	}
	if l := list(); l.Off || len(l.Comments) != 1 {
		t.Fatalf("on again on the page, the comment kept: %+v", l)
	}

	// off for the whole site overrules the page
	admin.must("PUT", "/api/v1/x/core.comments/settings", map[string]any{"enabled": false}, nil, 200)
	if l := list(); !l.Off {
		t.Fatalf("off for the site: %+v", l)
	}
	amy.must("GET", fmt.Sprintf("/api/v1/elements/%d/switches", page.ID), nil, &states, 200)
	for _, s := range states {
		if s.ID == "core.comments" && (s.On || s.From != "site") {
			t.Fatalf("off for the site is shown: %+v", states)
		}
	}
	admin.must("PUT", "/api/v1/x/core.comments/settings", map[string]any{"enabled": true}, nil, 200)
	if l := list(); l.Off || len(l.Comments) != 1 {
		t.Fatalf("back on, nothing lost: %+v", l)
	}

	// as above again: the switch of the category counts
	amy.must("PUT", fmt.Sprintf("/api/v1/elements/%d/switches", page.ID), map[string]any{"core.comments": nil}, nil, 200)
	if l := list(); !l.Off {
		t.Fatalf("as the category again: %+v", l)
	}
	if code := amy.do("PUT", fmt.Sprintf("/api/v1/elements/%d/switches", page.ID), map[string]any{"core.nothing": false}, nil); code != 400 {
		t.Fatalf("unknown feature: %d", code)
	}
	var n int
	if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE action = 'feature.switch'`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("audit entries: %d %v", n, err)
	}
}
