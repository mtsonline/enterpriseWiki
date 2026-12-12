package server_test

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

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
		Guests  bool     `json:"guests"`
		Robots  string   `json:"robots"`
		Sitemap bool     `json:"sitemap"`
		Entries int      `json:"sitemap_entries"`
		Ignored []string `json:"ignored"`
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
	if !st.Guests || !st.Sitemap || st.Entries != 5 || strings.Count(sitemap, "<url>") != 8 || st.Robots != robots ||
		strings.Join(st.Ignored, "|") != "/a b|Allow: /|/x Sitemap: https://evil.example.com/s.xml" {
		t.Fatalf("status: %+v", st)
	}
	for _, bad := range []string{"?part=0", "?part=-1", "?part=x", "?part=2", "?part=99999999999"} {
		if code, _ := get("/sitemap.xml" + bad); code != 404 {
			t.Fatalf("sitemap%s: %d", bad, code)
		}
	}
	if code, one := get("/sitemap.xml?part=1"); code != 200 || one != sitemap {
		t.Fatalf("part 1 of a sitemap of one part: %d", code)
	}

	// a large sitemap: parts with an index (the size of a part made
	// small for the test)
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"site.seo.sitemap_max": 100, "site.seo.sitemap_part": 50}}, nil, 200)
	for i := range 60 {
		page(team.ID, fmt.Sprintf("Note %02d", i))
	}
	settings(map[string]any{"robots_disallow": "/drafts/"}) // builds the files anew
	code, index := get("/sitemap.xml")
	if code != 200 || !strings.Contains(index, "<sitemapindex ") || strings.Count(index, "<sitemap>") != 5 ||
		!strings.Contains(index, "<loc>"+base+"/sitemap.xml?part=5</loc>") {
		t.Fatalf("sitemap index (65 entries, 16 per part: 50 addresses for 3 languages): %d\n%s", code, index)
	}
	urls := 0
	for part := 1; part <= 5; part++ {
		code, body := get(fmt.Sprintf("/sitemap.xml?part=%d", part))
		if code != 200 || !strings.Contains(body, "<urlset ") {
			t.Fatalf("part %d: %d", part, code)
		}
		urls += strings.Count(body, "<url>")
	}
	if urls != 8+60 {
		t.Fatalf("addresses in all parts: %d", urls)
	}
	if code, _ := get("/sitemap.xml?part=6"); code != 404 {
		t.Fatalf("part after the last: %d", code)
	}

	// the API: open by default; closed by the plugin or by the general
	// settings (then the plugin cannot open it)
	if strings.Contains(robots, "/api/") {
		t.Fatalf("robots.txt closes the API by default: %q", robots)
	}
	settings(map[string]any{"api_closed": true})
	if _, robots := get("/robots.txt"); !strings.Contains(robots, "Disallow: /api/\n") {
		t.Fatalf("robots.txt with the API closed by the plugin: %q", robots)
	}
	settings(map[string]any{"api_closed": false})
	var cfg struct {
		Config struct {
			UI map[string]any `json:"ui"`
		} `json:"config"`
	}
	admin.must("GET", "/api/v1/admin/settings", nil, &cfg, 200)
	cfg.Config.UI["crawler_api_closed"] = true
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"ui": cfg.Config.UI}, nil, 200)
	var api struct {
		Closed bool `json:"api_closed"`
		ByCore bool `json:"api_closed_core"`
	}
	admin.must("GET", "/api/v1/x/site.seo/status", nil, &api, 200)
	if _, robots := get("/robots.txt"); !strings.Contains(robots, "Disallow: /api/\n") || !api.Closed || !api.ByCore {
		t.Fatalf("robots.txt with the API closed by the general settings: %q %+v", robots, api)
	}
	cfg.Config.UI["crawler_api_closed"] = false
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"ui": cfg.Config.UI}, nil, 200)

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

