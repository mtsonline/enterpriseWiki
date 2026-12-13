//go:build linux

package server_test

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKMacros: a block of an SDK plugin in a page is rendered by the
// plugin as the host allows it: the settings checked against the schema of
// the manifest before the plugin sees them, in the language of the page,
// the same for every reader, the HTML cleaned; the block is offered in the
// editor with its settings, and a block that cannot be shown leaves a note
// while the rest of the page stays.
func TestSDKMacros(t *testing.T) {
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
	admin := e.client()
	admin.login("admin", adminPW)
	guest := e.client()
	var open cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	md := func(src string) map[string]any { return map[string]any{"format": "markdown", "source": src} }

	// offered in the editor, with the settings of the schema
	var macros []struct {
		Name   string `json:"name"`
		Plugin string `json:"plugin"`
		Group  string `json:"group"`
		Params []struct {
			Name   string            `json:"name"`
			Type   string            `json:"type"`
			Labels map[string]string `json:"labels"`
		} `json:"params"`
	}
	admin.must("GET", "/api/v1/macros", nil, &macros, 200)
	found := false
	for _, m := range macros {
		if m.Name == "example.hello.greeting" {
			found = true
			if m.Plugin != "example.hello" || m.Group != "text" || len(m.Params) < 1 || m.Params[0].Name != "to" || m.Params[0].Type != "text" || m.Params[0].Labels["de"] != "An wen" {
				t.Fatalf("the block in the editor: %+v", m)
			}
		}
	}
	if !found {
		t.Fatal("the block of the plugin is not offered")
	}

	var page elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Greeting page",
		"body": md("Before.\n\n::example.hello.greeting{to=\"<b>Ann</b> & Bo\"}\n\nAfter.\n")}, &page, 201)
	var shown elem
	guest.must("GET", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, &shown, 200)
	if !strings.Contains(shown.HTML, `<p class="example-hello">Hello, <strong>&lt;b&gt;Ann&lt;/b&gt; &amp; Bo</strong>!</p>`) ||
		!strings.Contains(shown.HTML, "Before.") || !strings.Contains(shown.HTML, "After.") {
		t.Fatalf("the block for a guest: %s", shown.HTML)
	}
	var adminView elem
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, &adminView, 200)
	if !strings.Contains(adminView.HTML, `Hello, <strong>&lt;b&gt;Ann&lt;/b&gt; &amp; Bo</strong>!`) {
		t.Fatalf("the block for the administrator: %s", adminView.HTML)
	}

	// settings outside the schema never reach the plugin: a note instead
	var bad elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Bad block",
		"body": md("Still here.\n\n::example.hello.greeting{to=\"" + strings.Repeat("x", 41) + "\"}\n\n::example.hello.greeting{other=1}\n")}, &bad, 201)
	guest.must("GET", fmt.Sprintf("/api/v1/elements/%d", bad.ID), nil, &shown, 200)
	if strings.Count(shown.HTML, `class="ew-macro-error"`) != 2 || strings.Contains(shown.HTML, "example-hello") || !strings.Contains(shown.HTML, "Still here.") {
		t.Fatalf("blocks with invalid settings: %s", shown.HTML)
	}
}
