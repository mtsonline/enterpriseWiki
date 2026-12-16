package server_test

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKSources: a source kind of an SDK plugin (example.hello.greetings,
// the pages greeted when they were published) is a block of its own. The
// page keeps a placeholder; the list is read only when a signed-in reader
// asks for the block, with that reader's call token: each reader sees the
// elements of the wiki they may view (with the wiki's title) and the
// entries of the plugin as text. Guests see a note; settings that do not
// fit the kind are a note to the author.
func TestSDKSources(t *testing.T) {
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

	// the block is offered with the settings of the kind
	var macros []struct {
		Name   string `json:"name"`
		Group  string `json:"group"`
		Params []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"params"`
	}
	admin.must("GET", "/api/v1/macros", nil, &macros, 200)
	offered := false
	for _, m := range macros {
		offered = offered || (m.Name == "example.hello.greetings" && m.Group == "lists" && len(m.Params) >= 1 && m.Params[0].Name == "texts" && m.Params[0].Type == "bool")
	}
	if !offered {
		t.Fatalf("the block of the source kind is not offered: %+v", macros)
	}

	var bob struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "bob", "password": "Passw0rd!Passw0rd", "display_name": "Bob", "email": "bob@example.com"}, &bob, 201)
	var open, closed cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed"}}, &closed, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": bob.ID, "preset": "reader"}, nil, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	greet := func(category int64, title, text string) int64 {
		t.Helper()
		var d struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/drafts", map[string]any{"category_id": category, "type": "core.html", "title": title, "body": htmlBody("<p>x</p>")}, &d, 201)
		var p struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", fmt.Sprintf("/api/v1/drafts/%d/publish", d.ID), map[string]any{"options": map[string]any{"example.hello.greet-readers": map[string]string{"text": text}}}, &p, 200)
		return p.ID
	}
	greet(open.ID, "Alpha page", "Hello")
	greet(closed.ID, "Secret page", "Welcome")
	waitFor(t, "the greetings at the plugin", func() bool {
		var g struct {
			Greetings int64 `json:"greetings"`
		}
		admin.must("GET", "/api/v1/x/example.hello/greeting", nil, &g, 200)
		return g.Greetings == 2
	})

	var hub elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Hub",
		"body": htmlBody(`<p>Greeted:</p><div data-macro="example.hello.greetings" data-params='{"texts":"true"}'></div>` +
			`<div data-macro="example.hello.greetings" data-params='{"colour":"red"}'></div>`)}, &hub, 201)
	block := func(c *client, index int) string {
		t.Helper()
		var frag struct {
			HTML string `json:"html"`
		}
		c.must("GET", fmt.Sprintf("/api/v1/elements/%d/macro/%d?lang=en", hub.ID, index), nil, &frag, 200)
		return frag.HTML
	}
	reader := e.client()
	reader.login("bob", "Passw0rd!Passw0rd")

	// the page itself: a placeholder, nothing of the plugin
	var page elem
	reader.must("GET", fmt.Sprintf("/api/v1/elements/%d?lang=en", hub.ID), nil, &page, 200)
	if !strings.Contains(page.HTML, `data-source-list="" data-element="`+fmt.Sprint(hub.ID)+`"`) || strings.Contains(page.HTML, "Alpha page") || strings.Contains(page.HTML, "Greeting 1") {
		t.Fatalf("the page: %s", page.HTML)
	}
	// the reader: the page the reader may view, the greetings as text,
	// asked with the reader's token
	got := block(reader, 1)
	for _, want := range []string{`data-source-state="loaded"`, `>Alpha page</a>`, "Greeting 1: Hello", "Greeting 2: Welcome", "Asked for bob.",
		`<a href="https://example.com/greetings/1" rel="noopener noreferrer" target="_blank">`, `<dt>number</dt><dd>1</dd>`} {
		if !strings.Contains(got, want) {
			t.Errorf("the reader: missing %s in %s", want, got)
		}
	}
	if strings.Contains(got, "Secret page") {
		t.Fatalf("the reader sees a page the reader may not view: %s", got)
	}
	// the administration: both pages, asked with its own token
	got = block(admin, 1)
	if !strings.Contains(got, ">Secret page</a>") || !strings.Contains(got, ">Alpha page</a>") || !strings.Contains(got, "Asked for admin.") || strings.Contains(got, "bob") {
		t.Fatalf("the administration: %s", got)
	}
	// guests: a note, the plugin is not asked
	guest := e.client()
	if got = block(guest, 1); !strings.Contains(got, `data-source-state="guest"`) || strings.Contains(got, "Alpha page") || strings.Contains(got, "Greeting") {
		t.Fatalf("a guest: %s", got)
	}
	// settings that do not fit the kind: a note, the plugin is not asked
	if got = block(reader, 2); !strings.Contains(got, "ew-macro-error") || strings.Contains(got, "data-source-state") {
		t.Fatalf("settings that do not fit: %s", got)
	}
}
