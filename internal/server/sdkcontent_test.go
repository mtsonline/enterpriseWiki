package server_test

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/db"
)

// TestSDKContent: an SDK plugin (the example notes) reads pages and
// categories through the Content service with exactly the rights of the
// person who asks: a page or category they may not view answers like one
// that does not exist, lists hold only what they may view, and the
// subcategories only when asked for.
func TestSDKContent(t *testing.T) {
	program := filepath.Join(t.TempDir(), "notes")
	build := exec.Command("go", "build", "-o", program, "./examples/notes")
	build.Dir = "../../sdk"
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	manifest, err := filepath.Abs("../../sdk/examples/notes/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest,
			Grants: []string{"audit.write", "notify.send", "mail.send", "content.read", "users.read"}}}
	})
	t.Cleanup(func() {
		e.app.Instance.SDK.Stop()
		if err := db.ResetForTests(context.Background(), e.app.Instance.Shared); err != nil {
			t.Error(err)
		}
	})
	admin := e.client()
	admin.login("admin", adminPW)
	var role, alice, open, sub, closed, page, deep, secret idResp
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Note takers", "permissions": []string{"example.notes.use"}}, &role, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "alice", "password": "Pw-alice-Passw0rd!x", "roles": []int64{role.ID}}, &alice, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Sub"}, "parent_id": open.ID}, &sub, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed"}}, &closed, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": alice.ID, "preset": "reader"}, nil, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "lang": "en", "title": "Plan", "body": htmlBody("<p>The plan</p>")}, &page, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": sub.ID, "type": "core.html", "lang": "en", "title": "Detail", "body": htmlBody("<p>x</p>")}, &deep, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": closed.ID, "type": "core.html", "lang": "en", "title": "Secret", "body": htmlBody("<p>x</p>")}, &secret, 201)
	user := e.client()
	user.login("alice", "Pw-alice-Passw0rd!x")
	// what the API shows her: the plugin must show no more
	user.must("GET", fmt.Sprintf("/api/v1/categories/%d", closed.ID), nil, nil, 404)
	user.must("GET", fmt.Sprintf("/api/v1/elements/%d", secret.ID), nil, nil, 404)

	var one struct {
		ID       int64  `json:"id"`
		Title    string `json:"title"`
		Type     string `json:"type"`
		Category int64  `json:"category"`
		Path     string `json:"path"`
		HTML     string `json:"html"`
	}
	user.must("GET", fmt.Sprintf("/api/v1/x/example.notes/pages/%d", page.ID), nil, &one, 200)
	if one.ID != page.ID || one.Title != "Plan" || one.Type != "core.html" || one.Category != open.ID || one.Path == "" {
		t.Fatalf("the page: %+v", one)
	}
	if !strings.Contains(one.HTML, "The plan") {
		t.Fatalf("the page's content: %q", one.HTML)
	}
	// a page she may not view, and one that does not exist, answer alike
	user.must("GET", fmt.Sprintf("/api/v1/x/example.notes/pages/%d", secret.ID), nil, nil, 404)
	user.must("GET", "/api/v1/x/example.notes/pages/999999", nil, nil, 404)

	type list struct {
		Pages []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"pages"`
		Next string `json:"next"`
	}
	titles := func(l list) []string {
		out := []string{}
		for _, p := range l.Pages {
			out = append(out, p.Title)
		}
		return out
	}
	var l list
	user.must("GET", fmt.Sprintf("/api/v1/x/example.notes/categories/%d/pages", open.ID), nil, &l, 200)
	if got := titles(l); len(got) != 1 || got[0] != "Plan" || l.Next != "" {
		t.Fatalf("the pages of the category: %+v", l)
	}
	user.must("GET", fmt.Sprintf("/api/v1/x/example.notes/categories/%d/pages?sub=true", open.ID), nil, &l, 200)
	if got := titles(l); len(got) != 2 {
		t.Fatalf("with the subcategories: %+v", l)
	}
	user.must("GET", fmt.Sprintf("/api/v1/x/example.notes/categories/%d/pages?sub=true&type=content.blog", open.ID), nil, &l, 200)
	if len(l.Pages) != 0 {
		t.Fatalf("only pages of the type: %+v", l)
	}
	user.must("GET", fmt.Sprintf("/api/v1/x/example.notes/categories/%d/pages?sub=true&type=core.html", open.ID), nil, &l, 200)
	if len(l.Pages) != 2 {
		t.Fatalf("pages of the type: %+v", l)
	}
	// a category she may not view is not there
	user.must("GET", fmt.Sprintf("/api/v1/x/example.notes/categories/%d/pages", closed.ID), nil, nil, 404)
	// the administrator sees it
	admin.must("GET", fmt.Sprintf("/api/v1/x/example.notes/categories/%d/pages", closed.ID), nil, &l, 200)
	if got := titles(l); len(got) != 1 || got[0] != "Secret" {
		t.Fatalf("the administrator's list: %+v", l)
	}
	// pages one by one: the cursor leads through the list without gaps
	for i := range 21 {
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": closed.ID, "type": "core.html", "lang": "en",
			"title": fmt.Sprintf("More %02d", i), "body": htmlBody("<p>x</p>")}, nil, 201)
	}
	seen := map[string]bool{}
	cursor := ""
	for range 5 {
		admin.must("GET", fmt.Sprintf("/api/v1/x/example.notes/categories/%d/pages?cursor=%s", closed.ID, cursor), nil, &l, 200)
		for _, p := range l.Pages {
			if seen[p.ID] {
				t.Fatalf("page %s twice", p.ID)
			}
			seen[p.ID] = true
		}
		if cursor = l.Next; cursor == "" {
			break
		}
	}
	if len(seen) != 22 || cursor != "" {
		t.Fatalf("all pages through the cursor: %d, next %q", len(seen), cursor)
	}
	admin.must("GET", fmt.Sprintf("/api/v1/x/example.notes/categories/%d/pages?cursor=0", closed.ID), nil, nil, 400)
}
