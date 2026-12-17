package server_test

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKViews: views of an SDK plugin, way 1. The plugin describes them
// as building blocks; the wiki lists those a person may open, asks the
// plugin with the person's call token, checks the tree and hands out only
// the actions it names. A page of the administration only for who manages
// plugins; a page of the plugin for every signed-in person, not guests.
func TestSDKViews(t *testing.T) {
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
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest}}
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "vera", "password": "Viewer-Pw-123456", "display_name": "Vera"}, nil, 201)
	vera := e.client()
	vera.login("vera", "Viewer-Pw-123456")
	guest := e.client()

	type viewList struct {
		Views []struct {
			Plugin string `json:"plugin"`
			View   string `json:"view"`
			Slot   string `json:"slot"`
		} `json:"views"`
	}
	names := func(c *client) string {
		t.Helper()
		var l viewList
		c.must("GET", "/api/v1/plugins/views", nil, &l, 200)
		var out []string
		for _, v := range l.Views {
			out = append(out, v.Plugin+"/"+v.View+"@"+v.Slot)
		}
		return strings.Join(out, ",")
	}
	if got := names(admin); got != "example.hello/greetings@global.page,example.hello/status@admin.page,example.hello/counter@global.page,example.hello/drawing@global.page" {
		t.Fatalf("the administration's views: %s", got)
	}
	if got := names(vera); got != "example.hello/greetings@global.page,example.hello/counter@global.page,example.hello/drawing@global.page" {
		t.Fatalf("a person's views: %s", got)
	}
	guest.must("GET", "/api/v1/plugins/views", nil, nil, 401)

	var v struct {
		Tree struct {
			Kind     string `json:"kind"`
			Children []struct {
				Kind   string            `json:"kind"`
				Text   map[string]string `json:"text"`
				Action string            `json:"action"`
			} `json:"children"`
		} `json:"tree"`
		Actions map[string]struct {
			Method string `json:"method"`
			Path   string `json:"path"`
		} `json:"actions"`
	}
	vera.must("GET", "/api/v1/plugins/views/example.hello/greetings?lang=de", nil, &v, 200)
	if v.Tree.Kind != "stack" || len(v.Tree.Children) != 3 || !strings.Contains(v.Tree.Children[0].Text["de"], "Hallo vera") ||
		v.Tree.Children[2].Action != "example.hello.greeting.name" {
		t.Fatalf("the view: %+v", v.Tree)
	}
	// only the action the tree names, with how to call it
	if len(v.Actions) != 1 || v.Actions["example.hello.greeting.name"].Method != "PUT" || v.Actions["example.hello.greeting.name"].Path != "greeting/name" {
		t.Fatalf("the actions: %+v", v.Actions)
	}
	vera.must("GET", "/api/v1/plugins/views/example.hello/status", nil, nil, 404)
	admin.must("GET", "/api/v1/plugins/views/example.hello/status", nil, nil, 200)
	vera.must("GET", "/api/v1/plugins/views/example.hello/nothing", nil, nil, 404)
	// a tile without its confirmed grant ui.slot:<place> is not shown
	admin.must("GET", "/api/v1/plugins/views/example.hello/tile", nil, nil, 404)
	vera.must("GET", "/api/v1/plugins/views/example.hello/greetings?params=%5B1%5D", nil, nil, 400)
	guest.must("GET", "/api/v1/plugins/views/example.hello/greetings", nil, nil, 401)
	// the form's action works through the wiki like any other
	vera.must("PUT", "/api/v1/x/example.hello/greeting/name", map[string]string{"name": "Vera V."}, nil, 200)
}
