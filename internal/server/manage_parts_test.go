package server_test

import (
	"fmt"
	"slices"
	"testing"
)

// TestManageParts: each part of managing a category can be given alone and
// allows exactly its part; manage includes all of them; changing permissions
// stays with manage itself (decision of the owner of 03.12.2026).
func TestManageParts(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var space, sub cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Team"}}, &space, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"parent_id": space.ID, "titles": map[string]string{"en": "Projects"}}, &sub, 201)
	pw := "Passw0rd!Passw0rd"
	// one person per part (with view), and a manager
	parts := []string{"core.categories.settings", "core.categories.look", "core.categories.policy", "core.categories.content",
		"core.categories.archive", "core.categories.delete", "core.categories.members", "core.templates.manage", "core.insights.view", "core.export.category"}
	people := map[string]*client{}
	for i, part := range append(slices.Clone(parts), "manage") {
		var u struct {
			ID int64 `json:"id"`
		}
		name := fmt.Sprintf("p%d", i)
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": name, "password": pw, "display_name": name, "email": name + "@example.com"}, &u, 201)
		rule := map[string]any{"subject_type": "user", "subject_id": u.ID, "permissions": 1, "actions": []string{part}}
		if part == "manage" {
			rule = map[string]any{"subject_type": "user", "subject_id": u.ID, "preset": "manager"}
		}
		admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", space.ID), rule, nil, 201)
		c := e.client()
		c.login(name, pw)
		people[part] = c
	}
	// the parts the category says the caller has
	type withParts struct {
		Category struct {
			Parts []string `json:"parts"`
		} `json:"category"`
	}
	for _, part := range parts {
		var got withParts
		people[part].must("GET", fmt.Sprintf("/api/v1/categories/%d", sub.ID), nil, &got, 200)
		if !slices.Equal(got.Category.Parts, []string{part}) {
			t.Fatalf("%s: parts %v", part, got.Category.Parts)
		}
	}
	var all withParts
	people["manage"].must("GET", fmt.Sprintf("/api/v1/categories/%d", sub.ID), nil, &all, 200)
	if len(all.Category.Parts) != len(parts) {
		t.Fatalf("manager: parts %v", all.Category.Parts)
	}
	// every request with the one part that allows it; all others are refused
	type call struct {
		part, method, path string
		body               any
		want               int
	}
	settings := fmt.Sprintf("/api/v1/categories/%d/settings", sub.ID)
	calls := []call{
		{"core.categories.settings", "PUT", fmt.Sprintf("/api/v1/categories/%d", sub.ID), map[string]any{"titles": map[string]string{"en": "Projects 2027"}}, 200},
		{"core.categories.look", "PUT", fmt.Sprintf("/api/v1/categories/%d", sub.ID), map[string]any{"template": ""}, 200},
		{"core.categories.look", "PUT", settings, map[string]any{"accent": "#0b5cad", "shortcuts": []any{}, "allowed_types": []string{}, "allowed_macros": []string{}}, 200},
		{"core.categories.policy", "PUT", fmt.Sprintf("/api/v1/categories/%d", sub.ID), map[string]any{"classification": 1}, 200},
		{"core.categories.policy", "PUT", settings, map[string]any{"accent": "#0b5cad", "language": "en", "shortcuts": []any{}, "allowed_types": []string{}, "allowed_macros": []string{}}, 200},
		{"core.categories.content", "POST", "/api/v1/categories", map[string]any{"parent_id": sub.ID, "titles": map[string]string{"en": "Below"}}, 201},
		{"core.categories.members", "GET", fmt.Sprintf("/api/v1/categories/%d/access-requests", sub.ID), nil, 200},
		{"core.insights.view", "GET", fmt.Sprintf("/api/v1/categories/%d/insights", sub.ID), nil, 200},
		{"core.templates.manage", "POST", "/api/v1/templates", map[string]any{"name": "Minutes", "type": "core.html", "space_id": sub.ID,
			"body": map[string]any{"format": "markdown", "source": "## Agenda"}}, 201},
	}
	for _, c := range calls {
		// first everybody without the part (a change that went through
		// once would change nothing the second time), then the part itself
		for _, part := range parts {
			if part == c.part {
				continue
			}
			if code := people[part].do(c.method, c.path, c.body, nil); code != 403 {
				t.Fatalf("%s %s with %s: %d, want 403", c.method, c.path, part, code)
			}
		}
		if code := people[c.part].do(c.method, c.path, c.body, nil); code != c.want {
			t.Fatalf("%s %s with %s: %d, want %d", c.method, c.path, c.part, code, c.want)
		}
		if c.method != "POST" { // creating twice would clash
			if code := people["manage"].do(c.method, c.path, c.body, nil); code != c.want {
				t.Fatalf("%s %s by the manager: %d, want %d", c.method, c.path, code, c.want)
			}
		}
	}
	// what replaces inherited settings or decides access needs manage itself
	for _, part := range parts {
		if code := people[part].do("POST", "/api/v1/categories", map[string]any{"parent_id": sub.ID, "titles": map[string]string{"en": "Own"},
			"rules": []any{map[string]any{"subject_type": "authenticated", "permissions": 1}}}, nil); code != 403 {
			t.Fatalf("subcategory with rules by %s: %d", part, code)
		}
		if code := people[part].do("GET", fmt.Sprintf("/api/v1/categories/%d/acl", sub.ID), nil, nil); code != 403 {
			t.Fatalf("rules read by %s: %d", part, code)
		}
		if code := people[part].do("PUT", fmt.Sprintf("/api/v1/categories/%d", sub.ID), map[string]any{"guest_visible": true}, nil); code != 403 {
			t.Fatalf("guests allowed by %s: %d", part, code)
		}
		if code := people[part].do("POST", fmt.Sprintf("/api/v1/categories/%d/move", sub.ID), map[string]any{"parent_id": 0}, nil); code != 403 && code != 400 {
			t.Fatalf("moved by %s: %d", part, code)
		}
	}
	// the export with its part (and the manager), nobody else
	for _, part := range append(slices.Clone(parts), "manage") {
		resp, _ := people[part].raw(fmt.Sprintf("/api/v1/categories/%d/export", sub.ID), nil)
		want := 403
		if part == "core.export.category" || part == "manage" {
			want = 200
		}
		if resp.StatusCode != want {
			t.Fatalf("export with %s: %d, want %d", part, resp.StatusCode, want)
		}
	}
	// parts are given on categories only, never on a page
	var page elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": sub.ID, "type": "core.html", "title": "Plan", "body": htmlBody("<p>x</p>")}, &page, 201)
	if code := admin.do("POST", fmt.Sprintf("/api/v1/elements/%d/acl", page.ID), map[string]any{"subject_type": "authenticated", "permissions": 1,
		"actions": []string{"core.categories.delete"}}, nil); code != 400 {
		t.Fatalf("part on a page: %d", code)
	}
	// archive, then delete: each with its part only
	for _, part := range parts {
		if part == "core.categories.archive" {
			continue
		}
		if code := people[part].do("POST", fmt.Sprintf("/api/v1/categories/%d/archive", sub.ID), map[string]any{"archived": true}, nil); code != 403 {
			t.Fatalf("archived by %s: %d", part, code)
		}
	}
	people["core.categories.archive"].must("POST", fmt.Sprintf("/api/v1/categories/%d/archive", sub.ID), map[string]any{"archived": true}, nil, 200)
	// on an archived category only restoring, insights and export remain
	for part, want := range map[string][]string{"core.categories.look": {}, "core.categories.archive": {"core.categories.archive"}, "core.insights.view": {"core.insights.view"}} {
		var got withParts
		people[part].must("GET", fmt.Sprintf("/api/v1/categories/%d", sub.ID), nil, &got, 200)
		if !slices.Equal(got.Category.Parts, want) {
			t.Fatalf("archived, %s: parts %v", part, got.Category.Parts)
		}
	}
	// restoring works on the archived category with the part alone
	people["core.categories.archive"].must("POST", fmt.Sprintf("/api/v1/categories/%d/archive", sub.ID), map[string]any{"archived": false}, nil, 200)
	for _, part := range parts {
		if part == "core.categories.delete" {
			continue
		}
		if code := people[part].do("DELETE", fmt.Sprintf("/api/v1/categories/%d", sub.ID), nil, nil); code != 403 {
			t.Fatalf("deleted by %s: %d", part, code)
		}
	}
	people["core.categories.delete"].must("DELETE", fmt.Sprintf("/api/v1/categories/%d", sub.ID), nil, nil, 204)
}
