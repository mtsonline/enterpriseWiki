package server_test

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKExports: exports of pages in a format of an SDK plugin. Only
// with the grant content.read; only pages and categories the person may
// see, and the plugin reads them with the person's rights as they are
// when the export runs (a right lost meanwhile: the export fails); the
// options fit the schema; made in the background, then only the person
// fetches the file.
func TestSDKExports(t *testing.T) {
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
				grants = []string{"content.read"}
			}
			e := setupWith(t, func(c *config.Config) {
				c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: grants}}
			})
			t.Cleanup(e.app.Instance.SDK.Stop)
			admin := e.client()
			admin.login("admin", adminPW)
			var rosa struct {
				ID int64 `json:"id"`
			}
			admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "rosa", "password": "Export-Pw-1234567", "display_name": "Rosa"}, &rosa, 201)
			admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "otto", "password": "Export-Pw-7654321", "display_name": "Otto"}, nil, 201)
			rosaC := e.client()
			rosaC.login("rosa", "Export-Pw-1234567")
			otto := e.client()
			otto.login("otto", "Export-Pw-7654321")
			var formats struct {
				Formats []struct {
					Plugin   string `json:"plugin"`
					Exporter string `json:"exporter"`
					Options  []struct {
						Name string `json:"name"`
						Type string `json:"type"`
					} `json:"options"`
				} `json:"formats"`
			}
			rosaC.must("GET", "/api/v1/exports/formats", nil, &formats, 200)
			if !granted {
				if len(formats.Formats) != 0 {
					t.Fatalf("formats without the grant: %+v", formats)
				}
				rosaC.must("POST", "/api/v1/exports", map[string]any{"plugin": "example.hello", "exporter": "text", "objects": []map[string]any{{"kind": "element", "id": 1}}}, nil, 404)
				return
			}
			if len(formats.Formats) != 1 || formats.Formats[0].Exporter != "text" || len(formats.Formats[0].Options) != 1 || formats.Formats[0].Options[0].Type != "bool" {
				t.Fatalf("the formats: %+v", formats)
			}
			type ref struct {
				ID int64 `json:"id"`
			}
			var shared, inner, closed, later ref
			admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Handbook"}}, &shared, 201)
			admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", shared.ID), map[string]any{"subject_type": "user", "subject_id": rosa.ID, "permissions": 1}, nil, 201)
			admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Inner"}, "parent_id": shared.ID}, &inner, 201)
			admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed"}}, &closed, 201)
			admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Later closed"}}, &later, 201)
			var rule ref
			admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", later.ID), map[string]any{"subject_type": "user", "subject_id": rosa.ID, "permissions": 1}, &rule, 201)
			page := func(cat int64, title, text string) int64 {
				var p ref
				admin.must("POST", "/api/v1/elements", map[string]any{"category_id": cat, "type": "core.html", "title": title,
					"body": map[string]any{"format": "markdown", "source": text}}, &p, 201)
				return p.ID
			}
			intro := page(shared.ID, "Introduction", "Welcome to the handbook.")
			page(inner.ID, "Inner page", "Also in the handbook.")
			hidden := page(closed.ID, "Closed page", "Not for Rosa.")
			soon := page(later.ID, "Soon closed", "Rosa loses the right before the export runs.")

			ask := func(c *client, body map[string]any, want int) int64 {
				t.Helper()
				var e struct {
					ID int64 `json:"id"`
				}
				c.must("POST", "/api/v1/exports", body, &e, want)
				return e.ID
			}
			obj := func(kind string, id int64) []map[string]any { return []map[string]any{{"kind": kind, "id": id}} }
			// what Rosa may not see, an unknown format, options that do not fit
			ask(rosaC, map[string]any{"plugin": "example.hello", "exporter": "text", "objects": obj("element", hidden)}, 404)
			ask(rosaC, map[string]any{"plugin": "example.hello", "exporter": "text", "objects": obj("category", closed.ID)}, 404)
			ask(rosaC, map[string]any{"plugin": "example.hello", "exporter": "pdf", "objects": obj("element", intro)}, 404)
			ask(rosaC, map[string]any{"plugin": "example.hello", "exporter": "text", "objects": obj("element", intro), "options": map[string]any{"titles_only": "yes"}}, 400)
			ask(rosaC, map[string]any{"plugin": "example.hello", "exporter": "text", "objects": obj("element", intro), "options": map[string]any{"other": true}}, 400)
			ask(rosaC, map[string]any{"plugin": "example.hello", "exporter": "text", "objects": []map[string]any{}}, 400)

			one := ask(rosaC, map[string]any{"plugin": "example.hello", "exporter": "text", "objects": obj("element", intro)}, 202)
			tree := ask(rosaC, map[string]any{"plugin": "example.hello", "exporter": "text", "objects": obj("category", shared.ID), "recursive": true,
				"options": map[string]any{"titles_only": true}}, 202)
			// the right is checked again when the export runs, by the plugin
			// reading with Rosa's rights as they are then
			gone := ask(rosaC, map[string]any{"plugin": "example.hello", "exporter": "text", "objects": obj("element", soon)}, 202)
			admin.must("DELETE", fmt.Sprintf("/api/v1/acl/%d", rule.ID), nil, nil, 204)
			if err := e.app.Workers.RunOnce(context.Background(), "plugin.exports"); err != nil {
				t.Fatal(err)
			}
			var list struct {
				Exports []struct {
					ID     int64  `json:"id"`
					Status string `json:"status"`
					Name   string `json:"name"`
					Error  string `json:"error"`
				} `json:"exports"`
			}
			rosaC.must("GET", "/api/v1/me/exports", nil, &list, 200)
			status := map[int64]string{}
			for _, x := range list.Exports {
				status[x.ID] = x.Status
			}
			if len(list.Exports) != 3 || status[one] != "done" || status[tree] != "done" || status[gone] != "failed" {
				t.Fatalf("the exports: %+v", list.Exports)
			}
			fetch := func(c *client, id int64, want int) string {
				t.Helper()
				code, body, hdr := c.fetch(t, fmt.Sprintf("/api/v1/me/exports/%d/file", id))
				if code != want {
					t.Fatalf("export %d: %d, want %d", id, code, want)
				}
				if want == 200 && (!strings.HasPrefix(hdr.Get("Content-Disposition"), "attachment") || hdr.Get("Content-Security-Policy") != "default-src 'none'; sandbox") {
					t.Fatalf("the headers: %v", hdr)
				}
				return string(body)
			}
			if got := fetch(rosaC, one, 200); !strings.Contains(got, "# Introduction") || !strings.Contains(got, "Welcome to the handbook.") {
				t.Fatalf("the export of a page: %q", got)
			}
			// a category with its subcategories, only the titles
			if got := fetch(rosaC, tree, 200); !strings.Contains(got, "# Introduction") || !strings.Contains(got, "# Inner page") || strings.Contains(got, "Welcome") {
				t.Fatalf("the export of a category: %q", got)
			}
			fetch(rosaC, gone, 404)
			// only Rosa fetches her exports
			fetch(otto, one, 404)
			fetch(admin, one, 404)
			otto.must("GET", "/api/v1/me/exports", nil, &list, 200)
			if len(list.Exports) != 0 {
				t.Fatalf("Otto sees exports of others: %+v", list.Exports)
			}
		})
	}
}
