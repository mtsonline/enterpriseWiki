package server_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

// statsInstance creates statistics (an element site.stats) in a category
// with the default settings and returns a function that sets them: the
// defaults with the values given on top, as the editor sends them.
func statsInstance(t *testing.T, admin *client, category int64) func(map[string]any) {
	t.Helper()
	var inst elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": category, "type": "site.stats", "lang": "en", "title": "Statistics"}, &inst, 201)
	return func(v map[string]any) {
		t.Helper()
		var cur struct {
			Rev int `json:"rev"`
		}
		admin.must("GET", fmt.Sprintf("/api/v1/elements/%d?lang=en", inst.ID), nil, &cur, 200)
		admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", inst.ID), map[string]any{"lang": "en", "title": "Statistics", "body": v, "base_rev": cur.Rev}, nil, 200)
	}
}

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
	settings := statsInstance(t, admin, 0)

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

	// besides the pages: the domain one came from (not the wiki's own, not
	// a malformed one), the kind of device, the language; terms searched for
	// from 3 searches on; each can be switched off
	settings(map[string]any{})
	post := func(c *client, path, body string, header ...string) {
		t.Helper()
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/x/site.stats/"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Requested-With", "ewiki")
		req.Header.Set("User-Agent", "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Mobile/15E148")
		for i := 0; i+1 < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		res, err := c.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != 204 {
			t.Fatalf("%s: %d", path, res.StatusCode)
		}
	}
	own := strings.TrimPrefix(strings.TrimPrefix(e.app.Config.Get().Server.BaseURL, "http://"), "https://")
	own, _, _ = strings.Cut(own, ":")
	post(guest, "hit", fmt.Sprintf(`{"kind":"element","id":%d,"ref":"www.Example.ORG","lang":"de"}`, page.ID))
	post(guest, "hit", fmt.Sprintf(`{"kind":"element","id":%d,"ref":%q,"lang":"de"}`, page.ID, own))
	post(guest, "hit", fmt.Sprintf(`{"kind":"element","id":%d,"ref":"evil.example/<script>","lang":"x<y"}`, page.ID))
	post(guest, "hit", fmt.Sprintf(`{"kind":"element","id":%d,"ref":"news.example.com"}`, secret.ID)) // not visible: nothing
	for range 3 {
		post(guest, "searched", `{"query":"  Holiday   PLAN ","results":4}`)
	}
	post(guest, "searched", `{"query":"rare name","results":0}`)
	post(guest, "searched", `{"query":"","results":0}`)
	for range 3 {
		post(guest, "searched", `{"query":"nothing here","results":0}`)
	}
	flush()
	var dims struct {
		Dims map[string][]struct {
			Value string `json:"value"`
			Count int64  `json:"count"`
		} `json:"dims"`
	}
	admin.must("GET", "/api/v1/x/site.stats/summary?days=1", nil, &dims, 200)
	find := func(dim, value string) int64 {
		for _, d := range dims.Dims[dim] {
			if d.Value == value {
				return d.Count
			}
		}
		return 0
	}
	if find("referrer", "example.org") != 1 || len(dims.Dims["referrer"]) != 1 {
		t.Fatalf("referrers: %+v", dims.Dims["referrer"])
	}
	if find("device", "phone") != 3 || find("lang", "de") != 2 || len(dims.Dims["lang"]) != 1 {
		t.Fatalf("device and language: %+v", dims.Dims)
	}
	if find("search", "holiday plan") != 3 || find("search", "rare name") != 0 || find("search_none", "nothing here") != 3 || find("search_none", "rare name") != 0 {
		t.Fatalf("search terms: %+v", dims.Dims)
	}
	var stored int64
	if err := e.app.DB.QueryRow(ctx, `SELECT count FROM plugin_stats_dims WHERE dim = 'search' AND value = 'rare name'`).Scan(&stored); err != nil || stored != 1 {
		t.Fatalf("a rare term is kept as a sum (only not shown): %d %v", stored, err)
	}
	settings(map[string]any{"count_referrer": false, "count_device": false, "count_lang": false, "count_search": false})
	post(guest, "hit", fmt.Sprintf(`{"kind":"element","id":%d,"ref":"other.example.net","lang":"fr"}`, page.ID))
	post(guest, "searched", `{"query":"holiday plan","results":4}`)
	flush()
	admin.must("GET", "/api/v1/x/site.stats/summary?days=1", nil, &dims, 200)
	if find("referrer", "other.example.net") != 0 || find("lang", "fr") != 0 || find("device", "phone") != 3 || find("search", "holiday plan") != 3 {
		t.Fatalf("counted although switched off: %+v", dims.Dims)
	}
	// searches follow the rules of the pages (here: guests not counted)
	settings(map[string]any{"guests": "off"})
	post(guest, "searched", `{"query":"holiday plan","results":4}`)
	flush()
	admin.must("GET", "/api/v1/x/site.stats/summary?days=1", nil, &dims, 200)
	if find("search", "holiday plan") != 3 {
		t.Fatal("a search counted although guests are not counted")
	}
	settings(map[string]any{})

	// files downloaded: counted per file element under the same rules,
	// not as reads; a preview (inline) or a later part is no download
	_, pdf := admin.upload(t, "Plan.pdf", MinimalPDF("plan"))
	var file elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.attachment", "title": "Plan file",
		"body": map[string]any{"file": map[string]string{"hash": pdf.Hash, "name": pdf.Name}}}, &file, 201)
	get := func(c *client, query string, header ...string) {
		t.Helper()
		req, _ := http.NewRequest("GET", fmt.Sprintf("%s/api/v1/x/core.attachment/elements/%d/file%s", e.srv.URL, file.ID, query), nil)
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0")
		for i := 0; i+1 < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		res, err := c.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
		if res.StatusCode != 200 && res.StatusCode != 206 {
			t.Fatalf("download: %d", res.StatusCode)
		}
	}
	readsBefore := count(file.ID, "guest")
	get(guest, "")
	get(guest, "?inline=1")
	get(guest, "", "Range", "bytes=10-")
	get(guest, "", "User-Agent", "curl/8.11.0")
	flush()
	var downloads int64
	if err := e.app.DB.QueryRow(ctx, `SELECT coalesce(sum(count), 0) FROM plugin_stats_daily WHERE object_kind = 'attachment' AND object_id = $1`, file.ID).Scan(&downloads); err != nil || downloads != 1 {
		t.Fatalf("downloads counted: %d %v", downloads, err)
	}
	if count(file.ID, "guest") != readsBefore {
		t.Fatal("a download counted as a read")
	}
	var dl struct {
		Downloads []struct {
			ID    int64 `json:"id"`
			Count int64 `json:"count"`
		} `json:"downloads"`
	}
	admin.must("GET", "/api/v1/x/site.stats/summary?days=1", nil, &dl, 200)
	if len(dl.Downloads) != 1 || dl.Downloads[0].ID != file.ID || dl.Downloads[0].Count != 1 {
		t.Fatalf("downloads in the summary: %+v", dl)
	}
	// and in the insights of the category, with the file
	var ins struct {
		Downloads    int `json:"downloads"`
		TopDownloads []struct {
			ID    int64 `json:"id"`
			Views int   `json:"views"`
		} `json:"top_downloads"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/categories/%d/insights?days=30&lang=en", open.ID), nil, &ins, 200)
	if ins.Downloads != 1 || len(ins.TopDownloads) != 1 || ins.TopDownloads[0].ID != file.ID || ins.TopDownloads[0].Views != 1 {
		t.Fatalf("downloads in the insights: %+v", ins)
	}
	// a file of the media library: its download counts, its view does not
	_, medium := admin.uploadMedium(t, "/api/v1/media", map[string]any{"category_id": open.ID, "title": "Team photo"}, "team.png", testPNG(8, 8))
	for _, path := range []string{"download", "view"} {
		req, _ := http.NewRequest("GET", fmt.Sprintf("%s/api/v1/media/%d/%s", e.srv.URL, medium.ID, path), nil)
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0")
		res, err := guest.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatalf("medium %s: %d", path, res.StatusCode)
		}
	}
	flush()
	var md struct {
		Media []struct {
			ID     int64             `json:"id"`
			Titles map[string]string `json:"titles"`
			Count  int64             `json:"count"`
		} `json:"media_downloads"`
	}
	admin.must("GET", "/api/v1/x/site.stats/summary?days=1", nil, &md, 200)
	if len(md.Media) != 1 || md.Media[0].ID != medium.ID || md.Media[0].Count != 1 || md.Media[0].Titles["en"] != "Team photo" {
		t.Fatalf("media downloads in the summary: %+v", md)
	}
	if _, body, _ := admin.fetch(t, "/api/v1/x/site.stats/export?days=1"); !strings.Contains(string(body), fmt.Sprintf(",medium,%d,Team photo,1,0", medium.ID)) {
		t.Fatalf("media downloads in the export: %s", body)
	}

	settings(map[string]any{"count_downloads": false})
	get(guest, "")
	flush()
	if err := e.app.DB.QueryRow(ctx, `SELECT coalesce(sum(count), 0) FROM plugin_stats_daily WHERE object_kind = 'attachment' AND object_id = $1`, file.ID).Scan(&downloads); err != nil || downloads != 1 {
		t.Fatalf("downloads counted although switched off: %d %v", downloads, err)
	}
	settings(map[string]any{})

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
	// asked: the two switched on; listed: all three (also the device)
	if m, l := asked(); m != 2 || l != 3 {
		t.Fatalf("on: asked for %d, listed %d", m, l)
	}
	admin.must("POST", "/api/v1/admin/plugins/site.stats/disable", nil, nil, 204)
	if m, l := asked(); m != 0 || l != 0 {
		t.Fatalf("off: asked for %d, listed %d", m, l)
	}
	admin.must("POST", "/api/v1/admin/plugins/site.stats/enable", nil, nil, 204)
	if m, l := asked(); m != 2 || l != 3 {
		t.Fatalf("on again: asked for %d, listed %d", m, l)
	}
}

// TestInsightsWithStats: while the statistics plugin is enabled it counts
// the views instead of the core, and the insights of a category add its
// numbers (and the downloads of files) to the core's of earlier days;
// switched off, the core counts again and nothing is lost.
func TestInsightsWithStats(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	guest := e.client()
	var open cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	var page elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Read me", "body": htmlBody("<p>a</p>")}, &page, 201)
	coreViews := func() int {
		t.Helper()
		if err := e.app.Content.FlushViews(ctx); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := e.app.DB.QueryRow(ctx, `SELECT coalesce(sum(views), 0)::int FROM element_views WHERE element_id = $1`, page.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	type insights struct {
		Counted string `json:"counted"`
		Views   int    `json:"views"`
		Popular []struct {
			ID    int64 `json:"id"`
			Views int   `json:"views"`
		} `json:"popular"`
	}
	get := func() insights {
		t.Helper()
		var in insights
		admin.must("GET", fmt.Sprintf("/api/v1/categories/%d/insights?days=30&lang=en", open.ID), nil, &in, 200)
		return in
	}
	// the core counts first
	view(t, e, guest, page.ID, 204)
	view(t, e, guest, page.ID, 204)
	if n := coreViews(); n != 2 {
		t.Fatalf("core views: %d", n)
	}
	// the plugin on: the core does not count any more, the plugin does
	admin.must("POST", "/api/v1/admin/plugins/site.stats/enable", nil, nil, 204)
	// enabled without statistics: the plugin counts nothing, the core does
	view(t, e, guest, page.ID, 204)
	if n := coreViews(); n != 3 {
		t.Fatalf("the core does not count where no statistics apply: %d", n)
	}
	statsInstance(t, admin, open.ID)
	view(t, e, guest, page.ID, 204)
	if n := coreViews(); n != 3 {
		t.Fatalf("the core counted while the plugin counts: %d", n)
	}
	for range 3 {
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/x/site.stats/hit", strings.NewReader(fmt.Sprintf(`{"kind":"element","id":%d}`, page.ID)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Requested-With", "ewiki")
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0")
		res, err := guest.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
	}
	if err := e.app.Workers.RunOnce(ctx, "site.stats.flush"); err != nil {
		t.Fatal(err)
	}
	// both counters added up, nothing twice
	if in := get(); in.Counted != "plugin" || in.Views != 6 || len(in.Popular) != 1 || in.Popular[0].ID != page.ID || in.Popular[0].Views != 6 {
		t.Fatalf("insights with the plugin: %+v", in)
	}
	// the plugin off: the core counts again; the plugin's days are kept
	// in its tables for when it is switched on again
	admin.must("POST", "/api/v1/admin/plugins/site.stats/disable", nil, nil, 204)
	view(t, e, guest, page.ID, 204)
	if n := coreViews(); n != 4 {
		t.Fatalf("the core does not count again: %d", n)
	}
	if in := get(); in.Counted != "core" || in.Views != 4 {
		t.Fatalf("insights without the plugin: %+v", in)
	}
	admin.must("POST", "/api/v1/admin/plugins/site.stats/enable", nil, nil, 204)
	if in := get(); in.Counted != "plugin" || in.Views != 7 {
		t.Fatalf("the plugin's days after switching it on again: %+v", in)
	}
}
