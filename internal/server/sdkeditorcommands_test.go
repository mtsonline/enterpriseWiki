package server_test

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKEditorCommands: the "/" commands of an SDK plugin (the example
// hello). They are listed for a signed-in person with their form; running
// one returns Markdown or the plugin's own block, written as the editor
// writes it, and saves nothing. The form is checked before the plugin is
// asked; a page the person may not edit, an unknown command and guests are
// refused; with the plugin stopped nothing is run.
func TestSDKEditorCommands(t *testing.T) {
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

	var list struct {
		Commands []struct {
			Plugin string            `json:"plugin"`
			Name   string            `json:"name"`
			Labels map[string]string `json:"labels"`
			Params []struct {
				Name string `json:"name"`
			} `json:"params"`
		} `json:"commands"`
	}
	admin.must("GET", "/api/v1/editor/commands", nil, &list, 200)
	found := false
	for _, c := range list.Commands {
		found = found || (c.Plugin == "example.hello" && c.Name == "greeting" && c.Labels["de"] == "Gruß als Text (Beispiel-Plugin)" && len(c.Params) == 1 && c.Params[0].Name == "to")
	}
	if !found {
		t.Fatalf("the command is not listed: %+v", list.Commands)
	}

	run := func(cl *client, name string, body map[string]any, want int) string {
		t.Helper()
		var out struct {
			Markdown string `json:"markdown"`
		}
		cl.must("POST", "/api/v1/editor/commands/example.hello/"+name, body, &out, want)
		return out.Markdown
	}
	// Markdown, with the text of the form escaped by the plugin
	if md := run(admin, "greeting", map[string]any{"params": map[string]string{"to": "Ada *bold*"}}, 200); md != `**Hello, Ada \*bold\*!**` {
		t.Fatalf("markdown: %q", md)
	}
	// the selection when the form is empty
	if md := run(admin, "greeting", map[string]any{"selection": "team"}, 200); md != "**Hello, team!**" {
		t.Fatalf("selection: %q", md)
	}
	// the plugin's own block, written as the editor writes it
	if md := run(admin, "greeting-block", map[string]any{"params": map[string]string{"to": "the team"}}, 200); md != "::example.hello.greeting{to=\"the team\"}\n" {
		t.Fatalf("block: %q", md)
	}
	// the form is checked before the plugin is asked
	run(admin, "greeting-block", map[string]any{"params": map[string]string{}}, 400)
	run(admin, "greeting", map[string]any{"params": map[string]string{"to": strings.Repeat("x", 41)}}, 400)
	run(admin, "greeting", map[string]any{"params": map[string]string{"other": "x"}}, 400)
	// unknown commands and plugins
	run(admin, "nothing", map[string]any{}, 404)
	admin.must("POST", "/api/v1/editor/commands/example.nobody/greeting", map[string]any{}, nil, 404)

	// a page the person may not edit
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed"}}, &c, 201)
	var page elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Closed", "body": htmlBody("<p>c</p>")}, &page, 201)
	run(admin, "greeting", map[string]any{"element": page.ID}, 200)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "reader", "password": "Pw-reader-Passw0rd!xy", "roles": []int64{}}, nil, 201)
	reader := e.client()
	reader.login("reader", "Pw-reader-Passw0rd!xy")
	if code := reader.do("POST", "/api/v1/editor/commands/example.hello/greeting", map[string]any{"element": page.ID}, nil); code != 403 && code != 404 {
		t.Fatalf("a page the person may not edit: %d", code)
	}
	// nothing for guests
	guest := e.client()
	if code := guest.do("GET", "/api/v1/editor/commands", nil, nil); code != 401 {
		t.Fatalf("list as a guest: %d", code)
	}
	if code := guest.do("POST", "/api/v1/editor/commands/example.hello/greeting", map[string]any{}, nil); code != 401 && code != 403 {
		t.Fatalf("run as a guest: %d", code)
	}

	// the plugin stopped (the wiki shuts down): nothing is run
	e.app.Instance.SDK.Stop()
	if code := admin.do("POST", "/api/v1/editor/commands/example.hello/greeting", map[string]any{}, nil); code == 200 {
		t.Fatalf("a command of a stopped plugin: %d", code)
	}
}
