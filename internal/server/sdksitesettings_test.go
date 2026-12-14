package server_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKSettingsPerSite: a plugin with settings per site (manifest:
// settings_per_site) gets, on each site, that site's settings, and what a
// site does not set it has from the main site; it is told about the
// changes of every site. A plugin without them has the main site's
// settings everywhere, and another site refuses to change them, because
// the value would do nothing there. The plugins run as real processes
// (sdk/examples/hello, then with a copy of its manifest without settings
// per site).
func TestSDKSettingsPerSite(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "hello")
	build := exec.Command("go", "build", "-o", program, "./examples/hello")
	build.Dir = "../../sdk"
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	perSite, err := filepath.Abs("../../sdk/examples/hello/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(perSite)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte("\nsettings_per_site: true\n")) {
		t.Fatal("the example plugin has settings per site")
	}
	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: perSite}}
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("POST", "/api/v1/instance/sites", map[string]any{"name": "docs", "title": "Docs", "hostnames": []string{"docs.example.test"}}, nil, 201)

	settings := func(id string, v map[string]any) int {
		return admin.do("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{id: v}}, nil)
	}
	type greet struct {
		Greeting string `json:"greeting"`
		Changes  int64  `json:"settings_changes"`
	}
	greeting := func(id string) greet {
		var g greet
		admin.must("GET", "/api/v1/x/"+id+"/greeting", nil, &g, 200)
		return g
	}
	// the main site
	if c := settings("example.hello", map[string]any{"greeting": "Hello"}); c != 200 {
		t.Fatalf("settings on main: %d", c)
	}
	if g := greeting("example.hello"); g.Greeting != "Hello" {
		t.Fatalf("main: %+v", g)
	}

	// the site docs: first the main site's greeting, then its own
	admin.host = "docs.example.test"
	admin.login("admin", adminPW)
	if g := greeting("example.hello"); g.Greeting != "Hello" {
		t.Fatalf("docs without settings of its own: %+v", g)
	}
	before := greeting("example.hello").Changes
	if c := settings("example.hello", map[string]any{"greeting": "Servus"}); c != 200 {
		t.Fatalf("settings per site on docs: %d", c)
	}
	waitFor(t, "the change on docs at the plugin", func() bool { return greeting("example.hello").Changes > before })
	if g := greeting("example.hello"); g.Greeting != "Servus" {
		t.Fatalf("docs with its own greeting: %+v", g)
	}
	// main keeps its own greeting
	admin.host = ""
	if g := greeting("example.hello"); g.Greeting != "Hello" {
		t.Fatalf("main after docs changed: %+v", g)
	}
	// the administration says which plugins have settings per site
	var list struct {
		Plugins []struct {
			ID      string `json:"id"`
			PerSite bool   `json:"settings_per_site"`
		} `json:"plugins"`
	}
	admin.must("GET", "/api/v1/admin/plugins/sdk", nil, &list, 200)
	if len(list.Plugins) != 1 || !list.Plugins[0].PerSite {
		t.Fatalf("settings per site in the administration: %+v", list.Plugins)
	}

	// the same plugin without settings per site: the main site's settings
	// apply on docs too, and docs refuses to change them
	// (the program embeds its manifest: built again with the changed one)
	sharedManifest := filepath.Join(dir, "shared.yaml")
	if err := os.WriteFile(sharedManifest, bytes.Replace(raw, []byte("\nsettings_per_site: true\n"), []byte("\n"), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	// its texts lie next to the manifest (manifest: languages)
	if err := os.MkdirAll(filepath.Join(dir, "locales"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, lang := range []string{"en", "de"} {
		texts, err := os.ReadFile(filepath.Join(filepath.Dir(perSite), "locales", lang+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "locales", lang+".json"), texts, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	overlay := filepath.Join(dir, "overlay.json")
	ov, err := json.Marshal(map[string]map[string]string{"Replace": {perSite: sharedManifest}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overlay, ov, 0o600); err != nil {
		t.Fatal(err)
	}
	sharedProgram := filepath.Join(dir, "hello-shared")
	build = exec.Command("go", "build", "-overlay", overlay, "-o", sharedProgram, "./examples/hello")
	build.Dir = "../../sdk"
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	e.app.Instance.SDK.Stop()
	e2 := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: sharedProgram, Manifest: sharedManifest}}
	})
	t.Cleanup(e2.app.Instance.SDK.Stop)
	admin = e2.client()
	admin.login("admin", adminPW)
	admin.must("POST", "/api/v1/instance/sites", map[string]any{"name": "docs", "title": "Docs", "hostnames": []string{"docs.example.test"}}, nil, 201)
	if c := settings("example.hello", map[string]any{"greeting": "Hello"}); c != 200 {
		t.Fatalf("shared settings on main: %d", c)
	}
	admin.host = "docs.example.test"
	admin.login("admin", adminPW)
	if g := greeting("example.hello"); g.Greeting != "Hello" {
		t.Fatalf("docs, plugin with shared settings: %+v", g)
	}
	if c := settings("example.hello", map[string]any{"greeting": "Moin"}); c != 400 {
		t.Fatalf("settings for all sites changed on docs: %d", c)
	}
	// sent unchanged (as by an import of the settings) it passes
	if c := settings("example.hello", map[string]any{"greeting": "Hello"}); c != 200 {
		t.Fatalf("unchanged settings for all sites on docs: %d", c)
	}
	admin.host = ""
	admin.must("GET", "/api/v1/admin/plugins/sdk", nil, &list, 200)
	if len(list.Plugins) != 1 || list.Plugins[0].PerSite {
		t.Fatalf("settings for all sites in the administration: %+v", list.Plugins)
	}
}
