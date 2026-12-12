package server_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// TestSiteStats: the statistics plugin counts pages shown as anonymous
// sums per day, only what the reader may see, never for a browser that
// asks not to be tracked (unless switched off), not at all when set off;
// counting "after consent" counts only after consent; who read a page is
// kept only with the consent to it and deleted when it is withdrawn; the
// answer of a report is always the same; seeing needs the permissions.
func TestSiteStats(t *testing.T) {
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
	var page, secret elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Read me", "body": htmlBody("<p>a</p>")}, &page, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": closed.ID, "type": "core.html", "title": "Secret", "body": htmlBody("<p>b</p>")}, &secret, 201)
	var u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "lena", "password": "Lena-Passw0rd!x", "display_name": "Lena"}, &u, 201)
	lena := e.client()
	lena.login("lena", "Lena-Passw0rd!x")
	guest := e.client()

	hitKind := func(c *client, kind string, id int64, header ...string) {
		t.Helper()
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/x/site.stats/hit", strings.NewReader(fmt.Sprintf(`{"kind":%q,"id":%d}`, kind, id)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Requested-With", "ewiki")
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0")
		for i := 0; i+1 < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		res, err := c.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != 204 {
			t.Fatalf("hit: %d", res.StatusCode)
		}
	}
	hit := func(c *client, id int64, header ...string) {
		t.Helper()
		hitKind(c, "element", id, header...)
	}
	flush := func() {
		t.Helper()
		if err := e.app.Workers.RunOnce(ctx, "site.stats.flush"); err != nil {
			t.Fatal(err)
		}
	}
	count := func(id int64, audience string) int64 {
		t.Helper()
		var n int64
		if err := e.app.DB.QueryRow(ctx, `SELECT coalesce(sum(count), 0) FROM plugin_stats_daily WHERE object_kind = 'element' AND object_id = $1 AND audience = $2`, id, audience).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	settings := func(v map[string]any) {
		t.Helper()
		admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"site.stats": v}}, nil, 200)
	}

	// by default: anonymous sums for guests and signed-in people
	hit(guest, page.ID)
	hit(guest, page.ID)
	hit(lena, page.ID)
	hit(guest, secret.ID)               // not visible: not counted, same answer
	hit(guest, page.ID, "Sec-GPC", "1") // asks not to be tracked
	hit(guest, page.ID+100000)          // does not exist: same answer
	flush()
	if g, us := count(page.ID, "guest"), count(page.ID, "user"); g != 2 || us != 1 {
		t.Fatalf("counted %d guests, %d people", g, us)
	}
	if count(secret.ID, "guest") != 0 {
		t.Fatal("a page the reader may not see was counted")
	}
	// categories alike: only one the reader may see
	hitKind(guest, "category", open.ID)
	hitKind(guest, "category", closed.ID)
	flush()
	cats := map[int64]int64{}
	rows, err := e.app.DB.Query(ctx, `SELECT object_id, sum(count) FROM plugin_stats_daily WHERE object_kind = 'category' GROUP BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id, n int64
		if err := rows.Scan(&id, &n); err != nil {
			t.Fatal(err)
		}
		cats[id] = n
	}
	rows.Close()
	if cats[open.ID] != 1 || cats[closed.ID] != 0 {
		t.Fatalf("categories counted: %v", cats)
	}

	// off for guests; Do Not Track counts when the respect is switched off
	settings(map[string]any{"guests": "off", "respect_gpc": false})
	hit(guest, page.ID)
	hit(lena, page.ID, "DNT", "1")
	flush()
	if g, us := count(page.ID, "guest"), count(page.ID, "user"); g != 2 || us != 2 {
		t.Fatalf("after the settings: %d guests, %d people", g, us)
	}

	// only after consent: nothing until the person agreed
	settings(map[string]any{"users": "consent", "readers": true})
	admin.must("PUT", "/api/v1/admin/consent", map[string]any{"purposes": map[string]any{
		"site.stats.counting": map[string]any{"enabled": true}, "site.stats.readers": map[string]any{"enabled": true}}}, nil, 200)
	hit(lena, page.ID)
	flush()
	if count(page.ID, "user") != 2 {
		t.Fatal("counted without consent")
	}
	for _, p := range []string{"site.stats.counting", "site.stats.readers"} {
		lena.must("POST", "/api/v1/me/consent", map[string]any{"kind": "purpose", "purpose": p, "version": 1, "granted": true}, nil, 200)
	}
	hit(lena, page.ID)
	flush()
	if count(page.ID, "user") != 3 {
		t.Fatal("not counted after consent")
	}

	// seeing the statistics needs the permission
	lena.must("GET", "/api/v1/x/site.stats/summary", nil, nil, 403)
	var sum struct {
		PerDay []struct {
			Guests int64 `json:"guests"`
			Users  int64 `json:"users"`
		} `json:"per_day"`
		Top []struct {
			ID    int64 `json:"id"`
			Count int64 `json:"count"`
		} `json:"top"`
	}
	// the sums per day hold pages and categories (2 + 1 guests)
	admin.must("GET", "/api/v1/x/site.stats/summary?days=7", nil, &sum, 200)
	if len(sum.PerDay) != 7 || sum.PerDay[6].Guests != 3 || sum.PerDay[6].Users != 3 || len(sum.Top) == 0 || sum.Top[0].ID != page.ID {
		t.Fatalf("summary: %+v", sum)
	}
	// who read it: lena, who agreed
	var readers struct {
		Readers []struct {
			UserID int64 `json:"user_id"`
		} `json:"readers"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/x/site.stats/elements/%d/readers", page.ID), nil, &readers, 200)
	if len(readers.Readers) != 1 || readers.Readers[0].UserID != u.ID {
		t.Fatalf("readers: %+v", readers)
	}
	lena.must("GET", fmt.Sprintf("/api/v1/x/site.stats/elements/%d/readers", page.ID), nil, nil, 403)
	// withdrawn: deleted at the next cleanup
	lena.must("POST", "/api/v1/me/consent", map[string]any{"kind": "purpose", "purpose": "site.stats.readers", "version": 1, "granted": false}, nil, 200)
	if err := e.app.Workers.RunOnce(ctx, "site.stats.cleanup"); err != nil {
		t.Fatal(err)
	}
	admin.must("GET", fmt.Sprintf("/api/v1/x/site.stats/elements/%d/readers", page.ID), nil, &readers, 200)
	if len(readers.Readers) != 0 {
		t.Fatalf("readers kept after withdrawing: %+v", readers)
	}
	// a page the caller may not see answers like one that does not exist
	lena.must("GET", fmt.Sprintf("/api/v1/x/site.stats/elements/%d", secret.ID), nil, nil, 403) // no permission at all
	var el struct {
		PerDay []struct {
			Users int64 `json:"users"`
		} `json:"per_day"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/x/site.stats/elements/%d?days=1", page.ID), nil, &el, 200)
	if len(el.PerDay) != 1 || el.PerDay[0].Users != 3 {
		t.Fatalf("one page: %+v", el)
	}

	// the export: CSV of the pages and categories the caller may see
	var role, vera struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Statistics readers", "permissions": []string{"site.stats.view"}}, &role, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "vera", "password": "Vera-Passw0rd!x", "display_name": "Vera", "roles": []int64{role.ID}}, &vera, 201)
	veraC := e.client()
	veraC.login("vera", "Vera-Passw0rd!x")
	settings(map[string]any{})
	hit(admin, secret.ID)
	hitKind(admin, "category", closed.ID)
	flush()
	code, body, hdr := admin.fetch(t, "/api/v1/x/site.stats/export?days=7&lang=en")
	if code != 200 || !strings.HasPrefix(hdr.Get("Content-Type"), "text/csv") || !strings.HasPrefix(string(body), "day,kind,id,title,guests,signed_in\n") ||
		!strings.Contains(string(body), ",element,"+fmt.Sprint(page.ID)+",Read me,") || !strings.Contains(string(body), ",category,"+fmt.Sprint(open.ID)+",Open,") ||
		!strings.Contains(string(body), ",Secret,") || !strings.Contains(string(body), ",Closed,") {
		t.Fatalf("export of the administrator: %d %s", code, body)
	}
	code, body, _ = veraC.fetch(t, "/api/v1/x/site.stats/export?days=7")
	if code != 200 || strings.Contains(string(body), fmt.Sprintf(",element,%d,", secret.ID)) || strings.Contains(string(body), fmt.Sprintf(",category,%d,", closed.ID)) ||
		!strings.Contains(string(body), ",Read me,") {
		t.Fatalf("export shows what the caller may not see: %d %s", code, body)
	}
	if code, _, _ := lena.fetch(t, "/api/v1/x/site.stats/export"); code != 403 {
		t.Fatalf("export without the permission: %d", code)
	}

	// programs that say they are one are not counted unless switched on
	settings(map[string]any{})
	g0 := count(page.ID, "guest")
	hit(guest, page.ID, "User-Agent", "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)")
	hit(guest, page.ID, "User-Agent", "") // none at all
	flush()
	if count(page.ID, "guest") != g0 {
		t.Fatal("a bot was counted")
	}
	settings(map[string]any{"count_bots": true})
	hit(guest, page.ID, "User-Agent", "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)")
	flush()
	if count(page.ID, "guest") != g0+1 {
		t.Fatal("a bot was not counted although switched on")
	}

	// members of an excluded group are never counted
	var staff, otto struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/groups", map[string]any{"name": "Statistics staff"}, &staff, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "otto", "password": "Otto-Passw0rd!x", "display_name": "Otto"}, &otto, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/groups/%d/members/%d", staff.ID, otto.ID), nil, nil, 204)
	ottoC := e.client()
	ottoC.login("otto", "Otto-Passw0rd!x")
	settings(map[string]any{"exclude_groups": []int64{staff.ID}})
	u0 := count(page.ID, "user")
	hit(ottoC, page.ID)
	flush()
	if count(page.ID, "user") != u0 {
		t.Fatal("a member of an excluded group was counted")
	}
	settings(map[string]any{})
	hit(ottoC, page.ID)
	flush()
	if count(page.ID, "user") != u0+1 {
		t.Fatal("not counted after the group was no longer excluded")
	}

	// switched off: nobody is asked for its purposes (nothing would be
	// processed), the administration keeps their settings for later
	asked := func() (mine, listed int) {
		t.Helper()
		var me struct {
			Purposes []struct {
				ID string `json:"id"`
			} `json:"purposes"`
		}
		lena.must("GET", "/api/v1/me/consent", nil, &me, 200)
		var all []struct {
			ID string `json:"id"`
		}
		admin.must("GET", "/api/v1/admin/consent/purposes", nil, &all, 200)
		for _, p := range me.Purposes {
			if strings.HasPrefix(p.ID, "site.stats.") {
				mine++
			}
		}
		for _, p := range all {
			if strings.HasPrefix(p.ID, "site.stats.") {
				listed++
			}
		}
		return mine, listed
	}
	if m, l := asked(); m != 2 || l != 2 {
		t.Fatalf("on: asked for %d, listed %d", m, l)
	}
	admin.must("POST", "/api/v1/admin/plugins/site.stats/disable", nil, nil, 204)
	if m, l := asked(); m != 0 || l != 0 {
		t.Fatalf("off: asked for %d, listed %d", m, l)
	}
	admin.must("POST", "/api/v1/admin/plugins/site.stats/enable", nil, nil, 204)
	if m, l := asked(); m != 2 || l != 2 {
		t.Fatalf("on again: asked for %d, listed %d", m, l)
	}
}
