package server_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// TestSiteStatsBlock: the statistics block shows the reads of its page or
// of its category (with subcategories, only pages the viewer may see); by
// default only to people who may see statistics, the others do not see it
// at all; who may see statistics and change the page releases the numbers
// to all readers (with an audit entry) and takes the release back.
func TestSiteStatsBlock(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("POST", "/api/v1/admin/plugins/site.stats/enable", nil, nil, 204)
	statsInstance(t, admin, 0)
	md := func(src string) map[string]any { return map[string]any{"format": "markdown", "source": src} }
	var open, sub, closed cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "authenticated", "permissions": 1}, nil, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"parent_id": open.ID, "titles": map[string]string{"en": "Sub"}}, &sub, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"parent_id": open.ID, "titles": map[string]string{"en": "Closed"}}, &closed, 201)
	// a rule of its own replaces the inherited ones: only otto reads it
	var otto struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "otto", "password": "Otto-Passw0rd!x", "display_name": "Otto"}, &otto, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", closed.ID), map[string]any{"subject_type": "user", "subject_id": otto.ID, "preset": "reader"}, nil, 201)
	var page, other, secret elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Counted",
		"body": md("Text.\n\n::stats{days=7 title=\"Reads\"}\n\n::stats{show=category days=30}\n")}, &page, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": sub.ID, "type": "core.html", "title": "Other walrus", "body": md("b")}, &other, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": closed.ID, "type": "core.html", "title": "Secret narwhal", "body": md("c")}, &secret, 201)
	var role, u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Statistics readers", "permissions": []string{"site.stats.view"}}, &role, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "vera", "password": "Vera-Passw0rd!x", "display_name": "Vera", "roles": []int64{role.ID}}, &u, 201)
	vera := e.client()
	vera.login("vera", "Vera-Passw0rd!x")
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "lena", "password": "Lena-Passw0rd!x", "display_name": "Lena"}, nil, 201)
	lena := e.client()
	lena.login("lena", "Lena-Passw0rd!x")
	guest := e.client()
	hit := func(c *client, id int64) {
		t.Helper()
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/x/site.stats/hit", strings.NewReader(fmt.Sprintf(`{"kind":"element","id":%d}`, id)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Requested-With", "ewiki")
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0")
		res, err := c.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
	}
	hit(guest, page.ID)
	hit(guest, page.ID)
	hit(guest, other.ID)
	hit(admin, secret.ID)
	if err := e.app.Workers.RunOnce(ctx, "site.stats.flush"); err != nil {
		t.Fatal(err)
	}
	view := func(c *client) string {
		t.Helper()
		var el elem
		c.must("GET", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, &el, 200)
		return el.HTML
	}

	// by default: who may see statistics sees it, the others not at all
	h := view(admin)
	if !strings.Contains(h, `class="ews-block"`) || !strings.Contains(h, "2 reads in the last 7 days") || !strings.Contains(h, ">Reads</h2>") ||
		!strings.Contains(h, `data-ew-widget="site.stats.public"`) || !strings.Contains(h, "4 reads in the last 30 days") || !strings.Contains(h, "Secret narwhal") {
		t.Fatalf("the administrator: %s", h)
	}
	h = view(vera) // may see statistics, may not change the page: no release
	if !strings.Contains(h, "3 reads in the last 30 days") || strings.Contains(h, "Secret narwhal") || !strings.Contains(h, "Other walrus") || strings.Contains(h, "data-ew-widget") {
		t.Fatalf("a reader of statistics: %s", h)
	}
	for name, c := range map[string]*client{"guest": guest, "lena": lena} {
		if h := view(c); strings.Contains(h, "ews-block") || strings.Contains(h, "reads in the last") {
			t.Fatalf("%s sees the block: %s", name, h)
		}
	}

	// the release: only who may see statistics and change the page
	lena.must("PUT", fmt.Sprintf("/api/v1/x/site.stats/elements/%d/public", page.ID), map[string]any{"public": true}, nil, 403)
	if code := vera.do("PUT", fmt.Sprintf("/api/v1/x/site.stats/elements/%d/public", page.ID), map[string]any{"public": true}, nil); code != 403 && code != 404 {
		t.Fatalf("release without the right to change the page: %d", code)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/x/site.stats/elements/%d/public", page.ID), map[string]any{}, nil, 400)
	admin.must("PUT", fmt.Sprintf("/api/v1/x/site.stats/elements/%d/public", page.ID), map[string]any{"public": true}, nil, 200)
	h = view(guest)
	if !strings.Contains(h, "2 reads in the last 7 days") || strings.Contains(h, "Secret narwhal") || strings.Contains(h, "data-ew-widget") {
		t.Fatalf("released, a guest: %s", h)
	}
	var audits int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'site.stats.public' AND entity_id = $1`, page.ID).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("audit of the release: %d %v", audits, err)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/x/site.stats/elements/%d/public", page.ID), map[string]any{"public": false}, nil, 200)
	if h := view(guest); strings.Contains(h, "ews-block") {
		t.Fatalf("taken back, a guest still sees it: %s", h)
	}
}
