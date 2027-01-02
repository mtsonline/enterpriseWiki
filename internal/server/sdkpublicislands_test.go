package server_test

import (
	"context"
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKPublicIslands: the view of a live block for everyone (ui:
// public). A guest sees it on a page the guest may see, and only such a
// view; its tree names only public actions; the token of the page's
// address reaches the plugin only for a public view, checked; guests are
// counted per address.
func TestSDKPublicIslands(t *testing.T) {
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
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: []string{"ui.slot:macro.island"}}}
		c.Server.BaseURL = "https://wiki.example.com"
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.plugins.sdk_public_form_hour": 100}}, nil, 200)
	type ref struct {
		ID int64 `json:"id"`
	}
	var open, closed, page, hidden ref
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open state"}}, &open, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed state"}}, &closed, 201)
	src := "::example.hello.wish{box=\"office\"}\n\n::example.hello.wish-state\n\n::example.hello.live-greeting{to=\"Ann\"}\n"
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "State",
		"body": map[string]any{"format": "markdown", "source": src}}, &page, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": closed.ID, "type": "core.html", "title": "Hidden state",
		"body": map[string]any{"format": "markdown", "source": src}}, &hidden, 201)

	guest := e.client()
	var shown struct {
		HTML string `json:"html"`
	}
	guest.must("GET", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, &shown, 200)
	// the wrapper says which view is for everyone
	for want, public := range map[string]bool{
		fmt.Sprintf(`<div class="ew-island" data-island="example.hello/wish-state" data-element="%d" data-public="1">`, page.ID): true,
		fmt.Sprintf(`<div class="ew-island" data-island="example.hello/greeting-island" data-element="%d">`, page.ID):            false,
	} {
		if !strings.Contains(shown.HTML, want) {
			t.Fatalf("the page lacks %q (public %v): %s", want, public, shown.HTML)
		}
	}

	type view struct {
		Tree struct {
			Children []struct {
				Kind   string            `json:"kind"`
				Text   map[string]string `json:"text"`
				Action string            `json:"action"`
				Params map[string]string `json:"params"`
			} `json:"children"`
		} `json:"tree"`
		Actions map[string]struct {
			Method string `json:"method"`
			Path   string `json:"path"`
		} `json:"actions"`
	}
	get := func(c *client, name, params string, want int) view {
		t.Helper()
		var v view
		c.must("GET", "/api/v1/plugins/views/example.hello/"+name+"?lang=en&params="+url.QueryEscape(params), nil, &v, want)
		return v
	}
	at := func(index int) string { return fmt.Sprintf(`{"element": %d, "index": %d}`, page.ID, index) }
	// a guest sees the public view, not another one
	if v := get(guest, "wish-state", at(2), 200); len(v.Tree.Children) != 1 || v.Tree.Children[0].Text["en"] != "0 wishes wait for a confirmation." {
		t.Fatalf("the public view for a guest: %+v", v)
	}
	get(guest, "greeting-island", at(3), 401)
	// a page the guest may not see, another block of the page
	get(guest, "wish-state", fmt.Sprintf(`{"element": %d, "index": 2}`, hidden.ID), 401)
	get(guest, "wish-state", at(3), 404)

	// a wish with its token, as the link of an e-mail would carry it
	guest.must("POST", "/api/v1/plugins/forms/example.hello/wish", map[string]any{"element": page.ID, "index": 1, "lang": "en", "fields": map[string]any{"wish": "More plants"}}, nil, 200)
	var list struct {
		Wishes []struct {
			Link string `json:"link"`
		} `json:"wishes"`
	}
	admin.must("GET", "/api/v1/x/example.hello/wishes", nil, &list, 200)
	if len(list.Wishes) != 1 {
		t.Fatalf("the wishes: %+v", list)
	}
	u, err := url.Parse(list.Wishes[0].Link)
	if err != nil {
		t.Fatal(err)
	}
	token := u.Query().Get("token")
	with := func(tok string) string {
		return fmt.Sprintf(`{"element": %d, "index": 2, "token": %q}`, page.ID, tok)
	}
	v := get(guest, "wish-state", with(token), 200)
	if len(v.Tree.Children) != 3 || v.Tree.Children[1].Text["en"] != "Your wish: More plants" ||
		v.Tree.Children[2].Action != "example.hello.wish.confirm" || v.Tree.Children[2].Params["token"] != token {
		t.Fatalf("the public view with the token: %+v", v.Tree)
	}
	// only public actions, with how to call them
	if a, ok := v.Actions["example.hello.wish.confirm"]; len(v.Actions) != 1 || !ok || a.Method != "POST" || a.Path != "wish-confirmations" {
		t.Fatalf("the actions of the public view: %+v", v.Actions)
	}
	if v := get(guest, "wish-state", with(strings.Repeat("a", 16)), 200); v.Tree.Children[1].Kind != "notice" {
		t.Fatalf("an unknown token: %+v", v.Tree)
	}
	// a public view that names an action that is not public is refused
	// (the wiki answers busy: asked directly, to keep the log of the test
	// free of a server error)
	if _, err := e.app.PluginView(context.Background(), "example.hello", "wish-state", "en", with("test-private-action")); err == nil || !strings.Contains(err.Error(), `"example.hello.greeting" is not an action of the plugin`) {
		t.Fatalf("a public view with an action that is not public: %v", err)
	}
	// a token that is no token, a token for a view that is not public
	get(guest, "wish-state", with("short"), 400)
	get(guest, "wish-state", with("a b c d e f g h i j"), 400)
	get(guest, "wish-state", fmt.Sprintf(`{"element": %d, "index": 2, "token": 5}`, page.ID), 400)
	get(admin, "greeting-island", fmt.Sprintf(`{"element": %d, "index": 3, "token": %q}`, page.ID, token), 400)
	// the button: a guest calls the public action with the token
	guest.must("POST", "/api/v1/x/example.hello/wish-confirmations", map[string]string{"token": token}, nil, 204)
	if v := get(guest, "wish-state", with(token), 200); v.Tree.Children[0].Text["en"] != "0 wishes wait for a confirmation." || v.Tree.Children[1].Text["en"] != "Your wish is confirmed." {
		t.Fatalf("after the confirmation: %+v", v.Tree)
	}
	// signed in, the same view with the same actions
	if v := get(admin, "wish-state", with(token), 200); len(v.Actions) != 0 || v.Tree.Children[1].Kind != "notice" {
		t.Fatalf("the public view signed in: %+v", v)
	}

	// guests are counted per address
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.plugins.sdk_public_view_hour": 1}}, nil, 200)
	limited := false
	for range 3 {
		if guest.do("GET", "/api/v1/plugins/views/example.hello/wish-state?lang=en&params="+url.QueryEscape(at(2)), nil, nil) == 429 {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("the limit per address does not hold for public views")
	}

}
