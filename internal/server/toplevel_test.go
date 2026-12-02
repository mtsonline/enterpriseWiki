package server_test

import (
	"fmt"
	"strings"
	"testing"
)

// TestTopLevelNamespace: the category Website is the root "/" (decision of
// the project owner, 02.12.2026). Its pages and the top-level categories
// are /<name>, without /wiki/. The top level is one namespace with the
// short URLs and the addresses of the application itself: a name that is
// taken – also a former one – gets a free variant (-2) for a page or
// category, and is refused with a free proposal for a short URL.
func TestTopLevelNamespace(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	url := func(kind string, id int64) string {
		t.Helper()
		var v struct {
			URL      string `json:"url"`
			Category struct {
				URL string `json:"url"`
			} `json:"category"`
		}
		admin.must("GET", fmt.Sprintf("/api/v1/%s/%d", kind, id), nil, &v, 200)
		if kind == "categories" {
			return v.Category.URL
		}
		return v.URL
	}
	type resolved struct {
		Type string `json:"type"`
		ID   int64  `json:"id"`
		Path string `json:"path"`
	}
	resolve := func(p string) (resolved, int) {
		var r resolved
		code := admin.do("GET", "/api/v1/resolve?path="+p, nil, &r)
		return r, code
	}
	page := func(cat int64, title string) int64 {
		t.Helper()
		var el elem
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": cat, "type": "core.html", "title": title, "body": htmlBody("<p>x</p>")}, &el, 201)
		return el.ID
	}

	// the root and its pages
	var root struct {
		Category struct {
			URL string `json:"url"`
		} `json:"category"`
	}
	admin.must("GET", "/api/v1/categories/0", nil, &root, 200)
	if root.Category.URL != "/" {
		t.Fatalf("the category Website: %q, want /", root.Category.URL)
	}
	imprint := page(0, "Imprint")
	if u := url("elements", imprint); u != "/imprint" {
		t.Fatalf("a page of the Website: %q", u)
	}
	if r, code := resolve("imprint"); code != 200 || r.ID != imprint || r.Type != "element" {
		t.Fatalf("resolve /imprint: %d %+v", code, r)
	}
	// a top-level category with the same name gets a free variant, and so
	// does a page further down never collide (another namespace)
	var dup, team cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Imprint"}}, &dup, 201)
	if u := url("categories", dup.ID); u != "/imprint-2" {
		t.Fatalf("a top-level category with the name of a page of the Website: %q", u)
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Team"}}, &team, 201)
	if u := url("elements", page(team.ID, "Imprint")); u != "/team/imprint" {
		t.Fatalf("a page further down: %q", u)
	}
	// names the application uses itself are never taken
	if u := url("elements", page(0, "Admin")); u != "/admin-2" {
		t.Fatalf("a page named like an address of the application: %q", u)
	}
	var app cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "App"}}, &app, 201)
	if u := url("categories", app.ID); u != "/app-2" {
		t.Fatalf("a category named like an address of the application: %q", u)
	}
	if _, code := resolve("app"); code != 404 {
		t.Fatalf("an address of the application resolved as content: %d", code)
	}
	// the pages of the interface lie under /app: their names are free for content
	var dash cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Dashboard"}}, &dash, 201)
	if u := url("categories", dash.ID); u != "/dashboard" {
		t.Fatalf("a category named like a page of the interface: %q", u)
	}

	// short URLs: the same namespace, refused with a free proposal
	other := page(team.ID, "Contact")
	for _, short := range []string{"imprint", "imprint/more", "team"} {
		var out map[string]any
		code := admin.do("PATCH", fmt.Sprintf("/api/v1/elements/%d", other), map[string]any{"short_url": short}, &out)
		if code != 409 {
			t.Fatalf("short URL %q over a name of the top level: %d", short, code)
		}
	}
	_, res := admin.rawJSON("PATCH", fmt.Sprintf("/api/v1/elements/%d", other), map[string]any{"short_url": "imprint"})
	errObj, _ := res["error"].(map[string]any)
	if msg, _ := errObj["message"].(string); !strings.Contains(msg, "/imprint-3") {
		t.Fatalf("the refusal does not propose a free address: %q", msg)
	}
	// … and the other way round: a page of the Website named like a short URL
	admin.must("PATCH", fmt.Sprintf("/api/v1/elements/%d", other), map[string]any{"short_url": "kontakt/hr"}, nil, 200)
	if u := url("elements", page(0, "Kontakt")); u != "/kontakt-2" {
		t.Fatalf("a page of the Website named like the first segment of a short URL: %q", u)
	}
	// a former name keeps its address (redirect) and stays taken
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", imprint), map[string]any{"lang": "en", "title": "Legal notice", "body": htmlBody("<p>x</p>"), "base_rev": 1}, nil, 200)
	if r, _ := resolve("imprint"); r.ID != imprint || r.Path != "/legal-notice" {
		t.Fatalf("former name of a page of the Website: %+v", r)
	}
	if code := admin.do("PATCH", fmt.Sprintf("/api/v1/elements/%d", other), map[string]any{"short_url": "imprint"}, nil); code != 409 {
		t.Fatalf("a short URL takes a former name of the top level: %d", code)
	}
}
