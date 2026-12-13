package server_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// TestSiteStatsProps: the properties of a page shown are counted per page
// and, with single visits, together; questions combine them, hide rare
// values as the statistics say, see only pages the asker may see; what a
// page reads from the device is kept only as allowed; old visits are
// deleted and old daily sums become sums of their month.
func TestSiteStatsProps(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("POST", "/api/v1/admin/plugins/site.stats/enable", nil, nil, 204)
	var open, closed cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "authenticated", "permissions": 1}, nil, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed"}}, &closed, 201)
	var page, other elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Page", "body": htmlBody("<p>a</p>")}, &page, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Other", "body": htmlBody("<p>b</p>")}, &other, 201)
	settings := statsInstance(t, admin, 0)
	settings(map[string]any{"min_count": 0, "device_props": "always"})
	guest := e.client()
	const firefox = "Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0"
	const safari = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.1 Safari/605.1.15"
	hit := func(id int64, ua, device string) {
		t.Helper()
		body := fmt.Sprintf(`{"kind":"element","id":%d,"lang":"de"%s}`, id, device)
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/x/site.stats/hit", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Requested-With", "ewiki")
		req.Header.Set("User-Agent", ua)
		res, err := guest.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != 204 {
			t.Fatalf("hit: %d", res.StatusCode)
		}
	}
	flush := func() {
		t.Helper()
		if err := e.app.Workers.RunOnce(ctx, "site.stats.flush"); err != nil {
			t.Fatal(err)
		}
	}
	type answer struct {
		Source   string `json:"source"`
		MinCount int    `json:"min_count"`
		Rows     []struct {
			Value string `json:"value"`
			Count int64  `json:"count"`
		} `json:"rows"`
		Hidden int `json:"hidden"`
	}
	ask := func(query string) answer {
		t.Helper()
		var a answer
		admin.must("GET", "/api/v1/x/site.stats/props?"+query, nil, &a, 200)
		return a
	}
	values := func(a answer) map[string]int64 {
		m := map[string]int64{}
		for _, r := range a.Rows {
			m[r.Value] = r.Count
		}
		return m
	}

	dev := `,"device":{"screen":"1920x1080","viewport":"1283x717","dpr":2,"scheme":"dark","touch":false,"motion":"full","tz":"Europe/Vienna"}`
	hit(page.ID, firefox, dev)
	hit(page.ID, firefox, "")
	hit(page.ID, safari, `,"device":{"screen":"99999x1","tz":"Not/A_Zone"}`)
	hit(other.ID, safari, "")
	flush()

	// one property per page, from the sums
	a := ask(fmt.Sprintf("dim=browser&scope=element&id=%d", page.ID))
	if v := values(a); a.Source != "sums" || v["Firefox"] != 2 || v["Safari"] != 1 || len(v) != 2 {
		t.Fatalf("browsers of the page: %+v", a)
	}
	// combined: the system of the visits with Safari, on the whole site
	a = ask("dim=os&filter=browser:Safari")
	if v := values(a); a.Source != "visits" || v["macOS"] != 2 || len(v) != 1 {
		t.Fatalf("systems with Safari: %+v", a)
	}
	// what the device told, checked and coarsened; invalid values are dropped
	a = ask("dim=viewport")
	if v := values(a); v["1300x700"] != 1 || len(v) != 1 {
		t.Fatalf("windows: %+v", a)
	}
	if v := values(ask("dim=tz")); v["Europe/Vienna"] != 1 || len(v) != 1 {
		t.Fatalf("time zones: %+v", v)
	}
	// rare values hidden as the statistics say
	settings(map[string]any{"min_count": 2, "device_props": "always"})
	a = ask(fmt.Sprintf("dim=browser&scope=element&id=%d", page.ID))
	if v := values(a); v["Firefox"] != 2 || len(v) != 1 || a.Hidden != 1 || a.MinCount != 2 {
		t.Fatalf("rare values: %+v", a)
	}
	// the device only after consent: nobody agreed here
	settings(map[string]any{"min_count": 0, "device_props": "consent"})
	hit(other.ID, firefox, dev)
	flush()
	if v := values(ask(fmt.Sprintf("dim=screen&scope=element&id=%d", other.ID))); len(v) != 0 {
		t.Fatalf("the device kept without consent: %+v", v)
	}
	// without single visits only the sums grow
	var visits int64
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM plugin_stats_visits`).Scan(&visits); err != nil || visits != 5 {
		t.Fatalf("visits: %d %v", visits, err)
	}
	settings(map[string]any{"visits": false, "min_count": 0})
	hit(other.ID, firefox, "")
	flush()
	var after int64
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM plugin_stats_visits`).Scan(&after); err != nil || after != visits {
		t.Fatalf("a visit kept although switched off: %d", after)
	}
	// only what the asker may see; nothing without the permission
	admin.must("GET", fmt.Sprintf("/api/v1/x/site.stats/props?dim=browser&scope=category&id=%d", closed.ID), nil, nil, 200) // the administrator sees it
	var u idResp
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "lena", "password": "Lena-Passw0rd!x"}, &u, 201)
	lena := e.client()
	lena.login("lena", "Lena-Passw0rd!x")
	lena.must("GET", "/api/v1/x/site.stats/props?dim=browser", nil, nil, 403)
	var role idResp
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Analysts", "permissions": []string{"site.stats.view"}}, &role, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"roles": []int64{role.ID}}, nil, 200)
	lena.must("GET", fmt.Sprintf("/api/v1/x/site.stats/props?dim=browser&scope=category&id=%d", closed.ID), nil, nil, 404)
	lena.must("GET", "/api/v1/x/site.stats/props?dim=nonsense", nil, nil, 400)
	// the CSV
	if code, body, _ := admin.fetch(t, fmt.Sprintf("/api/v1/x/site.stats/props?dim=browser&scope=element&id=%d&format=csv", page.ID)); code != 200 || !strings.Contains(string(body), "Firefox,2") {
		t.Fatalf("csv: %d %s", code, body)
	}

	// old single visits go, old daily sums become sums of their month
	if _, err := e.app.DB.Exec(ctx, `INSERT INTO plugin_stats_visits (at, instance_id, object_kind, object_id, audience, props)
		VALUES (now() - interval '91 days', (SELECT id FROM elements WHERE type = 'site.stats'), 'element', $1, 'guest', '{}')`, page.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.DB.Exec(ctx, `INSERT INTO plugin_stats_page_dims (day, object_kind, object_id, dim, value, count) VALUES
		(date_trunc('month', current_date - 450)::date + 4, 'element', $1, 'browser', 'Firefox', 2),
		(date_trunc('month', current_date - 450)::date + 9, 'element', $1, 'browser', 'Firefox', 3)`, page.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Workers.RunOnce(ctx, "site.stats.cleanup"); err != nil {
		t.Fatal(err)
	}
	var old, months int64
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM plugin_stats_visits WHERE at < now() - interval '90 days'`).Scan(&old); err != nil || old != 0 {
		t.Fatalf("old visits kept: %d %v", old, err)
	}
	if err := e.app.DB.QueryRow(ctx, `SELECT coalesce(sum(count), 0) FROM plugin_stats_page_dims
		WHERE day = date_trunc('month', current_date - 450)::date AND dim = 'browser' AND value = 'Firefox'`).Scan(&months); err != nil || months != 5 {
		t.Fatalf("old days as a month: %d %v", months, err)
	}
}
