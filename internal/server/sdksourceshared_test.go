package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKSourceShared: a source kind with shared_connection_ok may be read
// through the connection of the wiki (the plugin's connection of the
// instance). Only who has core.plugins.connections.shared.use may put such
// a block on a page, also by restoring or copying; editing around it stays
// possible. Every reader sees the list then, guests too; the plugin learns
// no reader. Guests get a session cookie only for such a list, count
// against the limits per guest and for all guests, and have lists kept
// for them alone. Without a connection of the instance the block says so.
// The connections of the instance may be set up with
// core.plugins.connections.shared.manage.
func TestSDKSourceShared(t *testing.T) {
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
		if c.Limits == nil {
			c.Limits = map[string]int64{}
		}
		c.Limits["core.plugins.sdk_source_guest_day"] = 3
		c.Limits["core.plugins.sdk_source_guests_day"] = 4
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)

	// the block offers the question who uses which connection
	var macros []struct {
		Name   string `json:"name"`
		Params []struct {
			Name    string   `json:"name"`
			Options []string `json:"options"`
			Default string   `json:"default"`
		} `json:"params"`
	}
	admin.must("GET", "/api/v1/macros", nil, &macros, 200)
	asked := false
	for _, m := range macros {
		for _, p := range m.Params {
			asked = asked || (m.Name == "example.hello.greetings" && p.Name == "connection" && p.Default == "own" && strings.Join(p.Options, ",") == "own,wiki")
		}
	}
	if !asked {
		t.Fatalf("no question who uses which connection: %+v", macros)
	}

	var open, other cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Other"}}, &other, 201)
	var ed struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "ed", "password": "Editor-Pw-123456", "display_name": "Ed"}, &ed, 201)
	for _, c := range []int64{open.ID, other.ID} {
		admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c), map[string]any{"subject_type": "user", "subject_id": ed.ID, "preset": "editor"}, nil, 201)
	}
	editor := e.client()
	editor.login("ed", "Editor-Pw-123456")

	// a greeting the list shows
	var d, pub struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/drafts", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Alpha page", "body": htmlBody("<p>x</p>")}, &d, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/drafts/%d/publish", d.ID), map[string]any{"options": map[string]any{"example.hello.greet-readers": map[string]string{"text": "Hello"}}}, &pub, 200)
	waitFor(t, "the greeting at the plugin", func() bool {
		var g struct {
			Greetings int64 `json:"greetings"`
		}
		admin.must("GET", "/api/v1/x/example.hello/greeting", nil, &g, 200)
		return g.Greetings == 1
	})

	shared := `<div data-macro="example.hello.greetings" data-params='{"texts":"true","connection":"wiki"}'></div>`
	own := `<div data-macro="example.hello.greetings" data-params='{"texts":"true"}'></div>`
	page := func(src string) map[string]any {
		return map[string]any{"category_id": open.ID, "type": "core.html", "title": "Hub", "body": htmlBody(src)}
	}
	// the editor may not put a block with the connection of the wiki on a page
	if code := editor.do("POST", "/api/v1/elements", page("<p>a</p>"+shared), nil); code != 403 {
		t.Fatalf("an editor without the permission: %d", code)
	}
	// nor a block of a plugin that is not there now (it may come back)
	gone := `<div data-macro="example.gone.list" data-params='{"connection":"wiki"}'></div>`
	if code := editor.do("POST", "/api/v1/elements", page("<p>a</p>"+gone), nil); code != 403 {
		t.Fatalf("an editor with a block of a plugin that is gone: %d", code)
	}
	var mine elem
	editor.must("POST", "/api/v1/elements", page("<p>a</p>"+own), &mine, 201)
	if code := editor.do("PUT", fmt.Sprintf("/api/v1/elements/%d", mine.ID), map[string]any{"title": "Hub", "body": htmlBody("<p>a</p>" + shared)}, nil); code != 403 {
		t.Fatalf("an editor switches a block to the connection of the wiki: %d", code)
	}
	// the administration may; the editor may edit around it, not add one
	var hub elem
	admin.must("POST", "/api/v1/elements", page("<p>a</p>"+shared), &hub, 201)
	editor.must("PUT", fmt.Sprintf("/api/v1/elements/%d", hub.ID), map[string]any{"title": "Hub", "body": htmlBody("<p>b</p>" + shared)}, nil, 200)
	if code := editor.do("PUT", fmt.Sprintf("/api/v1/elements/%d", hub.ID), map[string]any{"title": "Hub", "body": htmlBody("<p>b</p>" + shared + shared)}, nil); code != 403 {
		t.Fatalf("an editor adds a second such block: %d", code)
	}
	changed := strings.Replace(shared, `"texts":"true"`, `"texts":"false"`, 1)
	if code := editor.do("PUT", fmt.Sprintf("/api/v1/elements/%d", hub.ID), map[string]any{"title": "Hub", "body": htmlBody("<p>b</p>" + changed)}, nil); code != 403 {
		t.Fatalf("an editor changes the settings of such a block: %d", code)
	}
	// restoring and copying put it on a page again: the same rule
	editor.must("PUT", fmt.Sprintf("/api/v1/elements/%d", hub.ID), map[string]any{"title": "Hub", "body": htmlBody("<p>c</p>")}, nil, 200)
	if code := editor.do("POST", fmt.Sprintf("/api/v1/elements/%d/restore", hub.ID), map[string]any{"lang": "en", "rev": 1}, nil); code != 403 {
		t.Fatalf("an editor restores such a block: %d", code)
	}
	admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/restore", hub.ID), map[string]any{"lang": "en", "rev": 1}, nil, 200)
	if code := editor.do("POST", fmt.Sprintf("/api/v1/elements/%d/duplicate", hub.ID), map[string]any{"category_id": other.ID}, nil); code != 403 {
		t.Fatalf("an editor copies such a block: %d", code)
	}
	// comments are small pages: the same rule for a block in a comment
	// (decision of the project owner of 17.12.2026)
	comments := fmt.Sprintf("/api/v1/x/core.comments/elements/%d/comments", hub.ID)
	if code := editor.do("POST", comments, map[string]any{"body": "see\n\n" + shared}, nil); code != 403 {
		t.Fatalf("an editor puts such a block into a comment: %d", code)
	}
	var note struct {
		ID int64 `json:"id"`
	}
	editor.must("POST", comments, map[string]any{"body": "see\n\n" + own}, &note, 201)
	if code := editor.do("PUT", fmt.Sprintf("/api/v1/x/core.comments/comments/%d", note.ID), map[string]any{"body": "see\n\n" + shared}, nil); code != 403 {
		t.Fatalf("an editor switches a block of a comment to the connection of the wiki: %d", code)
	}
	// with the permission, the editor may
	var role struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "wiki connections", "permissions": []string{"core.plugins.connections.shared.use"}}, &role, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", ed.ID), map[string]any{"roles": []int64{role.ID}}, nil, 200)
	editor.must("POST", fmt.Sprintf("/api/v1/elements/%d/duplicate", hub.ID), map[string]any{"category_id": other.ID}, nil, 201)

	block := func(c *client) (string, *http.Response) {
		t.Helper()
		req, _ := http.NewRequest("GET", fmt.Sprintf("%s/api/v1/elements/%d/macro/1?lang=en", e.srv.URL, hub.ID), nil)
		req.Header.Set("X-Requested-With", "ewiki")
		res, err := c.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		var frag struct {
			HTML string `json:"html"`
		}
		if res.StatusCode != 200 || json.Unmarshal(b, &frag) != nil {
			t.Fatalf("the block: %d %s", res.StatusCode, b)
		}
		return frag.HTML, res
	}
	guest := e.client()
	// no connection of the instance yet: an honest note, no cookie
	got, res := block(guest)
	if !strings.Contains(got, "connection of the wiki is not set up") || res.Header.Get("Set-Cookie") != "" {
		t.Fatalf("without a connection of the wiki: %s %v", got, res.Header)
	}

	// set up with the permission of its own (not an administrator)
	manager := csUser(t, e, admin, "connmanager", "core.plugins.connections.shared.manage")
	nobody := csUser(t, e, admin, "connnobody", "core.audit.view")
	nobody.must("GET", "/api/v1/admin/plugins/sdk/example.hello/connections", nil, nil, 403)
	nobody.must("GET", "/api/v1/admin/connections", nil, nil, 403)
	var withWiki struct {
		Plugins []string `json:"plugins"`
	}
	manager.must("GET", "/api/v1/admin/connections", nil, &withWiki, 200)
	if strings.Join(withWiki.Plugins, ",") != "example.hello" {
		t.Fatalf("the plugins with connections of the wiki: %v", withWiki.Plugins)
	}
	manager.must("GET", "/api/v1/admin/plugins/sdk/example.hello/connections", nil, nil, 200)
	manager.must("PUT", "/api/v1/admin/plugins/sdk/example.hello/connections/wiki-key/key", map[string]string{"key": "example-key-of-the-wiki"}, nil, 204)
	manager.must("PUT", "/api/v1/admin/plugins/sdk/example.hello/connections/wiki-key/client", map[string]string{"client_id": "x"}, nil, 403)

	// a guest sees the list, the plugin no reader; a cookie for the session
	got, res = block(guest)
	if !strings.Contains(got, "Greeting 1: Hello") || !strings.Contains(got, "Asked for the wiki.") || !strings.Contains(got, ">Alpha page</a>") {
		t.Fatalf("the guest: %s", got)
	}
	cookie := res.Header.Get("Set-Cookie")
	if !strings.HasPrefix(cookie, "ewiki_guest=") || !strings.Contains(cookie, "HttpOnly") || !strings.Contains(cookie, "SameSite=Lax") {
		t.Fatalf("the guest's session cookie: %q", cookie)
	}
	// a signed-in reader through the wiki's connection: no reader either
	if got, _ := block(editor); !strings.Contains(got, "Asked for the wiki.") {
		t.Fatalf("a person through the connection of the wiki: %s", got)
	}
	// the guest's limit: 3 a day
	block(guest)
	block(guest)
	if got, _ := block(guest); !strings.Contains(got, "not available to guests right now") {
		t.Fatalf("over the limit of a guest: %s", got)
	}
	// all guests: 4 a day (4 counted so far, the refused one too)
	other2 := e.client()
	if got, _ := block(other2); !strings.Contains(got, "not available to guests right now") {
		t.Fatalf("over the limit of all guests: %s", got)
	}
	var day int
	if err := e.app.DB.QueryRow(ctx, `SELECT calls FROM sdk_source_guest_calls WHERE guest = '*' AND day = current_date`).Scan(&day); err != nil || day != 5 {
		t.Fatalf("the count of all guests: %d %v", day, err)
	}

	// kept for each guest alone, not counted again
	if _, err := e.app.DB.Exec(ctx, `DELETE FROM sdk_source_guest_calls`); err != nil {
		t.Fatal(err)
	}
	admin.must("PUT", "/api/v1/admin/plugins/sdk/example.hello/source-keep", map[string]any{"on": true, "seconds": 3600}, nil, 200)
	third := e.client()
	block(third)
	block(third)
	var guests, persons int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FILTER (WHERE visitor LIKE 'g:%' AND user_id IS NULL), count(*) FILTER (WHERE user_id IS NOT NULL)
		FROM sdk_source_kept`).Scan(&guests, &persons); err != nil || guests != 1 || persons != 0 {
		t.Fatalf("kept: %d for guests, %d for persons, %v", guests, persons, err)
	}
	var mineCalls int
	if err := e.app.DB.QueryRow(ctx, `SELECT calls FROM sdk_source_guest_calls WHERE guest <> '*'`).Scan(&mineCalls); err != nil || mineCalls != 1 {
		t.Fatalf("a kept list counts again: %d %v", mineCalls, err)
	}
	var life int
	if err := e.app.DB.QueryRow(ctx, `SELECT extract(epoch FROM expires_at - stored_at)::int FROM sdk_source_kept`).Scan(&life); err != nil || life > 3600 {
		t.Fatalf("a guest's list lives too long: %d %v", life, err)
	}

	// without the connection of the wiki a guest sees the note to sign in
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", hub.ID), map[string]any{"title": "Hub", "body": htmlBody("<p>a</p>" + own)}, nil, 200)
	if got, res := block(e.client()); !strings.Contains(got, "Sign in to see this list.") || res.Header.Get("Set-Cookie") != "" {
		t.Fatalf("a list with each reader's connection, for a guest: %s", got)
	}
}
