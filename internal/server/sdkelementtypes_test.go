//go:build linux

package server_test

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKElementTypes: an element type of an SDK plugin builds on
// core.html and adds fields from its schema. The fields are typed and
// checked by the host, then by the plugin; the plugin renders the element
// when it is saved, without a person; the host cleans the HTML and keeps
// it with the version, so that reading never asks the plugin and the page
// stays readable while the plugin is stopped. What a client sends as the
// rendered part is thrown away.
func TestSDKElementTypes(t *testing.T) {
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
	// another plugin, to read a card that is not of its type
	notes := filepath.Join(t.TempDir(), "notes")
	build = exec.Command("go", "build", "-o", notes, "./examples/notes")
	build.Dir = "../../sdk"
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	notesManifest, err := filepath.Abs("../../sdk/examples/notes/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: []string{"content.read"}},
			{Program: notes, Manifest: notesManifest, Grants: []string{"audit.write", "notify.send", "mail.send", "content.read", "users.read"}}}
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)
	var open cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)

	// listed with the type it builds on and its fields
	var types []struct {
		ID      string `json:"id"`
		Plugin  string `json:"plugin"`
		Extends string `json:"extends"`
		Fields  []struct {
			Name     string            `json:"name"`
			Type     string            `json:"type"`
			Labels   map[string]string `json:"labels"`
			Required bool              `json:"required"`
		} `json:"fields"`
	}
	admin.must("GET", "/api/v1/element-types", nil, &types, 200)
	found := false
	for _, ty := range types {
		if ty.ID == "example.hello.card" {
			found = true
			if ty.Plugin != "example.hello" || ty.Extends != "core.html" || len(ty.Fields) != 3 || ty.Fields[0].Name != "to" || !ty.Fields[0].Required || ty.Fields[1].Type != "select" || ty.Fields[2].Labels["de"] != "Sterne" {
				t.Fatalf("the type: %+v", ty)
			}
		}
	}
	if !found {
		t.Fatalf("the type of the plugin is not listed: %+v", types)
	}

	body := func(fields map[string]any, extra ...string) map[string]any {
		b := map[string]any{"format": "markdown", "source": "Dear friends,", "fields": fields}
		if len(extra) > 0 {
			b["rendered"] = map[string]string{"html": extra[0], "text": "forged"}
		}
		return b
	}
	// the host checks the fields: required, typed, within the schema
	if code := admin.do("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "example.hello.card", "title": "Card",
		"body": body(map[string]any{"mood": "happy"})}, nil); code != 400 {
		t.Fatalf("a required field missing: %d", code)
	}
	if code := admin.do("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "example.hello.card", "title": "Card",
		"body": body(map[string]any{"to": "Ann", "stars": "9"})}, nil); code != 400 {
		t.Fatalf("a value outside the schema: %d", code)
	}
	// the plugin checks its own rule
	if code := admin.do("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "example.hello.card", "title": "Card",
		"body": body(map[string]any{"to": "Nobody"})}, nil); code != 400 {
		t.Fatalf("the plugin's rule: %d", code)
	}
	// created from the form (strings typed by the host); a forged rendered
	// part is replaced by what the plugin renders, cleaned
	var card struct {
		ID   int64          `json:"id"`
		HTML string         `json:"html"`
		Body map[string]any `json:"body"`
	}
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "example.hello.card", "title": "Card", "lang": "en",
		"body": body(map[string]any{"to": "<b>Ann</b>", "mood": "calm", "stars": "3"}, `<img src=x onerror=alert(1)>Forged`)}, &card, 201)
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d?edit=1", card.ID), nil, &card, 200)
	if !strings.Contains(card.HTML, "Dear friends,") || !strings.Contains(card.HTML, `<p class="example-hello-card">Greetings to <strong>&lt;b&gt;Ann&lt;/b&gt;</strong> ★★★</p>`) ||
		strings.Contains(card.HTML, "script") || strings.Contains(card.HTML, "Forged") || strings.Contains(card.HTML, "onerror") {
		t.Fatalf("the card: %s", card.HTML)
	}
	if f, _ := card.Body["fields"].(map[string]any); f["stars"] != float64(3) || f["mood"] != "calm" {
		t.Fatalf("the fields typed: %+v", card.Body)
	}
	// stored cleaned, not only shown cleaned
	var stored string
	if err := e.app.DB.QueryRow(context.Background(), `SELECT body->'rendered'->>'html' FROM element_revisions WHERE element_id=$1 ORDER BY id DESC LIMIT 1`, card.ID).Scan(&stored); err != nil ||
		!strings.Contains(stored, "Greetings to") || strings.Contains(stored, "script") || strings.Contains(stored, "Forged") {
		t.Fatalf("stored: %q %v", stored, err)
	}
	// what the rendering gave, kept with the version (element_data "card")
	cardData := func() (n int, state *string, num *float64, label *string) {
		t.Helper()
		err := e.app.DB.QueryRow(context.Background(), `SELECT count(*) OVER (), state, num, label FROM element_data WHERE element_id=$1 AND kind='example.hello.card' AND source='type'`, card.ID).Scan(&n, &state, &num, &label)
		if err != nil {
			t.Fatalf("the values of the card: %v", err)
		}
		return
	}
	if n, state, num, label := cardData(); n != 1 || state == nil || *state != "calm" || num == nil || *num != 3 || label == nil || *label != "<b>Ann</b>" {
		t.Fatalf("the values of the card: %d %v %v %v", n, state, num, label)
	}
	// the fields of the card: for its plugin with the right to view it,
	// never for another plugin
	var summary struct {
		Fields map[string]any `json:"fields"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/x/example.hello/elements/%d/summary", card.ID), nil, &summary, 200)
	if summary.Fields["to"] != "<b>Ann</b>" || summary.Fields["stars"] != float64(3) {
		t.Fatalf("the fields for the plugin of the type: %+v", summary)
	}
	var foreign struct {
		Title      string `json:"title"`
		TypeFields string `json:"type_fields"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/x/example.notes/pages/%d", card.ID), nil, &foreign, 200)
	if foreign.Title != "Card" || foreign.TypeFields != "" {
		t.Fatalf("the fields for another plugin: %+v", foreign)
	}
	var rep struct {
		Items []struct {
			Lang string         `json:"lang"`
			Data map[string]any `json:"data"`
		} `json:"items"`
	}
	admin.must("GET", "/api/v1/data/example.hello.card", nil, &rep, 200)
	if len(rep.Items) != 1 || rep.Items[0].Lang != "en" || rep.Items[0].Data["mood"] != "calm" {
		t.Fatalf("the report of cards: %+v", rep.Items)
	}
	// found by the search with what the plugin rendered
	var hits struct {
		Elements []struct {
			ID int64 `json:"element_id"`
		} `json:"elements"`
	}
	admin.must("GET", "/api/v1/search?q=Greetings", nil, &hits, 200)
	if len(hits.Elements) == 0 || hits.Elements[0].ID != card.ID {
		t.Fatalf("the search: %+v", hits)
	}
	// saved again: rendered anew
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", card.ID), map[string]any{"lang": "en", "title": "Card", "base_rev": 1,
		"body": body(map[string]any{"to": "Bo", "stars": 1})}, nil, 200)
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", card.ID), nil, &card, 200)
	if !strings.Contains(card.HTML, "<strong>Bo</strong> ★</p>") {
		t.Fatalf("rendered anew: %s", card.HTML)
	}
	// and its values replaced, not added
	if n, state, num, label := cardData(); n != 1 || state != nil || num == nil || *num != 1 || *label != "Bo" {
		t.Fatalf("the values after saving again: %d %v %v %v", n, state, num, label)
	}
	// the plugin stopped: the page stays readable, from what was stored
	e.app.Instance.SDK.Stop()
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", card.ID), nil, &card, 200)
	if !strings.Contains(card.HTML, "<strong>Bo</strong>") {
		t.Fatalf("readable while the plugin is stopped: %s", card.HTML)
	}
	// saving needs the plugin: refused with a clear message, nothing stored
	if code := admin.do("PUT", fmt.Sprintf("/api/v1/elements/%d", card.ID), map[string]any{"lang": "en", "title": "Card", "base_rev": 2,
		"body": body(map[string]any{"to": "Cy"})}, nil); code != 400 {
		t.Fatalf("saved without the plugin: %d", code)
	}
	// a body that did not come through the plugin (an import, a restored
	// backup) is cleaned again when shown
	if _, err := e.app.DB.Exec(context.Background(), `UPDATE element_revisions SET body = jsonb_set(body, '{rendered,html}', to_jsonb('<script>alert(1)</script><p onclick="x()">Imported</p>'::text)) WHERE element_id=$1`, card.ID); err != nil {
		t.Fatal(err)
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", card.ID), nil, &card, 200)
	if !strings.Contains(card.HTML, "Imported") || strings.Contains(card.HTML, "script") || strings.Contains(card.HTML, "onclick") {
		t.Fatalf("an imported body: %s", card.HTML)
	}
}
