package server_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// TestSiteStatsInstances: statistics are elements placed in a category.
// Creating them needs site.stats.manage (a manager of the category does
// not have it), one per category; the nearest statistics above a page
// count it, nothing is mixed; where none apply, nothing is counted; only
// the statistics of the whole site count search terms; deleting
// statistics hands the area back to those above at once.
func TestSiteStatsInstances(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("POST", "/api/v1/admin/plugins/site.stats/enable", nil, nil, 204)
	var top, sub cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Top"}}, &top, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Sub"}, "parent_id": top.ID}, &sub, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", top.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	var upper, lower elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": top.ID, "type": "core.html", "title": "Upper", "body": htmlBody("<p>a</p>")}, &upper, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": sub.ID, "type": "core.html", "title": "Lower", "body": htmlBody("<p>b</p>")}, &lower, 201)
	var boss idResp
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "boss", "password": "Boss-Passw0rd!x"}, &boss, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", top.ID), map[string]any{"subject_type": "user", "subject_id": boss.ID, "preset": "manager"}, nil, 201)
	manager := e.client()
	manager.login("boss", "Boss-Passw0rd!x")
	guest := e.client()

	post := func(path, body string) {
		t.Helper()
		req, _ := http.NewRequest("POST", e.srv.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Requested-With", "ewiki")
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0")
		res, err := guest.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != 204 {
			t.Fatalf("%s: %d", path, res.StatusCode)
		}
	}
	hit := func(id int64) {
		t.Helper()
		post("/api/v1/x/site.stats/hit", fmt.Sprintf(`{"kind":"element","id":%d}`, id))
	}
	flush := func() {
		t.Helper()
		if err := e.app.Workers.RunOnce(ctx, "site.stats.flush"); err != nil {
			t.Fatal(err)
		}
	}
	count := func(id int64) int64 {
		t.Helper()
		flush()
		var n int64
		if err := e.app.DB.QueryRow(ctx, `SELECT coalesce(sum(count), 0) FROM plugin_stats_daily WHERE object_kind = 'element' AND object_id = $1`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	searches := func() int64 {
		t.Helper()
		flush()
		var n int64
		if err := e.app.DB.QueryRow(ctx, `SELECT coalesce(sum(count), 0) FROM plugin_stats_dims WHERE dim = 'search'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// enabled, but no statistics: nothing is counted
	hit(upper.ID)
	post("/api/v1/x/site.stats/searched", `{"query":"okapi","results":1}`)
	if count(upper.ID) != 0 || searches() != 0 {
		t.Fatal("counted without statistics")
	}
	// a manager of the category may not create statistics
	if code := manager.do("POST", "/api/v1/elements", map[string]any{"category_id": top.ID, "type": "site.stats", "lang": "en", "title": "Mine"}, nil); code != 403 {
		t.Fatalf("a manager created statistics: %d", code)
	}
	// statistics of the category Top, guests not counted below in Sub
	statsInstance(t, admin, top.ID)
	if code := admin.do("POST", "/api/v1/elements", map[string]any{"category_id": top.ID, "type": "site.stats", "lang": "en", "title": "Twice"}, nil); code != 409 {
		t.Fatalf("second statistics in one category: %d", code)
	}
	// nor change, move or delete them
	var topStats struct {
		ID  int64 `json:"id"`
		Rev int   `json:"rev"`
	}
	if err := e.app.DB.QueryRow(ctx, `SELECT id FROM elements WHERE type = 'site.stats' AND category_id = $1`, top.ID).Scan(&topStats.ID); err != nil {
		t.Fatal(err)
	}
	manager.must("GET", fmt.Sprintf("/api/v1/elements/%d?lang=en", topStats.ID), nil, &topStats, 200)
	if code := manager.do("PUT", fmt.Sprintf("/api/v1/elements/%d", topStats.ID), map[string]any{"lang": "en", "title": "Statistics",
		"body": map[string]any{"guests": "off"}, "base_rev": topStats.Rev}, nil); code != 403 {
		t.Fatalf("a manager changed statistics: %d", code)
	}
	if code := manager.do("DELETE", fmt.Sprintf("/api/v1/elements/%d", topStats.ID), nil, nil); code != 403 {
		t.Fatalf("a manager deleted statistics: %d", code)
	}
	lowerStats := statsInstance(t, admin, sub.ID)
	lowerStats(map[string]any{"guests": "off"})
	hit(upper.ID)
	hit(lower.ID)
	if count(upper.ID) != 1 || count(lower.ID) != 0 {
		t.Fatalf("the nearest statistics apply: upper %d, lower %d", count(upper.ID), count(lower.ID))
	}
	// search terms only by the statistics of the whole site
	post("/api/v1/x/site.stats/searched", `{"query":"okapi","results":1}`)
	if searches() != 0 {
		t.Fatal("a search counted without statistics of the whole site")
	}
	statsInstance(t, admin, 0)
	post("/api/v1/x/site.stats/searched", `{"query":"okapi","results":1}`)
	if searches() != 1 {
		t.Fatal("a search not counted by the statistics of the whole site")
	}
	// the list: all three, the whole site first
	var list struct {
		Instances []struct {
			CategoryID int64 `json:"category_id"`
		} `json:"instances"`
	}
	admin.must("GET", "/api/v1/x/site.stats/instances?lang=en", nil, &list, 200)
	if len(list.Instances) != 3 || list.Instances[0].CategoryID != 0 {
		t.Fatalf("instances: %+v", list)
	}
	manager.must("GET", "/api/v1/x/site.stats/instances", nil, nil, 403)
	// statistics are hidden: not in the lists, feeds or the search of their
	// category (only reachable by their address)
	var pages struct {
		Items []struct {
			Type   string `json:"type"`
			Hidden bool   `json:"hidden"`
		} `json:"items"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements?category=%d", sub.ID), nil, &pages, 200)
	for _, p := range pages.Items {
		if p.Type == "site.stats" && !p.Hidden {
			t.Fatal("statistics not hidden in their category")
		}
	}
	// deleted: those of Top count Sub again, at once
	var lowerID int64
	if err := e.app.DB.QueryRow(ctx, `SELECT id FROM elements WHERE type = 'site.stats' AND category_id = $1`, sub.ID).Scan(&lowerID); err != nil {
		t.Fatal(err)
	}
	admin.must("DELETE", fmt.Sprintf("/api/v1/elements/%d", lowerID), nil, nil, 204)
	hit(lower.ID)
	if count(lower.ID) != 1 {
		t.Fatal("the statistics above do not count after deleting the lower ones")
	}
}
