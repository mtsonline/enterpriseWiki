package server_test

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKRemoteViews: views of an SDK plugin, way 2. The page gets the
// address of a sandboxed frame instead of a tree; the frame opens without
// a session, once, with a strict CSP of its own (only its go-between by
// nonce, workers from blobs, no network, sandboxed); every tree the
// plugin's script draws is checked by the server like a tree of way 1,
// and may only name actions of the plugin or events of the script.
func TestSDKRemoteViews(t *testing.T) {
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
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "rita", "password": "Remote-Pw-123456", "display_name": "Rita"}, nil, 201)
	rita := e.client()
	rita.login("rita", "Remote-Pw-123456")
	guest := e.client()

	var v struct {
		Way          string                     `json:"way"`
		Frame        string                     `json:"frame"`
		StartSeconds int                        `json:"start_seconds"`
		Tree         json.RawMessage            `json:"tree"`
		Actions      map[string]json.RawMessage `json:"actions"`
	}
	rita.must("GET", "/api/v1/plugins/views/example.hello/counter?lang=de", nil, &v, 200)
	if v.Way != "remote" || !strings.HasPrefix(v.Frame, "/api/v1/plugins/frames/") || v.Tree != nil || v.StartSeconds != 2 {
		t.Fatalf("the view: %+v", v)
	}
	// all actions of the plugin the script may call (each still checked when called)
	if v.Actions["example.hello.greeting"] == nil || v.Actions["example.hello.greeting.name"] == nil {
		t.Fatalf("the actions: %v", v.Actions)
	}

	// the frame: no session needed (sandboxed, no cookies), its own CSP
	code, body, hdr := guest.fetch(t, v.Frame)
	if code != 200 || !strings.HasPrefix(hdr.Get("Content-Type"), "text/html") {
		t.Fatalf("the frame: %d %s", code, hdr.Get("Content-Type"))
	}
	csp := hdr.Get("Content-Security-Policy")
	m := regexp.MustCompile(`^default-src 'none'; script-src 'nonce-([A-Za-z0-9_-]{24})'; worker-src blob:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'; sandbox allow-scripts$`).FindStringSubmatch(csp)
	if m == nil {
		t.Fatalf("the frame's CSP: %q", csp)
	}
	page := string(body)
	if !strings.Contains(page, `<script nonce="`+m[1]+`">`) || strings.Count(page, "<script") != 4 || !strings.Contains(page, `"origin":"`+strings.TrimSuffix(e.app.Config.Get().Server.BaseURL, "/")+`"`) ||
		!strings.Contains(page, "Count up") || hdr.Get("Cache-Control") != "no-store" || hdr.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("the frame's page:\n%s", page)
	}
	// once: the same address does not open again; a changed one never
	if code, _, _ := guest.fetch(t, v.Frame); code != 404 {
		t.Fatalf("the frame opened twice: %d", code)
	}
	var again struct {
		Frame string `json:"frame"`
	}
	rita.must("GET", "/api/v1/plugins/views/example.hello/counter", nil, &again, 200)
	tampered := again.Frame[:len(again.Frame)-2] + map[bool]string{true: "aa", false: "bb"}[!strings.HasSuffix(again.Frame, "aa")]
	for _, p := range []string{tampered, "/api/v1/plugins/frames/short", "/api/v1/plugins/frames/" + strings.Repeat("a", 3000), "/api/v1/plugins/frames/" + strings.Repeat("A", 64)} {
		if code, _, _ := guest.fetch(t, p); code != 404 {
			t.Fatalf("%s: %d", p, code)
		}
	}
	if code, _, _ := guest.fetch(t, again.Frame); code != 200 {
		t.Fatalf("a new address: %d", code)
	}
	// the database keeps only the token's hash, never the token
	var late struct {
		Frame string `json:"frame"`
	}
	rita.must("GET", "/api/v1/plugins/views/example.hello/counter", nil, &late, 200)
	token := strings.TrimPrefix(late.Frame, "/api/v1/plugins/frames/")
	var plain, hashed int
	if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE token_hash = decode($1, 'hex')), count(*) FILTER (WHERE token_hash = sha256(decode($1, 'hex'))) FROM ui_frame_tokens`, token).Scan(&plain, &hashed); err != nil || plain != 0 || hashed != 1 {
		t.Fatalf("the stored token: plain %d, hashed %d, %v", plain, hashed, err)
	}
	// an address that expired does not open (60 seconds)
	if _, err := e.app.DB.Exec(t.Context(), `UPDATE ui_frame_tokens SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := guest.fetch(t, late.Frame); code != 404 {
		t.Fatalf("an expired address: %d", code)
	}

	// way 3: the same frame, shown, with a canvas of at most
	// core.plugins.sdk_canvas_px a side; way 2 has none
	if !strings.Contains(page, `"canvas":0`) {
		t.Fatalf("way 2 with a canvas:\n%s", page)
	}
	var d struct {
		Way   string `json:"way"`
		Frame string `json:"frame"`
	}
	rita.must("GET", "/api/v1/plugins/views/example.hello/drawing", nil, &d, 200)
	if d.Way != "canvas" || !strings.HasPrefix(d.Frame, "/api/v1/plugins/frames/") {
		t.Fatalf("the view with a canvas: %+v", d)
	}
	code, body, hdr = guest.fetch(t, d.Frame)
	if code != 200 || !strings.Contains(string(body), `"canvas":4096`) || !strings.Contains(string(body), "Add a bar") || !strings.HasPrefix(hdr.Get("Content-Security-Policy"), "default-src 'none'; script-src 'nonce-") {
		t.Fatalf("the frame with a canvas: %d %s", code, hdr.Get("Content-Security-Policy"))
	}
	rita.must("POST", "/api/v1/plugins/views/example.hello/drawing/check", map[string]any{"tree": map[string]any{"kind": "button", "label": "Add", "action": "ewiki.event:add"}}, nil, 200)

	// the trees of the script: checked like way 1
	check := "/api/v1/plugins/views/example.hello/counter/check"
	var r struct {
		Way     string                     `json:"way"`
		Tree    map[string]any             `json:"tree"`
		Actions map[string]json.RawMessage `json:"actions"`
	}
	tree := map[string]any{"kind": "stack", "children": []any{
		map[string]any{"kind": "text", "text": "Count: 1"},
		map[string]any{"kind": "button", "label": "Up", "action": "ewiki.event:up"},
		map[string]any{"kind": "button", "label": "Greet", "action": "example.hello.greeting"},
	}}
	rita.must("POST", check, map[string]any{"tree": tree}, &r, 200)
	if r.Way != "remote" || r.Tree["kind"] != "stack" || len(r.Actions) != 1 || r.Actions["example.hello.greeting"] == nil {
		t.Fatalf("the checked tree: %+v", r)
	}
	for name, bad := range map[string]any{
		"an action of another plugin": map[string]any{"kind": "button", "label": "x", "action": "example.notes.add"},
		"an event with a bad name":    map[string]any{"kind": "button", "label": "x", "action": "ewiki.event:Bad Name"},
		"a script link":               map[string]any{"kind": "link", "text": "x", "href": "javascript:alert(1)"},
		"an unknown kind":             map[string]any{"kind": "html", "html": "<b>x</b>"},
		"an unknown field":            map[string]any{"kind": "text", "text": "x", "onclick": "y"},
	} {
		if code := rita.do("POST", check, map[string]any{"tree": bad}, nil); code != 400 {
			t.Errorf("%s: %d", name, code)
		}
	}
	guest.must("POST", check, map[string]any{"tree": tree}, nil, 401)
	// only views of way 2, only views the person may see
	rita.must("POST", "/api/v1/plugins/views/example.hello/greetings/check", map[string]any{"tree": tree}, nil, 404)
	rita.must("POST", "/api/v1/plugins/views/example.hello/nothing/check", map[string]any{"tree": tree}, nil, 404)
}
