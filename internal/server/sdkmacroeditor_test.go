package server_test

import (
	"encoding/json"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKMacroEditor: a block of an SDK plugin with a dialog of its own
// (place macro.editor). The dialog gets the settings of the block, checked
// against its schema; it ends with the reserved action ewiki.settings,
// whose values the wiki checks and returns as the page keeps them. Without
// the grant there is no such dialog: the one built from the schema stays.
func TestSDKMacroEditor(t *testing.T) {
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
			var grants []string
			if granted {
				grants = []string{"ui.slot:macro.editor"}
			}
			e := setupWith(t, func(c *config.Config) {
				c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: grants}}
			})
			t.Cleanup(e.app.Instance.SDK.Stop)
			admin := e.client()
			admin.login("admin", adminPW)

			var macros []struct {
				Name   string `json:"name"`
				Editor string `json:"editor"`
			}
			admin.must("GET", "/api/v1/macros", nil, &macros, 200)
			editor := "?"
			for _, m := range macros {
				if m.Name == "example.hello.greeting" {
					editor = m.Editor
				}
			}
			view := func(params string) int {
				return admin.do("GET", "/api/v1/plugins/views/example.hello/greeting-editor?lang=en&params="+url.QueryEscape(params), nil, nil)
			}
			check := func(macro string, values map[string]any) (int, map[string]string) {
				var out struct {
					Params map[string]string `json:"params"`
				}
				code := admin.do("POST", "/api/v1/plugins/macros/example.hello/"+macro+"/settings", map[string]any{"values": values}, &out)
				return code, out.Params
			}
			if !granted {
				// no dialog of its own: neither offered nor served
				if editor != "" {
					t.Fatalf("offered without the grant: %q", editor)
				}
				if code := view(`{"macro": "example.hello.greeting", "settings": {"to": "Ann"}}`); code != 404 {
					t.Fatalf("the view without the grant: %d", code)
				}
				if code, _ := check("example.hello.greeting", map[string]any{"to": "Team"}); code != 404 {
					t.Fatalf("the check without the grant: %d", code)
				}
				return
			}
			if editor != "example.hello/greeting-editor" {
				t.Fatalf("the dialog of the block: %q", editor)
			}

			// the view gets the settings as they stand in the page
			var v struct {
				Tree    json.RawMessage `json:"tree"`
				Actions map[string]struct {
					Method string `json:"method"`
				} `json:"actions"`
			}
			admin.must("GET", "/api/v1/plugins/views/example.hello/greeting-editor?lang=en&params="+url.QueryEscape(`{"macro": "example.hello.greeting", "settings": {"to": "Ann", "options": "{}"}}`), nil, &v, 200)
			if v.Actions["ewiki.settings"].Method != "SETTINGS" || !json.Valid(v.Tree) || !strings.Contains(string(v.Tree), `"value":"Ann"`) {
				t.Fatalf("the dialog: %s %+v", v.Tree, v.Actions)
			}
			for name, params := range map[string]string{
				"settings against the schema": `{"macro": "example.hello.greeting", "settings": {"to": ""}}`,
				"an unknown setting":          `{"macro": "example.hello.greeting", "settings": {"from": "Ann"}}`,
				"settings not as text":        `{"macro": "example.hello.greeting", "settings": {"to": 5}}`,
				"another parameter":           `{"macro": "example.hello.greeting", "settings": {}, "element": 1}`,
			} {
				if code := view(params); code != 400 {
					t.Errorf("%s: %d, want 400", name, code)
				}
			}
			if code := view(`{"macro": "example.hello.live-greeting", "settings": {"to": "Ann"}}`); code != 404 {
				t.Errorf("a block that does not name this dialog: %d", code)
			}

			// the values it ends with: checked, returned as text
			if code, params := check("example.hello.greeting", map[string]any{"to": "Team"}); code != 200 || params["to"] != "Team" || len(params) != 1 {
				t.Fatalf("checked values: %d %v", code, params)
			}
			for name, values := range map[string]map[string]any{
				"against the schema": {"to": ""},
				"unknown":            {"from": "Team"},
				"not a scalar":       {"to": map[string]any{"a": 1}},
				"a number for text":  {"to": 5},
			} {
				if code, _ := check("example.hello.greeting", values); code != 400 {
					t.Errorf("values %s: %d, want 400", name, code)
				}
			}
			if code, _ := check("example.hello.live-greeting", map[string]any{"to": "Team"}); code != 404 {
				t.Errorf("a block without a dialog of its own: %d", code)
			}
		})
	}
}
