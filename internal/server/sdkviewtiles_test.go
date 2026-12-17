package server_test

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKViewTiles: tiles of SDK plugins on the dashboard. A tile is a
// place outside the plugin's own pages: shown only with the grant
// ui.slot:<place> confirmed (TestSDKViews runs the same plugin without it
// and sees none). A tile of the administration only for who manages
// plugins.
func TestSDKViewTiles(t *testing.T) {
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
	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: []string{"ui.slot:dashboard.tile", "ui.slot:admin.dashboard.tile"}}}
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "tina", "password": "Tile-Pw-123456789", "display_name": "Tina"}, nil, 201)
	tina := e.client()
	tina.login("tina", "Tile-Pw-123456789")

	tiles := func(c *client) string {
		t.Helper()
		var l struct {
			Views []struct {
				View string `json:"view"`
				Slot string `json:"slot"`
			} `json:"views"`
		}
		c.must("GET", "/api/v1/plugins/views", nil, &l, 200)
		var out []string
		for _, v := range l.Views {
			if strings.HasSuffix(v.Slot, ".tile") {
				out = append(out, v.View+"@"+v.Slot)
			}
		}
		return strings.Join(out, ",")
	}
	if got := tiles(admin); got != "tile@dashboard.tile,admin-tile@admin.dashboard.tile" {
		t.Fatalf("the administration's tiles: %s", got)
	}
	if got := tiles(tina); got != "tile@dashboard.tile" {
		t.Fatalf("a person's tiles: %s", got)
	}
	var v struct {
		Tree struct {
			Children []struct {
				Text map[string]string `json:"text"`
			} `json:"children"`
		} `json:"tree"`
	}
	tina.must("GET", "/api/v1/plugins/views/example.hello/tile?lang=en", nil, &v, 200)
	if len(v.Tree.Children) != 2 || !strings.HasPrefix(v.Tree.Children[0].Text["en"], "Greetings so far: ") {
		t.Fatalf("the tile: %+v", v.Tree)
	}
	tina.must("GET", "/api/v1/plugins/views/example.hello/admin-tile", nil, nil, 404)
	admin.must("GET", "/api/v1/plugins/views/example.hello/admin-tile", nil, nil, 200)
}
