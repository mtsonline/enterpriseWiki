package server_test

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/plugins/content_forms"
)

// TestSDKFormFieldTypes: a form field type of an SDK plugin (the example
// hello: an ISBN). The form editor is offered it; a form may use only
// types a usable extension offers; a submitted value is checked and
// normalised by the plugin (a wrong one is a problem of the field with
// the plugin's reason, in the language of the form); with the plugin
// stopped a submission is refused, so nothing unchecked is kept.
func TestSDKFormFieldTypes(t *testing.T) {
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
	guest := e.client()

	var meta struct {
		ExtTypes []struct {
			ID     string            `json:"id"`
			Labels map[string]string `json:"labels"`
		} `json:"ext_types"`
	}
	admin.must("GET", "/api/v1/x/content.forms/meta", nil, &meta, 200)
	if len(meta.ExtTypes) != 1 || meta.ExtTypes[0].ID != "example.hello.isbn" || meta.ExtTypes[0].Labels["de"] != "ISBN (Beispiel-Plugin)" {
		t.Fatalf("extension types: %+v", meta.ExtTypes)
	}

	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Orders"}, "rules": []map[string]any{
		{"subject_type": "guest", "permissions": 1}}}, &c, 201)
	def := func(typ string) map[string]any {
		return map[string]any{"fields": []map[string]any{
			{"id": "name", "type": "text", "label": "Name", "required": true},
			{"id": "book", "type": typ, "label": "ISBN", "required": true},
		}, "targets": map[string]any{"store": true}}
	}
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "content.forms", "title": "Wrong", "body": def("example.nobody.isbn")}, nil, 400)
	var form elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "content.forms", "title": "Order a book", "body": def("example.hello.isbn")}, &form, 201)
	if html := viewHTML(t, guest, form.ID); !strings.Contains(html, `type="text"`) || !strings.Contains(html, "ISBN") {
		t.Fatalf("the field is not shown as a text field")
	}

	old := content_forms.MinAge
	content_forms.MinAge = 0
	t.Cleanup(func() { content_forms.MinAge = old })
	submit := func(isbn string) (int, string) {
		var st struct {
			Token string `json:"token"`
		}
		guest.must("GET", fmt.Sprintf("/api/v1/x/content.forms/elements/%d/start", form.ID), nil, &st, 200)
		return guest.submitForm(t, form.ID, map[string]any{"token": st.Token, "values": map[string]any{"name": "Ann", "book": isbn}}, nil)
	}
	// a wrong check digit: a problem of the field, with the plugin's reason
	code, body := submit("978-3-16-148410-1")
	if code != 422 || !strings.Contains(body, `"extension"`) || !strings.Contains(body, "not a valid ISBN") {
		t.Fatalf("a wrong ISBN: %d %s", code, body)
	}
	// right: kept as the plugin normalised it
	if code, body := submit("978-3-16-148410-0"); code != 201 && code != 200 {
		t.Fatalf("submit: %d %s", code, body)
	}
	var raw []byte
	if err := e.app.DB.QueryRow(ctx, `SELECT data FROM plugin_form_submissions WHERE element_id=$1`, form.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"9783161484100"`) {
		t.Fatalf("kept: %s", raw)
	}

	// the plugin stopped: refused, nothing kept
	e.app.Instance.SDK.Stop()
	if code, _ := submit("978-3-16-148410-0"); code == 200 || code == 201 {
		t.Fatalf("a value kept without its plugin: %d", code)
	}
	var n int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM plugin_form_submissions WHERE element_id=$1`, form.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("submissions: %d %v", n, err)
	}
}
