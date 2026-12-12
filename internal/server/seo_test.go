package server_test

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSearchEngineFiles checks robots.txt and the sitemap (plugin
// site.seo): everything closed while guests see nothing; then only what
// guests may read, with the same readable paths as the pages show, never
// hidden, deleted, archived or closed pages; own closed paths cannot
// smuggle in rules.
func TestSearchEngineFiles(t *testing.T) {
	const base = "https://wiki.example.com"
	e := setupWith(t, func(c *config.Config) { c.Server.BaseURL = base })
	admin := e.client()
	admin.login("admin", adminPW)
	get := func(path string) (int, string) {
		t.Helper()
		res, err := http.Get(e.srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	// a change of the settings builds the kept files anew (no waiting)
	settings := func(m map[string]any) {
		t.Helper()
		admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"site.seo": m}}, nil, 200)
	}
	type status struct {
		Guests  bool   `json:"guests"`
		Robots  string `json:"robots"`
		Sitemap bool   `json:"sitemap"`
		Entries int    `json:"sitemap_entries"`
	}
	var st status
	admin.must("GET", "/api/v1/x/site.seo/status", nil, &st, 200)
	if st.Guests {
		// a fresh wiki gives guests nothing (a test that changes that
		// default has to change this one)
		t.Fatalf("fresh wiki open for guests: %+v", st)
	}
	if code, body := get("/robots.txt"); code != 200 || body != "User-agent: *\nDisallow: /\n" {
		t.Fatalf("robots.txt without guests: %d %q", code, body)
	}
	if code, _ := get("/sitemap.xml"); code != 404 {
		t.Fatalf("sitemap without guests: %d", code)
	}
	// members only: no status
	member := e.client()
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "seo-member", "password": "Passw0rd!Passw0rd", "display_name": "Member", "email": "seo-member@example.com"}, nil, 201)
	member.login("seo-member", "Passw0rd!Passw0rd")
	member.must("GET", "/api/v1/x/site.seo/status", nil, nil, 403)

	var public, staff, old, sub cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Public", "de": "Öffentlich"}}, &public, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", public.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"parent_id": public.ID, "titles": map[string]string{"en": "Old"}}, &old, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"parent_id": old.ID, "titles": map[string]string{"en": "Below old"}}, &sub, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Staff"}}, &staff, 201)
	page := func(c int64, title string) elem {
		var el elem
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c, "type": "core.html", "lang": "en", "title": title, "body": htmlBody("<p>x</p>")}, &el, 201)
		return el
	}
	hello := page(public.ID, "Hello world")
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", hello.ID), map[string]any{"lang": "de", "title": "Hallo Welt", "body": htmlBody("<p>x</p>")}, nil, 200)
	hidden := page(public.ID, "Hidden page")
	admin.must("PATCH", fmt.Sprintf("/api/v1/elements/%d", hidden.ID), map[string]any{"hidden": true}, nil, 200)
	deleted := page(public.ID, "Deleted page")
	admin.must("DELETE", fmt.Sprintf("/api/v1/elements/%d", deleted.ID), nil, nil, 204)
	archived := page(sub.ID, "Archived page")
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/archive", old.ID), map[string]any{"archived": true}, nil, 200)
	closed := page(staff.ID, "Staff page")
	var team cat
	admin.must("POST", "/api/v1/categories", map[string]any{"parent_id": public.ID, "titles": map[string]string{"en": "Team", "de": "Mannschaft"}}, &team, 201)
	members := page(team.ID, "Members")
	short := page(team.ID, "Contact")
	admin.must("PATCH", fmt.Sprintf("/api/v1/elements/%d", short.ID), map[string]any{"short_url": "contact", "short_only": true}, nil, 200)

	var v struct {
		URLs map[string]string `json:"urls"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", hello.ID), nil, &v, 200)
	if v.URLs["en"] == "" || v.URLs["de"] == "" || v.URLs["en"] == v.URLs["de"] {
		t.Fatalf("paths of the page: %+v", v.URLs)
	}
	var pv struct {
		Category struct {
			URLs map[string]string `json:"urls"`
		} `json:"category"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/categories/%d", public.ID), nil, &pv, 200)

	settings(map[string]any{"robots_disallow": "/drafts/\n/a b\nAllow: /\n/x\rSitemap: https://evil.example.com/s.xml\n/*?print=1$"})
	code, robots := get("/robots.txt")
	if code != 200 || !strings.Contains(robots, "Disallow: /app/\n") || !strings.Contains(robots, "Disallow: /login$\n") ||
		!strings.Contains(robots, "Disallow: /drafts/\n") || !strings.Contains(robots, "Disallow: /*?print=1$\n") ||
		!strings.HasSuffix(robots, "\nSitemap: "+base+"/sitemap.xml\n") {
		t.Fatalf("robots.txt: %d %q", code, robots)
	}
	if strings.Contains(robots, "Allow: /\n") || strings.Contains(robots, "evil") || strings.Contains(robots, "/a b") || strings.Contains(robots, "Disallow: /\n") {
		t.Fatalf("robots.txt took a smuggled rule: %q", robots)
	}
	code, sitemap := get("/sitemap.xml")
	if code != 200 || !strings.HasPrefix(sitemap, "<?xml") {
		t.Fatalf("sitemap: %d %q", code, sitemap)
	}
	for _, want := range []string{
		"<loc>" + base + v.URLs["en"] + "</loc>", "<loc>" + base + v.URLs["de"] + "</loc>",
		`hreflang="de" href="` + base + v.URLs["de"] + `"`, `hreflang="en" href="` + base + v.URLs["en"] + `"`,
		"<loc>" + base + pv.Category.URLs["en"] + "</loc>", "<loc>" + base + pv.Category.URLs["de"] + "</loc>",
	} {
		if !strings.Contains(sitemap, want) {
			t.Fatalf("sitemap misses %s:\n%s", want, sitemap)
		}
	}
	// the paths read at once (Content.PathsMany) are those of each page
	for _, el := range []elem{members, short} {
		var x struct {
			URLs map[string]string `json:"urls"`
		}
		admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", el.ID), nil, &x, 200)
		if x.URLs["en"] == "" || !strings.Contains(sitemap, "<loc>"+base+x.URLs["en"]+"</loc>") {
			t.Fatalf("sitemap misses %v (element %d):\n%s", x.URLs, el.ID, sitemap)
		}
	}
	if !strings.Contains(sitemap, "<loc>"+base+"/contact</loc>") {
		t.Fatalf("sitemap misses the short URL:\n%s", sitemap)
	}
	for _, el := range []elem{hidden, archived, closed} { // the deleted page: by its words below
		var x struct {
			URLs map[string]string `json:"urls"`
		}
		admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", el.ID), nil, &x, 200)
		for _, p := range x.URLs {
			if strings.Contains(sitemap, "<loc>"+base+p+"</loc>") {
				t.Fatalf("sitemap lists %s (element %d):\n%s", p, el.ID, sitemap)
			}
		}
	}
	// French is configured, but no page has it: no alternate claims it
	if strings.Contains(sitemap, `hreflang="fr"`) {
		t.Fatalf("sitemap claims a language the pages lack:\n%s", sitemap)
	}
	for _, word := range []string{"staff", "old", "hidden", "deleted", "archived"} {
		if strings.Contains(strings.ToLower(sitemap), word) {
			t.Fatalf("sitemap names %q:\n%s", word, sitemap)
		}
	}
	admin.must("GET", "/api/v1/x/site.seo/status", nil, &st, 200)
	if !st.Guests || !st.Sitemap || st.Entries != 5 || strings.Count(sitemap, "<url>") != 8 || st.Robots != robots {
		t.Fatalf("status: %+v", st)
	}

	// switched off: robots.txt names no sitemap, the sitemap is gone
	settings(map[string]any{"sitemap_off": true})
	if _, robots := get("/robots.txt"); strings.Contains(robots, "Sitemap:") {
		t.Fatalf("robots.txt with the sitemap off: %q", robots)
	}
	if code, _ := get("/sitemap.xml"); code != 404 {
		t.Fatalf("sitemap switched off: %d", code)
	}
	// the plugin switched off: both files are gone
	admin.must("POST", "/api/v1/admin/plugins/site.seo/disable", nil, nil, 204)
	if code, _ := get("/robots.txt"); code != 404 {
		t.Fatalf("robots.txt with the plugin off: %d", code)
	}
}
