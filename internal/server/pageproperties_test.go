package server_test

import (
	"fmt"
	"strings"
	"testing"
)

// TestPagePropertiesBlock covers the block "Page properties" (macro
// pageproperties, decision of the project owner, 03.12.2026): all or the
// chosen properties in their order, as a table, a list or a line, empty ones
// only on request, a property whose definition the reader may not see left
// out without a note, and the properties of another page only for those who
// may view that page.
func TestPagePropertiesBlock(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var c, closed cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Projects"}}, &c, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Board"}}, &closed, 201)
	def := func(body map[string]any) {
		admin.must("POST", "/api/v1/x/core.properties/defs", body, nil, 201)
	}
	var role struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Controllers"}, &role, 201)
	def(map[string]any{"category_id": c.ID, "key": "budget", "type": "integer", "labels": map[string]string{"en": "Budget"}})
	def(map[string]any{"category_id": c.ID, "key": "owner", "type": "text", "labels": map[string]string{"en": "Owner"}})
	def(map[string]any{"category_id": c.ID, "key": "phase", "type": "text", "labels": map[string]string{"en": "Phase"}})
	def(map[string]any{"category_id": c.ID, "key": "secret", "type": "text", "labels": map[string]string{"en": "Secret"},
		"view_subjects": []map[string]any{{"type": "role", "id": role.ID}}})
	def(map[string]any{"category_id": closed.ID, "key": "salary", "type": "integer", "labels": map[string]string{"en": "Salary"}})
	fields := func(values map[string]any) map[string]any {
		return map[string]any{"core.properties": map[string]any{"values": values}}
	}
	var board elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": closed.ID, "type": "core.html", "title": "Board", "body": htmlBody("<p>b</p>"),
		"fields": fields(map[string]any{"salary": 9876})}, &board, 201)
	src := "::pageproperties{show=selected keys=\"owner,budget,phase\"}\n\n" +
		"::pageproperties{layout=inline empty=true title=\"All of it\"}\n\n" +
		"::pageproperties{layout=list labels=false show=selected keys=\"secret\"}\n\n" +
		fmt.Sprintf("::pageproperties{page=%d}\n", board.ID)
	var p elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Alpha",
		"body":   map[string]any{"format": "markdown", "source": src},
		"fields": fields(map[string]any{"budget": 300, "owner": "Ada <b>", "secret": "Hidden value"})}, &p, 201)
	html := func(cl *client) string {
		t.Helper()
		var v struct {
			HTML string `json:"html"`
		}
		cl.must("GET", fmt.Sprintf("/api/v1/elements/%d?lang=en", p.ID), nil, &v, 200)
		return v.HTML
	}
	blocks := func(h string) []string {
		parts := strings.Split(h, `class="ewprop-block `)
		return parts[1:]
	}

	a := blocks(html(admin))
	if len(a) != 4 {
		t.Fatalf("blocks for the admin: %d", len(a))
	}
	// the chosen ones in their order, as a table, escaped, without the empty one
	if !strings.Contains(a[0], `<tr><th scope="row">Owner</th><td>Ada &lt;b&gt;</td></tr><tr><th scope="row">Budget</th><td>300</td></tr></tbody>`) ||
		strings.Contains(a[0], "Phase") || strings.Contains(a[0], "Secret") {
		t.Fatalf("chosen properties: %s", a[0])
	}
	// in one line, with the empty one and a heading (the admin sees the secret)
	if !strings.Contains(a[1], `ewprop-inline`) || !strings.Contains(a[1], "All of it") || !strings.Contains(a[1], "Phase:") || !strings.Contains(a[1], "Hidden value") {
		t.Fatalf("all in one line: %s", a[1])
	}
	if !strings.Contains(a[2], `<ul class="ewprop-values"><li>Hidden value</li></ul>`) {
		t.Fatalf("values only: %s", a[2])
	}
	if !strings.Contains(a[3], "Salary") || !strings.Contains(a[3], "9876") {
		t.Fatalf("another page: %s", a[3])
	}

	// a reader of the projects: no secret, nothing of the board, no note about either
	var u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "rob", "password": "Rob-Passw0rd!xy"}, &u, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "user", "subject_id": u.ID, "permissions": 1}, nil, 201)
	rob := e.client()
	rob.login("rob", "Rob-Passw0rd!xy")
	h := html(rob)
	if strings.Contains(h, "Hidden value") || strings.Contains(h, "Secret") || strings.Contains(h, "Salary") || strings.Contains(h, "9876") ||
		strings.Contains(h, fmt.Sprintf(`data-element="%d"`, board.ID)) {
		t.Fatalf("what rob may not see: %s", h)
	}
	r := blocks(h)
	if len(r) != 3 || !strings.Contains(r[0], "Ada &lt;b&gt;") || !strings.Contains(r[2], "No properties to show.") {
		t.Fatalf("blocks for rob: %q", r)
	}
}
