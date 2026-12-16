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

// TestSDKViewPlaces: views of SDK plugins beside content. The wiki hands
// the plugin exactly the page (element.panel, element.action) or the
// space (space.sidebar), only one the person may see; anything else is
// refused before the plugin is asked. Each place needs its grant
// ui.slot:<place>.
func TestSDKViewPlaces(t *testing.T) {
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
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest,
			Grants: []string{"ui.slot:element.panel", "ui.slot:element.action", "ui.slot:space.sidebar"}}}
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)
	var paula struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "paula", "password": "Places-Pw-1234567", "display_name": "Paula"}, &paula, 201)
	reader := e.client()
	reader.login("paula", "Places-Pw-1234567")

	type ref struct {
		ID int64 `json:"id"`
	}
	var shared, closed, sub ref
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Shared space"}}, &shared, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", shared.ID), map[string]any{"subject_type": "user", "subject_id": paula.ID, "permissions": 1}, nil, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed space"}}, &closed, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Inside"}, "parent_id": shared.ID}, &sub, 201)
	var page, hidden ref
	body := map[string]any{"format": "markdown", "source": "Hello"}
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": shared.ID, "type": "core.html", "title": "Visible", "body": body}, &page, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": closed.ID, "type": "core.html", "title": "Hidden", "body": body}, &hidden, 201)

	view := func(c *client, name, params string, want int) string {
		t.Helper()
		var v struct {
			Tree struct {
				Text map[string]string `json:"text"`
			} `json:"tree"`
		}
		c.must("GET", "/api/v1/plugins/views/example.hello/"+name+"?lang=en&params="+url.QueryEscape(params), nil, &v, want)
		return v.Tree.Text["en"]
	}
	if got := view(reader, "page-panel", fmt.Sprintf(`{"element": %d}`, page.ID), 200); got != fmt.Sprintf("Hello, page %d!", page.ID) {
		t.Fatalf("the panel of a page: %q", got)
	}
	if got := view(reader, "page-action", fmt.Sprintf(`{"element": %d}`, page.ID), 200); !strings.HasPrefix(got, "Hello, page") {
		t.Fatalf("the menu entry of a page: %q", got)
	}
	if got := view(reader, "space-panel", fmt.Sprintf(`{"space": %d}`, shared.ID), 200); got != fmt.Sprintf("Hello, space %d!", shared.ID) {
		t.Fatalf("the panel of a space: %q", got)
	}
	// a page or space the person may not see: as if it did not exist
	view(reader, "page-panel", fmt.Sprintf(`{"element": %d}`, hidden.ID), 404)
	view(reader, "page-panel", `{"element": 999999999}`, 404)
	view(reader, "space-panel", fmt.Sprintf(`{"space": %d}`, closed.ID), 404)
	admin.must("GET", "/api/v1/plugins/views/example.hello/space-panel?params="+url.QueryEscape(fmt.Sprintf(`{"space": %d}`, closed.ID)), nil, nil, 200)
	// a category inside a space is no space
	view(reader, "space-panel", fmt.Sprintf(`{"space": %d}`, sub.ID), 404)
	// exactly the one parameter of the place, a whole number
	for _, p := range []string{``, `{}`, fmt.Sprintf(`{"element": %d, "extra": 1}`, page.ID), `{"element": "1"}`, `{"element": 1.5}`, `{"element": -1}`, fmt.Sprintf(`{"space": %d}`, shared.ID)} {
		view(reader, "page-panel", p, 400)
	}
	view(reader, "space-panel", fmt.Sprintf(`{"element": %d}`, page.ID), 400)
}
