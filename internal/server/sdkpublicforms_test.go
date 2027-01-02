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

// TestSDKPublicForms: a public form of an SDK plugin (the wish box of the
// example plugin) and its confirmation page, for guests. The wiki draws the
// form; the browser names only the page, the number of the block and the
// fields; the settings come from the page as the person may see it; the
// person sees only texts of the manifest; every attempt counts against the
// limits; the confirmation page changes something only with the button.
func TestSDKPublicForms(t *testing.T) {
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
		c.Server.BaseURL = "https://wiki.example.com"
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.plugins.sdk_public_form_hour": 100}}, nil, 200)
	type ref struct {
		ID int64 `json:"id"`
	}
	var open, closed ref
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open wishes"}}, &open, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed wishes"}}, &closed, 201)
	src := "::example.hello.greeting{to=\"Bo\"}\n\n::example.hello.wish{box=\"office\"}\n"
	var page, hidden ref
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Wishes",
		"body": map[string]any{"format": "markdown", "source": src}}, &page, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": closed.ID, "type": "core.html", "title": "Hidden wishes",
		"body": map[string]any{"format": "markdown", "source": src}}, &hidden, 201)

	guest := e.client()
	var shown struct {
		HTML string `json:"html"`
	}
	guest.must("GET", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, &shown, 200)
	for _, want := range []string{
		fmt.Sprintf(`data-public-form="example.hello/wish" data-element="%d" data-index="2"`, page.ID),
		`maxlength="200"`, `type="checkbox"`, `disabled="">Send wish</button>`, "Please write no names",
	} {
		if !strings.Contains(shown.HTML, want) {
			t.Fatalf("the form lacks %q: %s", want, shown.HTML)
		}
	}
	// the texts of a block (settings marked x-ewiki-show), as plain text;
	// a link only to https or a page of the wiki
	var noted ref
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Noted wishes",
		"body": map[string]any{"format": "markdown", "source": `::example.hello.wish{box="desk" note="We read every <b>wish</b>." rules="/app/help" public_label="Show it to all"}` + "\n"}}, &noted, 201)
	guest.must("GET", fmt.Sprintf("/api/v1/elements/%d", noted.ID), nil, &shown, 200)
	for _, want := range []string{`We read every &lt;b&gt;wish&lt;/b&gt;.`, `<a href="/app/help">Rules of the box</a>`, `>Show it to all</label>`} {
		if !strings.Contains(shown.HTML, want) {
			t.Fatalf("the block lacks %q: %s", want, shown.HTML)
		}
	}
	for _, bad := range []string{"javascript:alert(1)", "//evil.example.com/x", "http://example.com/rules"} {
		var p ref
		code := admin.do("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Bad link " + bad,
			"body": map[string]any{"format": "markdown", "source": `::example.hello.wish{box="desk" rules="` + bad + `"}` + "\n"}}, &p)
		if code == 201 {
			var got struct {
				HTML string `json:"html"`
			}
			guest.must("GET", fmt.Sprintf("/api/v1/elements/%d", p.ID), nil, &got, 200)
			if strings.Contains(got.HTML, bad) {
				t.Fatalf("a link %q is shown: %s", bad, got.HTML)
			}
		}
	}

	path := "/api/v1/plugins/forms/example.hello/wish"
	send := func(c *client, body map[string]any, want int) string {
		t.Helper()
		var out struct {
			Message string `json:"message"`
		}
		c.must("POST", path, body, &out, want)
		return out.Message
	}
	ok := map[string]any{"wish": "More plants", "public": true}
	if got := send(guest, map[string]any{"element": page.ID, "index": 2, "lang": "en", "fields": ok}, 200); got != "Thank you. Your wish has arrived." {
		t.Fatalf("the answer: %q", got)
	}
	if got := send(guest, map[string]any{"element": page.ID, "index": 2, "lang": "de", "fields": ok}, 200); got != "Danke. Ihr Wunsch ist angekommen." {
		t.Fatalf("the German answer: %q", got)
	}
	// the settings come from the page: the browser cannot name them
	send(guest, map[string]any{"element": page.ID, "index": 2, "fields": ok, "settings": map[string]any{"box": "other"}}, 400)
	// another block, a block that is not there, a page the guest may not see
	send(guest, map[string]any{"element": page.ID, "index": 1, "fields": ok}, 404)
	send(guest, map[string]any{"element": page.ID, "index": 3, "fields": ok}, 404)
	send(guest, map[string]any{"element": hidden.ID, "index": 2, "fields": ok}, 401)
	// fields that do not fit the form
	for name, fields := range map[string]map[string]any{
		"missing":       {"public": true},
		"unknown field": {"wish": "x", "name": "Eve"},
		"too long":      {"wish": strings.Repeat("x", 201)},
		"not text":      {"wish": 5},
		"control":       {"wish": "a\nb"},
	} {
		if code := guest.do("POST", path, map[string]any{"element": page.ID, "index": 2, "fields": fields}, nil); code != 400 {
			t.Errorf("%s: status %d", name, code)
		}
	}
	guest.must("POST", "/api/v1/plugins/forms/example.hello/nothing", map[string]any{"element": page.ID, "index": 2, "fields": ok}, nil, 404)

	// the wishes arrived in the box of the page, with links on the site
	var list struct {
		Wishes []struct {
			Box, Wish, Link, Page string
			Confirmed             bool
		} `json:"wishes"`
	}
	admin.must("GET", "/api/v1/x/example.hello/wishes", nil, &list, 200)
	// the plugin learns the page of the block (form_page), as the guest saw it
	if len(list.Wishes) != 2 || list.Wishes[0].Box != "office" || list.Wishes[0].Wish != "More plants" || list.Wishes[0].Page != "Wishes" ||
		!strings.HasPrefix(list.Wishes[0].Link, "https://wiki.example.com/app/confirm/example.hello/wish?token=") {
		t.Fatalf("the wishes: %+v", list.Wishes)
	}
	link, err := url.Parse(list.Wishes[0].Link)
	if err != nil {
		t.Fatal(err)
	}
	token := link.Query().Get("token")

	// the confirmation page: its texts, then the button
	confirm := "/api/v1/plugins/confirm/example.hello/wish"
	var texts struct{ Title, Text, Button string }
	guest.must("GET", confirm, nil, &texts, 200)
	if texts.Title != "Confirm a wish" || texts.Button != "Confirm" {
		t.Fatalf("the texts: %+v", texts)
	}
	guest.must("GET", "/api/v1/plugins/confirm/example.hello/nothing", nil, nil, 404)
	var res struct {
		Confirmed bool
		Message   string
	}
	guest.must("POST", confirm, map[string]any{"token": "short"}, nil, 400)
	guest.must("POST", confirm, map[string]any{"token": token}, &res, 200)
	if !res.Confirmed || res.Message != "The wish is confirmed." {
		t.Fatalf("confirming: %+v", res)
	}
	// a token is used once; the plugin's answer is never shown
	guest.must("POST", confirm, map[string]any{"token": token}, &res, 200)
	if res.Confirmed || res.Message != "This link is no longer valid." {
		t.Fatalf("confirming twice: %+v", res)
	}
	list.Wishes = nil // a fresh list: a link left out must not stay from before
	admin.must("GET", "/api/v1/x/example.hello/wishes", nil, &list, 200)
	if !list.Wishes[0].Confirmed || list.Wishes[0].Link != "" || list.Wishes[1].Confirmed {
		t.Fatalf("after confirming: %+v", list.Wishes)
	}

	// the limits: every attempt counts, per address and per form
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.plugins.sdk_public_forms_hour": 1}}, nil, 200)
	limited := false
	for range 3 {
		if guest.do("POST", path, map[string]any{"element": page.ID, "index": 2, "fields": ok}, nil) == 429 {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("the limit per form does not hold")
	}
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.plugins.sdk_public_form_hour": 1}}, nil, 200)
	limited = false
	for range 3 {
		if guest.do("POST", confirm, map[string]any{"token": token}, nil) == 429 {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("the limit per address does not hold for confirmations")
	}
}
