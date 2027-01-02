package server_test

import (
	"encoding/base64"
	"fmt"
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
				Source string            `json:"source"`
				HTML   string            `json:"html"`
			} `json:"children"`
		} `json:"tree"`
		Actions map[string]struct {
			Method string `json:"method"`
			Path   string `json:"path"`
		} `json:"actions"`
	}
	vera.must("GET", "/api/v1/plugins/views/example.hello/greetings?lang=de", nil, &v, 200)
	if v.Tree.Kind != "stack" || len(v.Tree.Children) != 5 || !strings.Contains(v.Tree.Children[0].Text["de"], "Hallo vera") ||
		v.Tree.Children[3].Action != "example.hello.greeting.name" || v.Tree.Children[4].Action != "example.hello.greeting.later" {
		t.Fatalf("the view: %+v", v.Tree)
	}
	// the Markdown of the plugin: rendered and cleaned by the wiki
	if md := v.Tree.Children[1]; md.Kind != "markdown" || !strings.Contains(md.HTML, "<strong>Dateien</strong>") || !strings.Contains(md.HTML, `href="/app/help"`) {
		t.Fatalf("the Markdown of the view: %+v", md)
	}
	// only the actions the tree names, with how to call them
	if len(v.Actions) != 2 || v.Actions["example.hello.greeting.name"].Method != "PUT" || v.Actions["example.hello.greeting.name"].Path != "greeting/name" ||
		v.Actions["example.hello.greeting.later"].Path != "greeting/later" {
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

	// a form and a button for one greeting name it in their params, which
	// fill the {name} of the action's path (files/{name})
	var c struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Greeted"}}, &c, 201)
	var d struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/drafts", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Greeted page", "body": htmlBody("<p>x</p>")}, &d, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/drafts/%d/publish", d.ID), map[string]any{"options": map[string]any{"example.hello.greet-readers": map[string]string{"text": "Hello there"}}}, nil, 200)
	waitFor(t, "the greeting at the plugin", func() bool {
		var g struct {
			Greetings int64 `json:"greetings"`
		}
		admin.must("GET", "/api/v1/x/example.hello/greeting", nil, &g, 200)
		return g.Greetings == 1
	})
	var w struct {
		Tree struct {
			Children []struct {
				Kind   string         `json:"kind"`
				Action string         `json:"action"`
				Params map[string]any `json:"params"`
			} `json:"children"`
		} `json:"tree"`
		Actions map[string]struct {
			Method string `json:"method"`
			Path   string `json:"path"`
		} `json:"actions"`
	}
	admin.must("GET", "/api/v1/plugins/views/example.hello/greetings", nil, &w, 200)
	if n := len(w.Tree.Children); n != 8 || w.Tree.Children[5].Kind != "form" || w.Tree.Children[5].Params["name"] != "greeting-1" ||
		w.Tree.Children[6].Kind != "form" || w.Tree.Children[6].Action != "example.hello.files.upload" ||
		w.Tree.Children[7].Kind != "button" || w.Tree.Children[7].Params["name"] != "greeting-1" {
		t.Fatalf("the view with a greeting: %+v", w.Tree.Children)
	}
	if a := w.Actions["example.hello.files.put"]; a.Method != "PUT" || a.Path != "files/{name}" {
		t.Fatalf("the action of the form: %+v", w.Actions)
	}
	if a := w.Actions["example.hello.files.delete"]; a.Method != "DELETE" || a.Path != "files/{name}" {
		t.Fatalf("the action of the button: %+v", w.Actions)
	}

	// the file field: the wiki checks the file before the plugin gets it
	upload := func(name, typ string, data []byte) int {
		return admin.do("POST", "/api/v1/x/example.hello/files/greeting-1/upload",
			map[string]any{"file": map[string]string{"name": name, "type": typ, "data": base64.StdEncoding.EncodeToString(data)}}, nil)
	}
	for name, c := range map[string]struct {
		name, typ string
		data      []byte
	}{
		"an image as text": {"hello.txt", "text/plain", []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")},
		"not accepted":     {"hello.csv", "text/csv", []byte("a,b")},
		"a directory":      {"../hello.txt", "text/plain", []byte("Hello")},
	} {
		if code := upload(c.name, c.typ, c.data); code != 400 {
			t.Errorf("%s: %d", name, code)
		}
	}
	// accepted by the wiki: the plugin gets it, and without the optional
	// grant of its file area (not given here) it answers 403
	if code := upload("hello.txt", "text/plain", []byte("Hello from a file")); code != 403 {
		t.Fatalf("a text file: %d", code)
	}
}
