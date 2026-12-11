package server_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// TestDrawing: a drawing is saved with its scene and picture, shown as an
// image with its text alternative, found by its texts, shown in a page by
// the macro only to readers who may see it, changed later as a new
// version, and refused when its picture or scene could run or load
// something.
func TestDrawing(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	type obj struct {
		ID int64 `json:"id"`
	}
	var open, closed, rea obj
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Sketches"}}, &open, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Board"}}, &closed, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "rea", "password": "Passw0rd!Passw0rd"}, &rea, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": rea.ID, "permissions": 1}, nil, 201)

	svg, err := os.ReadFile("../../plugins/content_drawing/testdata/excalidraw.svg")
	if err != nil {
		t.Fatal(err)
	}
	scene := map[string]any{"type": "excalidraw", "version": 2, "source": "https://example.com",
		"elements": []map[string]any{
			{"id": "a", "type": "rectangle", "x": 0, "y": 0, "width": 100, "height": 50, "customData": map[string]string{"x": "y"}},
			{"id": "b", "type": "text", "text": "Quokka plan", "x": 0, "y": 60},
			{"id": "c", "type": "ellipse", "isDeleted": true},
		},
		"appState": map[string]any{"viewBackgroundColor": "#ffffff", "collaborators": []string{}}, "files": map[string]any{}}
	body := func(alt string, svg string, sc any) map[string]any {
		return map[string]any{"alt": alt, "description": "Our plan in one picture", "scene": sc, "svg": svg}
	}
	draw := func(cat int64, alt string) int64 {
		var d obj
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": cat, "type": "content.drawing", "title": alt, "lang": "en", "body": body(alt, string(svg), scene)}, &d, 201)
		return d.ID
	}
	shown := draw(open.ID, "A plan with a box")
	secret := draw(closed.ID, "Board walrus")

	// stored as written anew: no comment, no metadata, no data of other
	// applications, no deleted shapes, only the background of the settings
	var ed elem
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d?lang=en&edit=1", shown), nil, &ed, 200)
	var b struct {
		Alt   string          `json:"alt"`
		SVG   string          `json:"svg"`
		Scene json.RawMessage `json:"scene"`
		W     float64         `json:"width"`
	}
	if err := json.Unmarshal(ed.Body, &b); err != nil {
		t.Fatal(err)
	}
	sc := string(b.Scene)
	if strings.Contains(b.SVG, "<!--") || strings.Contains(b.SVG, "metadata") || strings.Contains(sc, "customData") || strings.Contains(sc, `"id":"c"`) ||
		strings.Contains(sc, "collaborators") || strings.Contains(sc, "example.com") || !strings.Contains(sc, "Quokka plan") || b.W != 470 {
		t.Fatalf("stored drawing: %s / %.0f", sc, b.W)
	}
	// shown as a picture with its text alternative and size
	reader := e.client()
	reader.login("rea", "Passw0rd!Passw0rd")
	var v elem
	reader.must("GET", fmt.Sprintf("/api/v1/elements/%d?lang=en", shown), nil, &v, 200)
	if !strings.Contains(v.HTML, `<img class="ewdraw-img" src="data:image/svg+xml;base64,`+base64.StdEncoding.EncodeToString([]byte(b.SVG))+`" alt="A plan with a box" width="470" height="361"`) ||
		!strings.Contains(v.HTML, "<figcaption") {
		t.Fatalf("drawing html: %.400s", v.HTML)
	}

	// in a page: the drawing the reader may see, not the other one
	var page obj
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Plan page",
		"body": map[string]any{"format": "markdown", "source": fmt.Sprintf("Intro\n\n::drawing{id=%d}\n\n::drawing{id=%d}\n", shown, secret)}}, &page, 201)
	reader.must("GET", fmt.Sprintf("/api/v1/elements/%d?lang=en", page.ID), nil, &v, 200)
	if !strings.Contains(v.HTML, `alt="A plan with a box"`) || strings.Contains(v.HTML, "walrus") {
		t.Fatalf("page with drawings: %.600s", v.HTML)
	}
	// the macro shows drawings only, never another element
	var other obj
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Other",
		"body": map[string]any{"format": "markdown", "source": "Secret otter"}}, &other, 201)
	var host obj
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Host",
		"body": map[string]any{"format": "markdown", "source": fmt.Sprintf("::drawing{id=%d}\n", other.ID)}}, &host, 201)
	reader.must("GET", fmt.Sprintf("/api/v1/elements/%d?lang=en", host.ID), nil, &v, 200)
	if strings.Contains(v.HTML, "otter") {
		t.Fatalf("the macro showed a page: %.400s", v.HTML)
	}

	// found by the text in the drawing
	var hits struct {
		Elements []struct {
			ID int64 `json:"element_id"`
		} `json:"elements"`
	}
	reader.must("GET", "/api/v1/search?q=quokka", nil, &hits, 200)
	if len(hits.Elements) != 1 || hits.Elements[0].ID != shown {
		t.Fatalf("search: %+v", hits)
	}

	// changed later: a new version
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", shown), map[string]any{"lang": "en", "title": "A plan", "body": body("A plan with two boxes", string(svg), scene), "base_rev": ed.Rev}, nil, 200)
	reader.must("GET", fmt.Sprintf("/api/v1/elements/%d?lang=en", page.ID), nil, &v, 200)
	if !strings.Contains(v.HTML, `alt="A plan with two boxes"`) {
		t.Fatal("the page does not show the changed drawing")
	}

	// refused: what could run or load, and a drawing without its text
	// alternative
	bad := func(name string, b map[string]any) {
		t.Helper()
		if code := admin.do("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "content.drawing", "title": "Bad", "lang": "en", "body": b}, nil); code != 400 {
			t.Errorf("%s: %d", name, code)
		}
	}
	withScript := strings.Replace(string(svg), "<defs>", `<defs><script>alert(1)</script>`, 1)
	bad("script", body("x", withScript, scene))
	bad("event", body("x", strings.Replace(string(svg), "<rect ", `<rect onclick="alert(1)" `, 1), scene))
	bad("no alt", body(" ", string(svg), scene))
	bad("picture without scene", body("x", string(svg), nil))
	for _, kind := range []string{"image", "embeddable", "iframe"} {
		bad(kind, body("x", string(svg), map[string]any{"type": "excalidraw", "elements": []map[string]any{{"type": kind, "link": "https://example.com"}}}))
	}
	bad("files", body("x", string(svg), map[string]any{"type": "excalidraw", "elements": []any{}, "files": map[string]any{"f": map[string]string{"dataURL": "data:image/png;base64,AAAA"}}}))
	bad("script link", body("x", string(svg), map[string]any{"type": "excalidraw", "elements": []map[string]any{{"type": "rectangle", "link": "javascript:alert(1)"}}}))
	// an empty drawing (before anything is drawn) is fine
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "content.drawing", "title": "Empty", "lang": "en"}, nil, 201)
}
