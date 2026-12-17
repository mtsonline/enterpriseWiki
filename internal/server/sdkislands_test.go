package server_test

import (
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKIslands: live blocks of SDK plugins. The page holds the block's
// HTML for everyone; with the grant ui.slot:macro.island the wiki wraps it
// so the browser draws the block's view there. The view gets the block's
// settings as the page holds them: the browser names only the page and the
// number of the block, never the settings.
func TestSDKIslands(t *testing.T) {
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
		t.Run(fmt.Sprintf("granted=%v", granted), func(t *testing.T) {
			var grants []string
			if granted {
				grants = []string{"ui.slot:macro.island"}
			}
			e := setupWith(t, func(c *config.Config) {
				c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: grants}}
			})
			t.Cleanup(e.app.Instance.SDK.Stop)
			admin := e.client()
			admin.login("admin", adminPW)
			var ines struct {
				ID int64 `json:"id"`
			}
			admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "ines", "password": "Island-Pw-1234567", "display_name": "Ines"}, &ines, 201)
			reader := e.client()
			reader.login("ines", "Island-Pw-1234567")
			type ref struct {
				ID int64 `json:"id"`
			}
			var shared, closed ref
			admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Islands"}}, &shared, 201)
			admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", shared.ID), map[string]any{"subject_type": "user", "subject_id": ines.ID, "permissions": 1}, nil, 201)
			admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed islands"}}, &closed, 201)
			src := "::example.hello.greeting{to=\"Bo\"}\n\n::example.hello.live-greeting{to=\"Ann\"}\n"
			var page, hidden ref
			admin.must("POST", "/api/v1/elements", map[string]any{"category_id": shared.ID, "type": "core.html", "title": "Live",
				"body": map[string]any{"format": "markdown", "source": src}}, &page, 201)
			admin.must("POST", "/api/v1/elements", map[string]any{"category_id": closed.ID, "type": "core.html", "title": "Hidden live",
				"body": map[string]any{"format": "markdown", "source": src}}, &hidden, 201)

			var shown struct {
				HTML string `json:"html"`
			}
			reader.must("GET", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, &shown, 200)
			wrapper := fmt.Sprintf(`<div class="ew-island" data-island="example.hello/greeting-island" data-element="%d">`, page.ID)
			// the HTML of the block for everyone, the wrapper only with the grant
			if !strings.Contains(shown.HTML, "Hello, <strong>Ann</strong>!") || strings.Contains(shown.HTML, wrapper) != granted {
				t.Fatalf("the page: %s", shown.HTML)
			}
			view := func(params string, want int) string {
				t.Helper()
				var v struct {
					Tree struct {
						Children []struct {
							Text map[string]string `json:"text"`
						} `json:"children"`
					} `json:"tree"`
				}
				reader.must("GET", "/api/v1/plugins/views/example.hello/greeting-island?lang=en&params="+url.QueryEscape(params), nil, &v, want)
				if len(v.Tree.Children) == 0 {
					return ""
				}
				return v.Tree.Children[0].Text["en"]
			}
			if !granted {
				view(fmt.Sprintf(`{"element": %d, "index": 2}`, page.ID), 404)
				return
			}
			// the settings come from the page (block 2), not from the browser
			if got := view(fmt.Sprintf(`{"element": %d, "index": 2}`, page.ID), 200); got != "Hello, Ann! (live)" {
				t.Fatalf("the view of the live block: %q", got)
			}
			view(fmt.Sprintf(`{"element": %d, "index": 2, "macro": {"to": "Eve"}}`, page.ID), 400)
			// block 1 is another block, block 3 is not there
			view(fmt.Sprintf(`{"element": %d, "index": 1}`, page.ID), 404)
			view(fmt.Sprintf(`{"element": %d, "index": 3}`, page.ID), 404)
			// a page the reader may not see
			view(fmt.Sprintf(`{"element": %d, "index": 2}`, hidden.ID), 404)
			view(`{"element": 1.5, "index": 2}`, 400)
		})
	}
}
