package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKPropertyTypes: a property type of an SDK plugin (the example
// hello: an ISBN). It is offered with the own types; a property of it is
// checked by the plugin when saved (a wrong check digit is refused, with
// the plugin's reason) and kept with the plugin's text in every language
// and its sort key, so lists never ask the plugin. With the plugin
// stopped, values stay readable and a new value is refused: nothing
// unchecked is kept. A type no plugin offers cannot be chosen.
func TestSDKPropertyTypes(t *testing.T) {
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
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)

	var types struct {
		Types []struct {
			ID     string            `json:"id"`
			Group  string            `json:"group"`
			Labels map[string]string `json:"labels"`
		} `json:"types"`
	}
	admin.must("GET", "/api/v1/x/core.properties/types", nil, &types, 200)
	offered := false
	for _, x := range types.Types {
		offered = offered || (x.ID == "example.hello.isbn" && x.Group == "plugin" && x.Labels["de"] == "ISBN (Beispiel-Plugin)")
	}
	if !offered {
		t.Fatalf("the type of the plugin is not offered: %+v", types.Types)
	}
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Books"}}, &c, 201)
	admin.must("POST", "/api/v1/x/core.properties/defs", map[string]any{"category_id": c.ID, "key": "isbn", "type": "example.hello.isbn", "labels": map[string]string{"en": "ISBN"}}, nil, 201)
	admin.must("POST", "/api/v1/x/core.properties/defs", map[string]any{"category_id": c.ID, "key": "other", "type": "example.nobody.isbn", "labels": map[string]string{"en": "Other"}}, nil, 400)

	var page elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "A book", "body": htmlBody("<p>b</p>")}, &page, 201)
	values := fmt.Sprintf("/api/v1/x/core.properties/elements/%d", page.ID)
	// a wrong check digit: refused with the plugin's reason
	st, out := admin.rawJSON("PUT", values, map[string]any{"values": map[string]any{"isbn": "978-3-16-148410-1"}})
	if msg, _ := out["error"].(map[string]any)["message"].(string); st != 400 || msg == "" {
		t.Fatalf("a wrong ISBN: %d %v", st, out)
	}
	if st, out := admin.rawJSON("PUT", values, map[string]any{"values": map[string]any{"isbn": "978-3-16-148410-0"}}); st != 200 {
		t.Fatalf("saving: %d %v", st, out)
	}
	var p propItems
	admin.must("GET", values, nil, &p, 200)
	var kept struct {
		Value json.RawMessage   `json:"value"`
		Text  map[string]string `json:"text"`
		Sort  string            `json:"sort"`
	}
	if err := json.Unmarshal([]byte(p.value("isbn")), &kept); err != nil || string(kept.Value) != `"9783161484100"` ||
		kept.Text["en"] != "ISBN 9783161484100" || kept.Text["de"] != "ISBN 9783161484100" || kept.Sort != "9783161484100" {
		t.Fatalf("kept: %s %v", p.value("isbn"), err)
	}
	var txt string
	if err := e.app.DB.QueryRow(ctx, `SELECT txt FROM plugin_prop_values WHERE element_id = $1 AND key = 'isbn'`, page.ID).Scan(&txt); err != nil || txt != "9783161484100" {
		t.Fatalf("the sort key in txt: %q %v", txt, err)
	}

	// a value sent in the kept form is checked like any other, never kept as sent
	forged := map[string]any{"value": "1", "text": map[string]string{"en": "forged"}, "sort": "1"}
	if code := admin.do("PUT", values, map[string]any{"values": map[string]any{"isbn": forged}}, nil); code != 400 {
		t.Fatalf("a value in the kept form: %d", code)
	}
	// the plugin stopped: readable as kept, a new value refused
	e.app.Instance.SDK.Stop()
	admin.must("GET", values, nil, &p, 200)
	if p.value("isbn") == "" {
		t.Fatal("the value is not readable without the plugin")
	}
	if code := admin.do("PUT", values, map[string]any{"values": map[string]any{"isbn": "0-306-40615-2"}}, nil); code != 400 {
		t.Fatalf("a value saved without its plugin: %d", code)
	}
	if err := e.app.DB.QueryRow(ctx, `SELECT txt FROM plugin_prop_values WHERE element_id = $1 AND key = 'isbn'`, page.ID).Scan(&txt); err != nil || txt != "9783161484100" {
		t.Fatalf("the value changed without its plugin: %q %v", txt, err)
	}
}
