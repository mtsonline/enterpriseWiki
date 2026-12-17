package server_test

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKFileViews: a view of an SDK plugin on the page of a file (the
// example's lines of text files). Offered only for the types the plugin
// shows, with the grants media.read and ui.slot:file.view, for a file the
// person may see; a protected file only when the administration allowed
// it for the plugin. The plugin reads the file with the person's rights.
func TestSDKFileViews(t *testing.T) {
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
		t.Run(map[bool]string{true: "on", false: "off"}[granted], func(t *testing.T) {
			grants := []string{"media.read"}
			if granted {
				grants = append(grants, "ui.slot:file.view")
			}
			e := setupWith(t, func(c *config.Config) {
				c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: grants}}
			})
			t.Cleanup(e.app.Instance.SDK.Stop)
			admin := e.client()
			admin.login("admin", adminPW)
			var open, closed cat
			admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)
			admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "authenticated", "permissions": 1}, nil, 201)
			admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed"}}, &closed, 201)
			up := func(category int64, name string, data []byte, meta map[string]any) int64 {
				t.Helper()
				meta["category_id"] = category
				code, m := admin.uploadMedium(t, "/api/v1/media", meta, name, data)
				if code != 201 {
					t.Fatalf("upload %s: %d", name, code)
				}
				return m.ID
			}
			text := []byte("alpha\nbeta\ngamma\ndelta\n")
			free := up(open.ID, "notes.txt", text, map[string]any{"title": "Notes"})
			viewOnly := up(open.ID, "view.txt", text, map[string]any{"title": "View only", "download": false})
			picture := up(open.ID, "p.png", testPNG(4, 4), map[string]any{"title": "Picture"})
			hidden := up(closed.ID, "hidden.txt", text, map[string]any{"title": "Hidden"})
			admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "mara", "password": "Mara-Passw0rd!x", "display_name": "Mara"}, nil, 201)
			mara := e.client()
			mara.login("mara", "Mara-Passw0rd!x")

			views := func(id int64) []string {
				t.Helper()
				var out struct {
					Views []struct {
						Plugin  string `json:"plugin"`
						Handler string `json:"handler"`
					} `json:"views"`
				}
				mara.must("GET", fmt.Sprintf("/api/v1/media/%d/views", id), nil, &out, 200)
				names := []string{}
				for _, v := range out.Views {
					names = append(names, v.Plugin+"/"+v.Handler)
				}
				return names
			}
			view := func(id int64) (int, string) {
				var out struct {
					Tree json.RawMessage `json:"tree"`
				}
				code := mara.do("GET", fmt.Sprintf("/api/v1/media/%d/views/example.hello/lines?lang=en", id), nil, &out)
				return code, string(out.Tree)
			}
			if !granted {
				if got := views(free); len(got) != 0 {
					t.Fatalf("offered without the grant of the place: %v", got)
				}
				if code, _ := view(free); code != 404 {
					t.Fatalf("a view without the grant of the place: %d", code)
				}
				return
			}
			if got := views(free); len(got) != 1 || got[0] != "example.hello/lines" {
				t.Fatalf("the views of a text file: %v", got)
			}
			code, tree := view(free)
			if code != 200 || !strings.Contains(tree, "The file has 4 lines") || !strings.Contains(tree, "beta") {
				t.Fatalf("the view: %d %s", code, tree)
			}
			if got := views(picture); len(got) != 0 {
				t.Fatalf("a view of a type the plugin does not show: %v", got)
			}
			if code := mara.do("GET", fmt.Sprintf("/api/v1/media/%d/views", hidden), nil, nil); code != 404 {
				t.Fatalf("the views of a file the person may not see: %d", code)
			}
			if code, _ := view(hidden); code != 404 {
				t.Fatalf("a view of a file the person may not see: %d", code)
			}
			// a protected file: only when allowed for the plugin
			if got := views(viewOnly); len(got) != 0 {
				t.Fatalf("a view of a protected file: %v", got)
			}
			if code, _ := view(viewOnly); code != 403 {
				t.Fatalf("a view of a protected file: %d, want 403 (the person sees the file, not a view of a plugin)", code)
			}
			admin.must("PUT", "/api/v1/admin/plugins/sdk/example.hello/options", map[string]any{"media_protected": true}, nil, 200)
			if got := views(viewOnly); len(got) != 1 {
				t.Fatalf("a protected file, allowed: %v", got)
			}
			if code, _ := view(viewOnly); code != 200 {
				t.Fatalf("the view of a protected file, allowed: %d", code)
			}
		})
	}
}
