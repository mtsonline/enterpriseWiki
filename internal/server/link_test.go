package server_test

import (
	"fmt"
	"strings"
	"testing"
)

// TestLinkElement covers the link element (content.link): an entry that
// leads to a page of the wiki (only for those who may view it) or to an
// http(s) address; other schemes, addresses with a password, both targets
// at once, links to links and to blocks, and pages the person saving may
// not view are refused.
func TestLinkElement(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var open, closed cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Links"}}, &open, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Board"}}, &closed, 201)
	var page, secret, toPage, toSecret, toWeb, block elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Travel policy", "body": htmlBody("<p>x</p>")}, &page, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": closed.ID, "type": "core.html", "title": "Board minutes", "body": htmlBody("<p>x</p>")}, &secret, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "content.link", "title": "Travel",
		"body": map[string]any{"element_id": page.ID}}, &toPage, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "content.link", "title": "Minutes",
		"body": map[string]any{"element_id": secret.ID}}, &toSecret, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "content.link", "title": "Example",
		"body": map[string]any{"url": " https://www.example.com/docs/ "}}, &toWeb, 201)

	type view struct {
		Link        string   `json:"link"`
		HTML        string   `json:"html"`
		URL         string   `json:"url"`
		Permissions []string `json:"permissions"`
	}
	get := func(c *client, id int64) view {
		t.Helper()
		var v view
		c.must("GET", fmt.Sprintf("/api/v1/elements/%d?lang=en", id), nil, &v, 200)
		return v
	}
	target := get(admin, page.ID)
	if v := get(admin, toPage.ID); v.Link == "" || v.Link != target.URL && v.Link != fmt.Sprintf("/e/%d", page.ID) || !strings.Contains(v.HTML, `href="`+v.Link+`"`) {
		t.Fatalf("link to a page: %+v (page at %q)", v, target.URL)
	}
	if v := get(admin, toWeb.ID); v.Link != "https://www.example.com/docs/" || !strings.Contains(v.HTML, `rel="noopener noreferrer"`) {
		t.Fatalf("link to an address: %+v", v)
	}

	// a reader of the links who may not view the board: no target, a note
	var u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "lea", "password": "Lea-Passw0rd!xy"}, &u, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": u.ID, "permissions": 1}, nil, 201)
	lea := e.client()
	lea.login("lea", "Lea-Passw0rd!xy")
	if v := get(lea, toSecret.ID); v.Link != "" || strings.Contains(v.HTML, "href") || strings.Contains(v.HTML, fmt.Sprint(secret.ID)) {
		t.Fatalf("a link to a page lea may not view: %+v", v)
	}
	if v := get(lea, toPage.ID); v.Link == "" {
		t.Fatalf("lea gets no target for a page she may view: %+v", v)
	}
	// … and cannot make one
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": u.ID, "permissions": 1 | 2 | 4}, nil, 201)
	if code := lea.do("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "content.link", "title": "Mine",
		"body": map[string]any{"element_id": secret.ID}}, nil); code != 400 {
		t.Fatalf("link to a page lea may not view: %d", code)
	}

	// what is refused
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.block", "title": "Contact", "body": htmlBody("<p>x</p>")}, &block, 201)
	for name, body := range map[string]map[string]any{
		"javascript":   {"url": "javascript:alert(1)"},
		"data":         {"url": "data:text/html,<script>alert(1)</script>"},
		"relative":     {"url": "/admin"},
		"no host":      {"url": "https:///path"},
		"password":     {"url": "https://user:secret@example.com/"},
		"both":         {"url": "https://example.com/", "element_id": page.ID},
		"too long":     {"url": "https://example.com/" + strings.Repeat("a", 2100)},
		"link to link": {"element_id": toWeb.ID},
		"block":        {"element_id": block.ID},
		"missing":      {"element_id": 999999},
		"unknown key":  {"href": "https://example.com/"},
	} {
		if code := admin.do("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "content.link", "title": name, "body": body}, nil); code != 400 {
			t.Errorf("link %s: %d", name, code)
		}
	}
	// an empty link (just created) leads nowhere
	var empty elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "content.link", "title": "Later", "body": map[string]any{}}, &empty, 201)
	if v := get(admin, empty.ID); v.Link != "" {
		t.Fatalf("empty link: %+v", v)
	}
}
