package server_test

import (
	"context"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKAnalytics: the hits of the statistics for the analytics of SDK
// plugins. Only with the grant analytics.read; a guest never named, a
// person only with the consent to named readers (checked again when the
// hit is delivered); search terms only where the statistics counts them;
// kept with the counts and delivered at least once (the example refuses
// its first batch). The reports are checked tables for who may see the
// statistics.
func TestSDKAnalytics(t *testing.T) {
	program := filepath.Join(t.TempDir(), "hello")
	build := exec.Command("go", "build", "-o", program, "./examples/hello")
	build.Dir = "../../sdk"
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	manifest, err := filepath.Abs("../../sdk/examples/hello/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, granted := range []bool{true, false} {
		name := map[bool]string{true: "on", false: "off"}[granted] // short: the plugin's sockets live below the test's directory
		t.Run(name, func(t *testing.T) {
			var grants []string
			if granted {
				grants = []string{"analytics.read"}
			}
			e := setupWith(t, func(c *config.Config) {
				c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: grants}}
			})
			t.Cleanup(e.app.Instance.SDK.Stop)
			ctx := context.Background()
			admin := e.client()
			admin.login("admin", adminPW)
			admin.must("POST", "/api/v1/admin/plugins/site.stats/enable", nil, nil, 204)
			var open cat
			admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)
			admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
			admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "authenticated", "permissions": 1}, nil, 201)
			var page elem
			admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Read me", "body": htmlBody("<p>a</p>")}, &page, 201)
			admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "mara", "password": "Mara-Passw0rd!x", "display_name": "Mara"}, nil, 201)
			mara := e.client()
			mara.login("mara", "Mara-Passw0rd!x")
			guest := e.client()
			settings := statsInstance(t, admin, 0)
			settings(map[string]any{"readers": true, "count_search": true})
			admin.must("PUT", "/api/v1/admin/consent", map[string]any{"purposes": map[string]any{"site.stats.readers": map[string]any{"enabled": true}}}, nil, 200)
			mara.must("POST", "/api/v1/me/consent", map[string]any{"kind": "purpose", "purpose": "site.stats.readers", "version": 1, "granted": true}, nil, 200)

			post := func(c *client, path, body string) {
				t.Helper()
				req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/x/site.stats/"+path, strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-Requested-With", "ewiki")
				req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0")
				res, err := c.http.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				_ = res.Body.Close()
				if res.StatusCode != 204 {
					t.Fatalf("%s: %d", path, res.StatusCode)
				}
			}
			view := func(c *client) { post(c, "hit", fmt.Sprintf(`{"kind":"element","id":%d}`, page.ID)) }
			run := func(job string) {
				t.Helper()
				if err := e.app.Workers.RunOnce(ctx, job); err != nil && job != "plugin.analytics" {
					t.Fatal(err)
				}
			}
			waiting := func(cond string) int {
				t.Helper()
				var n int
				if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM analytics_outbox WHERE `+cond).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			view(guest)
			view(mara)
			post(mara, "searched", `{"query":"budget plan","results":0}`)
			run("site.stats.flush")
			if !granted {
				if n := waiting("true"); n != 0 {
					t.Fatalf("%d hits kept without the grant", n)
				}
				var list struct {
					Reports []any `json:"reports"`
				}
				admin.must("GET", "/api/v1/x/site.stats/reports", nil, &list, 200)
				if len(list.Reports) != 0 {
					t.Fatalf("reports without the grant: %v", list.Reports)
				}
				return
			}
			// kept with the counts: a guest without a person, the reader with
			// the consent; the term searched for, never with a person
			if n, named, search := waiting("true"), waiting("user_id IS NOT NULL"), waiting("kind = 'search' AND query = 'budget plan' AND user_id IS NULL"); n != 3 || named != 1 || search != 1 {
				t.Fatalf("kept %d hits, %d named, %d searches", n, named, search)
			}
			// the plugin refuses its first batch: kept and tried again later
			run("plugin.analytics")
			if n := waiting("attempts = 1 AND next_at > now()"); n != 3 {
				t.Fatalf("after a refused batch: %d waiting to be tried again", n)
			}
			if _, err := e.app.DB.Exec(ctx, `UPDATE analytics_outbox SET next_at = now()`); err != nil {
				t.Fatal(err)
			}
			run("plugin.analytics")
			if n := waiting("true"); n != 0 {
				t.Fatalf("%d hits still waiting after delivery", n)
			}
			type table struct {
				Columns []string         `json:"columns"`
				Rows    []map[string]any `json:"rows"`
			}
			summary := func() map[string]any {
				t.Helper()
				var tb table
				admin.must("GET", "/api/v1/x/site.stats/reports/example.hello/summary?days=7", nil, &tb, 200)
				if len(tb.Rows) != 1 || strings.Join(tb.Columns, ",") != "named,searches,views" {
					t.Fatalf("the summary: %+v", tb)
				}
				return tb.Rows[0]
			}
			if s := summary(); s["views"] != 2.0 || s["named"] != 1.0 || s["searches"] != 1.0 {
				t.Fatalf("the summary: %v", s)
			}
			// the consent withdrawn before the delivery: the hit goes without
			// the reader
			view(mara)
			run("site.stats.flush")
			mara.must("POST", "/api/v1/me/consent", map[string]any{"kind": "purpose", "purpose": "site.stats.readers", "version": 1, "granted": false}, nil, 200)
			run("plugin.analytics")
			if s := summary(); s["views"] != 3.0 || s["named"] != 1.0 {
				t.Fatalf("after the consent was withdrawn: %v", s)
			}
			// the reports: listed, only for who may see the statistics, only
			// reports the plugin has
			var list struct {
				Reports []struct {
					Plugin string `json:"plugin"`
					Report string `json:"report"`
				} `json:"reports"`
			}
			admin.must("GET", "/api/v1/x/site.stats/reports", nil, &list, 200)
			if len(list.Reports) != 2 || list.Reports[0].Report != "most-seen" || list.Reports[1].Report != "summary" {
				t.Fatalf("the reports: %+v", list.Reports)
			}
			var most table
			admin.must("GET", "/api/v1/x/site.stats/reports/example.hello/most-seen", nil, &most, 200)
			if len(most.Rows) != 1 || most.Rows[0]["page"] != fmt.Sprintf("element %d", page.ID) || most.Rows[0]["views"] != 3.0 {
				t.Fatalf("the pages seen most: %+v", most)
			}
			admin.must("GET", "/api/v1/x/site.stats/reports/example.hello/other", nil, nil, 404)
			mara.must("GET", "/api/v1/x/site.stats/reports/example.hello/summary", nil, nil, 403)
			mara.must("GET", "/api/v1/x/site.stats/reports", nil, nil, 403)
		})
	}
}