// TestSearchEnginePageSettings checks the settings of single pages and
// categories (plugin site.seo): stored with the page, used in the head
// of the page for guests (own title and description, no indexing, the
// addresses in other languages), left out of the sitemap; only editors
// read and change them, and only clean text is taken.
func TestSearchEnginePageSettings(t *testing.T) {
	const base = "https://wiki.example.com"
	e := setupWith(t, func(c *config.Config) {
		c.Server.BaseURL = base
		c.Cache.Enabled = true // a change must renew the pages kept for guests
	})
	admin := e.client()
	admin.login("admin", adminPW)
	var pub cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Public", "de": "Öffentlich"}}, &pub, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", pub.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	var page elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": pub.ID, "type": "core.html", "lang": "en", "title": "Opening hours", "body": htmlBody("<p>Monday to Friday.</p>")}, &page, 201)
	save := func(lang, title string, seo any) int {
		return admin.do("PUT", fmt.Sprintf("/api/v1/elements/%d", page.ID), map[string]any{"lang": lang, "title": title, "body": htmlBody("<p>Monday to Friday.</p>"),
			"fields": map[string]any{"site.seo": seo}}, nil)
	}
	if code := save("de", "Öffnungszeiten", map[string]any{"titles": map[string]string{"de": "Wann wir offen haben"}}); code != 200 {
		t.Fatalf("save with settings: %d", code)
	}
	var urls struct {
		URLs map[string]string `json:"urls"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", page.ID), nil, &urls, 200)
	meta := fmt.Sprintf("/api/v1/x/site.seo/elements/%d/meta", page.ID)
	type metaOut struct {
		NoIndex      bool              `json:"noindex"`
		Titles       map[string]string `json:"titles"`
		Descriptions map[string]string `json:"descriptions"`
	}
	var m metaOut
	admin.must("GET", meta, nil, &m, 200)
	if m.Titles["de"] != "Wann wir offen haben" || m.NoIndex {
		t.Fatalf("settings: %+v", m)
	}
	// only clean text in configured languages
	for name, bad := range map[string]any{
		"long title":     map[string]any{"titles": map[string]string{"en": strings.Repeat("x", 121)}},
		"line break":     map[string]any{"descriptions": map[string]string{"en": "one\ntwo"}},
		"other language": map[string]any{"titles": map[string]string{"xx": "x"}},
		"unknown key":    map[string]any{"robots": "all"},
	} {
		if code := save("en", "Opening hours", bad); code != 400 {
			t.Fatalf("%s: %d", name, code)
		}
	}
	if code := save("en", "Opening hours", map[string]any{"titles": map[string]string{"de": "Wann wir offen haben", "en": "When we are open"},
		"descriptions": map[string]string{"en": "  Our hours, <b>all</b> of them.  "}}); code != 200 {
		t.Fatalf("save: %d", code)
	}
	body, hdr := e.guestPage(urls.URLs["en"], "en")
	for _, want := range []string{
		"<title>When we are open – ", `<meta name="description" content="Our hours, &lt;b&gt;all&lt;/b&gt; of them.">`,
		`<link rel="alternate" hreflang="de" href="` + base + urls.URLs["de"] + `">`,
		`<link rel="alternate" hreflang="en" href="` + base + urls.URLs["en"] + `">`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("guest page lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, `name="robots"`) || hdr.Get("X-Robots-Tag") != "" {
		t.Fatalf("page not marked for indexing is marked")
	}
	if body, _ := e.guestPage(urls.URLs["de"], "de"); !strings.Contains(body, "<title>Wann wir offen haben – ") {
		t.Fatalf("german guest page:\n%s", body)
	}

	// do not index: the head says so, the sitemap leaves it out
	if code := save("en", "Opening hours", map[string]any{"noindex": true}); code != 200 {
		t.Fatalf("noindex: %d", code)
	}
	body, hdr = e.guestPage(urls.URLs["en"], "en")
	if !strings.Contains(body, `<meta name="robots" content="noindex">`) || hdr.Get("X-Robots-Tag") != "noindex" || strings.Contains(body, `rel="alternate"`) {
		t.Fatalf("page not to be indexed: %v\n%s", hdr, body)
	}
	res, err := http.Get(e.srv.URL + "/sitemap.xml")
	if err != nil {
		t.Fatal(err)
	}
	sm, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(sm), "<urlset") || strings.Contains(string(sm), urls.URLs["en"]+"<") || strings.Contains(string(sm), urls.URLs["de"]+"<") {
		t.Fatalf("sitemap with a page not to be indexed:\n%s", sm)
	}

	// only who may edit reads the settings of a page; categories: who manages
	member := e.client()
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "seo-reader", "password": "Passw0rd!Passw0rd", "display_name": "Reader", "email": "seo-reader@example.com"}, nil, 201)
	member.login("seo-reader", "Passw0rd!Passw0rd")
	member.must("GET", meta, nil, nil, 403)
	cmeta := fmt.Sprintf("/api/v1/x/site.seo/categories/%d/meta", pub.ID)
	member.must("GET", cmeta, nil, nil, 403)
	member.must("PUT", cmeta, map[string]any{"noindex": true}, nil, 403)
	e.client().must("PUT", cmeta, map[string]any{"noindex": true}, nil, 401)

	body, _ = e.guestPage(fmt.Sprintf("/c/%d", pub.ID), "en")
	if !strings.Contains(body, "<title>Public – ") {
		t.Fatalf("category page:\n%s", body)
	}
	var cm metaOut
	admin.must("PUT", cmeta, map[string]any{"titles": map[string]string{"en": "Everything public"}, "descriptions": map[string]string{"en": "All we share."}}, &cm, 200)
	if cm.Titles["en"] != "Everything public" {
		t.Fatalf("category settings: %+v", cm)
	}
	// the cache for guests is renewed with the change
	body, _ = e.guestPage(fmt.Sprintf("/c/%d", pub.ID), "en")
	if !strings.Contains(body, "<title>Everything public – ") || !strings.Contains(body, `content="All we share."`) {
		t.Fatalf("category page after the change:\n%s", body)
	}
	admin.must("PUT", cmeta, map[string]any{"titles": map[string]string{"en": "a\tb"}}, nil, 400)
	// emptied settings leave nothing behind
	cm = metaOut{}
	admin.must("PUT", cmeta, map[string]any{}, &cm, 200)
	if cm.NoIndex || len(cm.Titles) != 0 || len(cm.Descriptions) != 0 {
		t.Fatalf("emptied: %+v", cm)
	}
}

// TestSearchEngineRedirects checks the own redirects (plugin site.seo):
// old addresses lead to pages (following their moves), paths and allowed
// sites only; pages always win; no open redirects, no chains, no loops;
// a page a visitor may not see is named by its lasting link only; an
// import adds all lines or none.
func TestSearchEngineRedirects(t *testing.T) {
	e := setupWith(t, func(c *config.Config) { c.Server.BaseURL = "https://wiki.example.com" })
	admin := e.client()
	admin.login("admin", adminPW)
	var pub, staff cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Public"}}, &pub, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", pub.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Staff"}}, &staff, 201)
	var about, secret elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": pub.ID, "type": "core.html", "lang": "en", "title": "About us", "body": htmlBody("<p>x</p>")}, &about, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": staff.ID, "type": "core.html", "lang": "en", "title": "Secret plans", "body": htmlBody("<p>x</p>")}, &secret, 201)
	urlOf := func(id int64) string {
		var v struct {
			URL string `json:"url"`
		}
		admin.must("GET", fmt.Sprintf("/api/v1/elements/%d?lang=en", id), nil, &v, 200)
		return v.URL
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	visit := func(p string) (int, string) {
		t.Helper()
		res, err := noFollow.Get(e.srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode, res.Header.Get("Location")
	}
	const base = "/api/v1/x/site.seo/redirects"
	add := func(from, to string, status, want int) {
		t.Helper()
		admin.must("POST", base, map[string]any{"from": from, "to": to, "status": status}, nil, want)
	}
	add("/old/about.html", fmt.Sprintf("/e/%d", about.ID), 0, 201)
	add("/old/plans", fmt.Sprintf("/e/%d", secret.ID), 0, 201)
	add("/old/team", urlOf(about.ID), 302, 201) // a readable path becomes the page
	add("/old/news", "/blog?tag=news", 302, 201)
	if code, loc := visit("/old/about.html?ref=mail"); code != 301 || loc != urlOf(about.ID)+"?ref=mail" {
		t.Fatalf("redirect to a page: %d %q", code, loc)
	}
	// a guest learns nothing about a page it may not see
	if code, loc := visit("/old/plans"); code != 301 || loc != fmt.Sprintf("/e/%d", secret.ID) {
		t.Fatalf("redirect to a hidden page: %d %q", code, loc)
	}
	if code, loc := visit("/old/news"); code != 302 || loc != "/blog?tag=news" {
		t.Fatalf("redirect to a path: %d %q", code, loc)
	}
	// the redirect follows the page when it moves
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", about.ID), map[string]any{"lang": "en", "title": "Who we are", "body": htmlBody("<p>x</p>")}, nil, 200)
	if code, loc := visit("/old/team"); code != 302 || loc != urlOf(about.ID) || !strings.Contains(loc, "who-we-are") {
		t.Fatalf("redirect after a move: %d %q", code, loc)
	}
	// refused: other sites, tricks, addresses of the wiki, pages, loops, chains, twice
	for _, bad := range []struct{ from, to string }{
		{"/x1", "https://evil.example.com/"}, {"/x2", "//evil.example.com/"}, {"/x3", "/\\evil.example.com"},
		{"/x4", "javascript:alert(1)"}, {"/x5", "https://user@wiki.example.com.evil.example.com/"},
		{"//evil.example.com", "/"}, {"/app/admin", "/"}, {"/api/v1/x", "/"}, {"/", "/e/1"}, {"/a b", "/"},
		{"/x6", "/x6"}, {"/x7", "/old/news"}, {"/x8", "/e/999999"},
	} {
		if code := admin.do("POST", base, map[string]any{"from": bad.from, "to": bad.to}, nil); code != 400 {
			t.Fatalf("redirect %s → %s: %d", bad.from, bad.to, code)
		}
	}
	add("/blog", "/e/1", 0, 400)               // /blog is the target of /old/news: it would chain
	add(urlOf(about.ID), "/elsewhere", 0, 409) // the address of a page
	add("/old/about.html", "/elsewhere", 0, 409)
	// allowed sites
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"site.seo": map[string]any{"redirect_hosts": "www.example.org\nnot a host"}}}, nil, 200)
	add("/shop", "https://www.example.org/shop", 301, 201)
	if code, loc := visit("/shop.html"); code != 404 || loc != "" {
		t.Fatalf("a file name without a redirect: %d %q", code, loc)
	}
	if code, loc := visit("/shop"); code != 301 || loc != "https://www.example.org/shop" {
		t.Fatalf("redirect to an allowed site: %d %q", code, loc)
	}
	// import: all lines or none
	var imp struct {
		Added  int `json:"added"`
		Errors []struct {
			Line int `json:"line"`
		} `json:"errors"`
	}
	admin.must("POST", base+"/import", map[string]any{"csv": "from,to,status\n/i1.html,/e/" + fmt.Sprint(about.ID) + "\n/i2,https://evil.example.com/,301\n"}, &imp, 200)
	if imp.Added != 0 || len(imp.Errors) != 1 || imp.Errors[0].Line != 3 {
		t.Fatalf("import with an error: %+v", imp)
	}
	if code, _ := visit("/i1.html"); code != 404 {
		t.Fatalf("a line of a refused import was added: %d", code)
	}
	imp.Errors = nil
	admin.must("POST", base+"/import", map[string]any{"csv": "/i1.html,/e/" + fmt.Sprint(about.ID) + "\n/i2,/c/" + fmt.Sprint(pub.ID) + ",302\n"}, &imp, 200)
	if imp.Added != 2 || len(imp.Errors) != 0 {
		t.Fatalf("import: %+v", imp)
	}
	if code, _ := visit("/i2"); code != 302 {
		t.Fatalf("imported redirect: %d", code)
	}
	// the list counts the hits (written soon after the first hit)
	type item struct {
		ID         int64  `json:"id"`
		From       string `json:"from"`
		To         string `json:"to"`
		TargetType string `json:"target_type"`
		Hits       int64  `json:"hits"`
	}
	var list struct {
		Items []item `json:"items"`
		Total int    `json:"total"`
	}
	find := func(from string) item {
		list.Items = nil
		admin.must("GET", base+"?q="+url.QueryEscape(from), nil, &list, 200)
		for _, x := range list.Items {
			if x.From == from {
				return x
			}
		}
		t.Fatalf("redirect %s not listed: %+v", from, list)
		return item{}
	}
	if x := find("/old/team"); x.TargetType != "element" || x.To != fmt.Sprintf("/e/%d", about.ID) {
		t.Fatalf("a readable path as target: %+v", x)
	}
	deadline := time.Now().Add(10 * time.Second)
	for find("/old/about.html").Hits < 1 {
		if time.Now().After(deadline) {
			t.Fatal("hits not counted")
		}
		time.Sleep(50 * time.Millisecond)
	}
	// only who manages search engine settings
	member := e.client()
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "seo-redir", "password": "Passw0rd!Passw0rd", "display_name": "R", "email": "seo-redir@example.com"}, nil, 201)
	member.login("seo-redir", "Passw0rd!Passw0rd")
	member.must("GET", base, nil, nil, 403)
	member.must("POST", base, map[string]any{"from": "/m", "to": "/"}, nil, 403)
	// removed: the address is no redirect any more
	x := find("/old/news")
	member.must("DELETE", fmt.Sprintf("%s/%d", base, x.ID), nil, nil, 403)
	admin.must("DELETE", fmt.Sprintf("%s/%d", base, x.ID), nil, nil, 204)
	if code, _ := visit("/old/news"); code == 302 || code == 301 {
		t.Fatalf("removed redirect still answers: %d", code)
	}
	// a page in the trash keeps its redirects (it may come back); they go
	// only when the page is removed for good
	admin.must("DELETE", fmt.Sprintf("/api/v1/elements/%d", secret.ID), nil, nil, 204)
	if code, _ := visit("/old/plans"); code != 301 {
		t.Fatalf("a page in the trash keeps its redirect: %d", code)
	}
}

// TestSearchEngineStructuredData checks the JSON-LD of pages for guests
// (plugin site.seo): the website on the start page, the path through the
// categories on other pages, never the name of a category guests may not
// see, never a way to end the script element from a title.
func TestSearchEngineStructuredData(t *testing.T) {
	const base = "https://wiki.example.com"
	e := setupWith(t, func(c *config.Config) { c.Server.BaseURL = base })
	admin := e.client()
	admin.login("admin", adminPW)
	var pub, team, staff, open cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Public"}}, &pub, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", pub.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"parent_id": pub.ID, "titles": map[string]string{"en": "Team"}}, &team, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Board room"}}, &staff, 201)
	closed(t, admin, staff.ID)
	admin.must("POST", "/api/v1/categories", map[string]any{"parent_id": staff.ID, "titles": map[string]string{"en": "Notices"}}, &open, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	var page, notice elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": team.ID, "type": "core.html", "lang": "en", "title": "Members </script><script>alert(1)</script>", "body": htmlBody("<p>x</p>")}, &page, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "lang": "en", "title": "Opening", "body": htmlBody("<p>x</p>")}, &notice, 201)

	home, _ := e.guestPage("/", "en")
	if !strings.Contains(home, `<script type="application/ld+json">{"@context":"https://schema.org","@type":"WebSite","name":"Enterprise Wiki","url":"`+base+`/"}</script>`) {
		t.Fatalf("start page without the website:\n%s", home)
	}
	body, _ := e.guestPage(fmt.Sprintf("/e/%d", page.ID), "en")
	i := strings.Index(body, `"@type":"BreadcrumbList"`)
	if i < 0 {
		t.Fatalf("no path in the page:\n%s", body)
	}
	ld := body[i : strings.Index(body[i:], "</script>")+i]
	for _, want := range []string{`"name":"Public"`, `"name":"Team"`, `"position":3`, `\u003c/script\u003e\u003cscript\u003ealert(1)`} {
		if !strings.Contains(ld, want) {
			t.Fatalf("path lacks %s: %s", want, ld)
		}
	}
	if strings.Count(body, "<script>alert(1)") > 0 {
		t.Fatalf("a title ended the script element:\n%s", body)
	}
	// a post of a blog: a BlogPosting (plugin content.blog), no author
	var blog, post elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": team.ID, "type": "content.blog", "title": "News",
		"body": map[string]any{"category_id": team.ID, "show_author": true}}, &blog, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"via": blog.ID, "category_id": team.ID, "type": "core.html", "lang": "en", "title": "We moved",
		"body": htmlBody("<p>New offices.</p>")}, &post, 201)
	body, _ = e.guestPage(fmt.Sprintf("/e/%d", post.ID), "en")
	if !strings.Contains(body, `"@type":"BlogPosting"`) || !strings.Contains(body, `"headline":"We moved"`) || strings.Contains(body, `"author"`) {
		t.Fatalf("post without its structured data:\n%s", body)
	}
	if body, _ := e.guestPage(fmt.Sprintf("/e/%d", page.ID), "en"); strings.Contains(body, "BlogPosting") {
		t.Fatal("a page outside a blog is called a post")
	}
	// a page created through another instance (a task of a task list)
	var list elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": team.ID, "type": "core.tasks", "title": "To do", "body": map[string]any{"category_id": team.ID}}, &list, 201)
	var task struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", fmt.Sprintf("/api/v1/x/core.tasks/elements/%d/tasks", list.ID), map[string]any{"title": "Paint the walls"}, &task, 201)
	if body, _ := e.guestPage(fmt.Sprintf("/e/%d", task.ID), "en"); !strings.Contains(body, "Paint the walls") || strings.Contains(body, "BlogPosting") {
		t.Fatalf("a task is called a post:\n%s", body)
	}
	// below a category guests may not see: no path at all, its name untold
	body, _ = e.guestPage(fmt.Sprintf("/e/%d", notice.ID), "en")
	if !strings.Contains(body, "<h1>Opening</h1>") {
		t.Fatalf("the page for guests is missing:\n%s", body)
	}
	if strings.Contains(body, "Board room") || strings.Contains(body, "BreadcrumbList") {
		t.Fatalf("the path names a closed category:\n%s", body)
	}
}
