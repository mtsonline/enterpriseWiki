package wordpress

import (
	"archive/zip"
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/importfile"
	"github.com/mtsonline/enterprisewiki/plugins/core_html"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/capabilities"
)

// secret marks everything in the test export that is content or names a
// person. None of it may reach the report.
var secret = regexp.MustCompile(`(?i)secret|example\.org|203\.0\.113`)

func cdata(s string) string { return "<![CDATA[" + s + "]]>" }

func meta(key, value string) string {
	return "<wp:postmeta><wp:meta_key>" + key + "</wp:meta_key><wp:meta_value>" + cdata(value) + "</wp:meta_value></wp:postmeta>"
}

func wxrItem(id, typ, status, parent, title, slug, content, extra string) string {
	return "<item><title>" + cdata(title) + "</title><link>https://old.example.org/" + slug + "/</link><dc:creator>" + cdata("secret.editor") + "</dc:creator>" +
		"<content:encoded>" + cdata(content) + "</content:encoded><wp:post_id>" + id + "</wp:post_id>" +
		"<wp:post_date_gmt>" + cdata("2024-03-01 10:00:00") + "</wp:post_date_gmt><wp:post_modified_gmt>" + cdata("2024-03-02 11:30:00") + "</wp:post_modified_gmt>" +
		"<wp:post_name>" + cdata(slug) + "</wp:post_name><wp:status>" + cdata(status) + "</wp:status><wp:post_parent>" + parent + "</wp:post_parent>" +
		"<wp:menu_order>0</wp:menu_order><wp:post_type>" + cdata(typ) + "</wp:post_type><wp:is_sticky>0</wp:is_sticky>" + extra + "</item>\n"
}

const classicPost = `SECRET first line
second line

<h2>SECRET heading</h2>
A link to <a href="https://old.example.org/secret-about/" onclick="steal()" class="x">the page</a>, one <a href="javascript:alert(1)">bad</a> and one <a href="/?p=11">by number</a>.

[caption id="attachment_30" align="alignleft" width="300"]<img src="https://old.example.org/wp-content/uploads/2024/03/secret-photo-300x200.jpg" alt="SECRET alt" width="300" height="200" class="size-medium" /> SECRET caption[/caption]

[gallery ids="30,999"]

[gallery columns="2"]

Brackets that are no shortcode stay [sic] and [1].
[orderform id="7" title="SECRET form"]
<script>alert("SECRET script")</script><iframe src="https://video.example.org/embed/1" width="560"></iframe>
<pre>keep

this [gallery] as it is</pre>`

const blockPost = `<!-- wp:paragraph {"align":"center"} -->
<p class="has-text-align-center" style="color:red">SECRET paragraph</p>
<!-- /wp:paragraph -->

<!-- wp:columns -->
<div class="wp-block-columns"><!-- wp:column -->
<div class="wp-block-column"><!-- wp:paragraph -->
<p>SECRET left</p>
<!-- /wp:paragraph --></div>
<!-- /wp:column -->

<!-- wp:column -->
<div class="wp-block-column"><!-- wp:paragraph -->
<p>SECRET right</p>
<!-- /wp:paragraph --></div>
<!-- /wp:column --></div>
<!-- /wp:columns -->

<!-- wp:buttons -->
<div class="wp-block-buttons"><!-- wp:button -->
<div class="wp-block-button"><a class="wp-block-button__link" href="https://old.example.org/secret-about/">SECRET button</a></div>
<!-- /wp:button --></div>
<!-- /wp:buttons -->

<!-- wp:html -->
<div onmouseover="x()">SECRET raw</div>
<!-- /wp:html -->

<!-- wp:embed {"url":"https://video.example.org/watch?v=1","providerNameSlug":"video"} -->
<figure class="wp-block-embed"><div class="wp-block-embed__wrapper">
https://video.example.org/watch?v=1
</div></figure>
<!-- /wp:embed -->

<!-- wp:query {"queryId":1} -->
<div class="wp-block-query"><!-- wp:post-template -->
<!-- wp:post-title /-->
<!-- /wp:post-template --></div>
<!-- /wp:query -->

<!-- wp:latest-posts {"postsToShow":3} /-->

<!-- wp:block {"ref":60} /-->

<!-- wp:block {"ref":61} /-->

<!-- wp:acme/price-widget {"priceSetting":"SECRET value"} -->
<div class="wp-block-acme">SECRET widget</div>
<!-- /wp:acme/price-widget -->`

func testWXR() string {
	comment := func(id, parent, approved, typ, user string) string {
		return "<wp:comment><wp:comment_id>" + id + "</wp:comment_id><wp:comment_author>" + cdata("SECRET Visitor") + "</wp:comment_author>" +
			"<wp:comment_author_email>" + cdata("visitor@example.org") + "</wp:comment_author_email><wp:comment_author_url>https://visitor.example.org/</wp:comment_author_url>" +
			"<wp:comment_author_IP>203.0.113.7</wp:comment_author_IP><wp:comment_date_gmt>" + cdata("2024-03-03 08:00:00") + "</wp:comment_date_gmt>" +
			"<wp:comment_content>" + cdata("SECRET comment <script>evil()</script>") + "</wp:comment_content><wp:comment_approved>" + cdata(approved) + "</wp:comment_approved>" +
			"<wp:comment_type>" + cdata(typ) + "</wp:comment_type><wp:comment_parent>" + parent + "</wp:comment_parent><wp:comment_user_id>" + user + "</wp:comment_user_id></wp:comment>"
	}
	return `<?xml version="1.0" encoding="UTF-8" ?>
<rss version="2.0" xmlns:excerpt="http://wordpress.org/export/1.2/excerpt/" xmlns:content="http://purl.org/rss/1.0/modules/content/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:wp="http://wordpress.org/export/1.2/">
<channel><title>SECRET Site</title><link>https://old.example.org</link><language>de-AT</language><wp:wxr_version>1.2</wp:wxr_version>
<wp:base_site_url>https://old.example.org</wp:base_site_url>
<wp:author><wp:author_id>5</wp:author_id><wp:author_login>` + cdata("secret.editor") + `</wp:author_login><wp:author_email>` + cdata("editor@example.org") + `</wp:author_email><wp:author_display_name>` + cdata("SECRET Editor") + `</wp:author_display_name></wp:author>
<wp:category><wp:term_id>3</wp:term_id><wp:category_nicename>` + cdata("secret-news") + `</wp:category_nicename><wp:cat_name>` + cdata("SECRET News") + `</wp:cat_name></wp:category>
<wp:tag><wp:term_id>4</wp:term_id><wp:tag_slug>` + cdata("secret-tag") + `</wp:tag_slug><wp:tag_name>` + cdata("SECRET Tag") + `</wp:tag_name></wp:tag>
` +
		wxrItem("10", "page", "publish", "0", "SECRET About", "secret-about", "<p>SECRET about text</p>", "") +
		wxrItem("11", "page", "publish", "10", "SECRET Team", "secret-about/secret-team", "SECRET team", "") +
		wxrItem("20", "post", "publish", "0", "SECRET Classic", "2024/03/secret-classic", classicPost,
			`<category domain="category" nicename="secret-news">`+cdata("SECRET News")+`</category><category domain="post_tag" nicename="secret-tag">`+cdata("SECRET Tag")+`</category>`+
				meta("_thumbnail_id", "30")+meta("_yoast_wpseo_title", "SECRET seo")+meta("_oembed_0123456789abcdef0123456789abcdef", "SECRET embed")+
				comment("1", "0", "1", "", "0")+comment("2", "1", "1", "comment", "5")+comment("3", "0", "0", "", "0")+comment("4", "0", "1", "pingback", "0")) +
		wxrItem("21", "post", "publish", "0", "SECRET Blocks", "2024/03/secret-blocks", blockPost, "") +
		wxrItem("22", "post", "publish", "0", "SECRET Protected", "2024/03/secret-protected", "SECRET behind a password", "<wp:post_password>"+cdata("SECRETPASSWORD")+"</wp:post_password>") +
		wxrItem("23", "post", "private", "0", "SECRET Private", "2024/03/secret-private", "SECRET private text", "") +
		wxrItem("24", "post", "auto-draft", "0", "SECRET Auto", "2024/03/secret-auto", "SECRET never saved", "") +
		wxrItem("30", "attachment", "inherit", "20", "SECRET photo", "secret-photo", "", "<wp:attachment_url>"+cdata("https://old.example.org/wp-content/uploads/2024/03/secret-photo.jpg")+"</wp:attachment_url>"+meta("_wp_attachment_image_alt", "SECRET alt")) +
		wxrItem("31", "attachment", "inherit", "0", "SECRET paper", "secret-paper", "", "<wp:attachment_url>"+cdata("https://old.example.org/wp-content/uploads/2024/03/secret-paper.pdf")+"</wp:attachment_url>") +
		wxrItem("32", "attachment", "inherit", "0", "SECRET gone", "secret-gone", "", "<wp:attachment_url>"+cdata("https://old.example.org/wp-content/uploads/2023/01/secret-gone.png")+"</wp:attachment_url>") +
		wxrItem("40", "nav_menu_item", "publish", "0", "", "40", "", meta("_menu_item_type", "post_type")+meta("_menu_item_object_id", "10")) +
		wxrItem("41", "nav_menu_item", "publish", "0", "SECRET Outside", "41", "", meta("_menu_item_type", "custom")+meta("_menu_item_url", "https://partner.example.org/")) +
		wxrItem("42", "nav_menu_item", "publish", "0", "SECRET Bad", "42", "", meta("_menu_item_type", "custom")+meta("_menu_item_url", "javascript:alert(1)")) +
		wxrItem("60", "wp_block", "publish", "0", "SECRET shared", "secret-shared", "<!-- wp:paragraph -->\n<p>SECRET shared text</p>\n<!-- /wp:paragraph -->\n<!-- wp:block {\"ref\":60} /-->", "") +
		wxrItem("50", "acme_thing", "publish", "0", "SECRET Event", "secret-event", "SECRET event text", "") +
		"<item><title>no number</title><wp:post_type>post</wp:post_type><wp:status>publish</wp:status></item>" +
		`</channel></rss>`
}

// writeExport writes the test export: as a zip with the folder uploads
// when files is true, else the XML file alone.
func writeExport(t *testing.T, files bool) string {
	t.Helper()
	dir := t.TempDir()
	if !files {
		name := filepath.Join(dir, "export.xml")
		if err := os.WriteFile(name, []byte(testWXR()), 0o600); err != nil {
			t.Fatal(err)
		}
		return name
	}
	name := filepath.Join(dir, "export.zip")
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, entry := range [][2]string{{"export.xml", testWXR()}, {"wp-content/uploads/2024/03/secret-photo.jpg", "photo bytes"},
		{"wp-content/uploads/2024/03/secret-photo-300x200.jpg", "small photo"}, {"wp-content/uploads/2024/03/secret-paper.pdf", "paper bytes"},
		// the same name in another folder is another file
		{"wp-content/uploads/2019/09/secret-gone.png", "another file"}} {
		w, err := zw.Create(entry[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, entry[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	return name
}

func readImport(t *testing.T, name string) (*importfile.Manifest, []importfile.Line, map[string]string) {
	t.Helper()
	zr, err := zip.OpenReader(name)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	var m importfile.Manifest
	var lines []importfile.Line
	files := map[string]string{}
	for _, zf := range zr.File {
		rc, err := zf.Open()
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case zf.Name == importfile.ManifestName:
			if err := json.NewDecoder(rc).Decode(&m); err != nil {
				t.Fatal(err)
			}
		case zf.Name == importfile.ContentName:
			sc := bufio.NewScanner(rc)
			sc.Buffer(nil, 16<<20)
			for sc.Scan() {
				var l importfile.Line
				if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
					t.Fatal(err)
				}
				lines = append(lines, l)
			}
		default:
			data, _ := io.ReadAll(rc)
			files[zf.Name] = string(data)
		}
		_ = rc.Close()
	}
	return &m, lines, files
}

func ofKind(lines []importfile.Line, kind string) []importfile.Line {
	var out []importfile.Line
	for _, l := range lines {
		if l.Kind == kind {
			out = append(out, l)
		}
	}
	return out
}

func TestOpenRefusesOtherFiles(t *testing.T) {
	name := filepath.Join(t.TempDir(), "other.xml")
	if err := os.WriteFile(name, []byte(`<rss><channel><title>a feed</title></channel></rss>`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(name, DefaultLimits()); !errors.Is(err, ErrNotAnExport) {
		t.Errorf("a feed that is no export: %v", err)
	}
}

// The report describes the structure and holds nothing of the content.
func TestReportHasNoContent(t *testing.T) {
	e, err := Open(writeExport(t, true), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	r, err := Analyze(e)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(r)
	if m := secret.Find(data); m != nil {
		i := strings.Index(string(data), string(m))
		t.Fatalf("content in the report: …%s…", data[max(0, i-80):min(len(data), i+40)])
	}
	uses := map[string]int{}
	state := map[string]string{}
	params := map[string][]string{}
	for _, m := range r.Macros {
		uses[m.Name], state[m.Name] = m.Uses, m.Wiki.State
		for _, p := range m.Parameters {
			params[m.Name] = append(params[m.Name], p.Name)
		}
	}
	if uses["wp:paragraph"] != 3 || uses["wp:columns"] != 1 || uses["wp:column"] != 2 || uses["[caption]"] != 1 || uses["[gallery]"] != 2 || uses["[orderform]"] != 1 ||
		uses["[sic]"] != 0 || uses["wp:acme/price-widget"] != 1 || state["wp:acme/price-widget"] != "missing" || state["wp:button"] != "mapped" {
		t.Errorf("uses %v states %v", uses, state)
	}
	if strings.Join(params["[orderform]"], ",") != "id,title" || strings.Join(params["wp:acme/price-widget"], ",") != "priceSetting" {
		t.Errorf("names of settings: %v", params)
	}
	if r.Attachments.Objects != 3 || r.Attachments.Matched != 2 || r.Attachments.MissingFiles != 1 || r.Structure.Pages != 2 || r.Structure.PagesWithChildren != 1 ||
		r.Structure.BlogPosts != 5 || r.Structure.Comments != 2 || r.Structure.CommentReplies != 1 || r.Readiness.State != "blocked" {
		t.Errorf("attachments %+v structure %+v readiness %+v", r.Attachments, r.Structure, r.Readiness)
	}
	codes := map[string]int{}
	for _, f := range r.Findings {
		codes[f.Code] = f.Count
	}
	if codes["media-missing"] != 1 || codes["protected"] != 1 || codes["private"] != 1 || codes["comments-unapproved"] != 1 || codes["pingbacks"] != 1 || codes["item-type:acme_thing"] != 1 {
		t.Errorf("findings: %v", codes)
	}
	// the names of settings show the plugins; a key with a hash is one name
	keys := map[string]bool{}
	for _, o := range r.Objects {
		if strings.HasPrefix(o.Class, "settings of items") {
			for _, p := range o.Properties {
				keys[p.Name] = true
			}
		}
	}
	if !keys["_yoast_wpseo_title"] || !keys["_oembed_*"] {
		t.Errorf("settings: %v", keys)
	}
}

func build(t *testing.T, files bool) (*importfile.Manifest, []importfile.Line, map[string]string, string) {
	t.Helper()
	e, err := Open(writeExport(t, files), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	out := filepath.Join(t.TempDir(), "out.ewikiimport")
	if _, err := Build(e, out, false); !errors.Is(err, ErrBlocked) {
		t.Fatalf("an export with gaps must be refused without -allow-gaps: %v", err)
	}
	if _, err := Build(e, out, true); err != nil {
		t.Fatal(err)
	}
	m, lines, stored := readImport(t, out)
	raw, _ := os.ReadFile(out)
	return m, lines, stored, string(raw)
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func TestBuildImportFile(t *testing.T) {
	m, lines, stored, _ := build(t, true)
	if m.Source["system"] != "wordpress" || m.Source["language"] != "de-AT" {
		t.Errorf("source: %v", m.Source)
	}
	for _, q := range []string{"target", "users", "protected", "comments_of_visitors", "wp_categories"} {
		if !contains(m.Questions, q) {
			t.Errorf("question %s is missing: %v", q, m.Questions)
		}
	}
	for _, n := range []string{"type:core.html", "type:content.blog", "kind:shortcut", "macro:grid", "macro:button", "block:import-missing", "block:import-raw-html"} {
		if !contains(m.Needs, n) {
			t.Errorf("need %s is missing: %v", n, m.Needs)
		}
	}
	users := ofKind(lines, "user")
	if len(users) != 1 || users[0].Username != "secret.editor" || users[0].Email != "editor@example.org" {
		t.Fatalf("users: %+v", users)
	}
	cats := map[string]importfile.Line{}
	for _, c := range ofKind(lines, "category") {
		cats[c.Ref] = c
	}
	if len(cats) != 3 || cats["c-site"].Title != "SECRET Site" || cats["c-blog"].Parent != "c-site" || cats["c-10"].Title != "SECRET About" {
		t.Errorf("categories: %+v", cats)
	}
	el := map[string]importfile.Line{}
	for _, e := range ofKind(lines, "element") {
		el[e.Ref] = e
	}
	if len(el) != 8 || !el["e-10"].StartPage || el["e-10"].Category != "c-10" || el["e-11"].Category != "c-10" || el["e-20"].Category != "c-blog" ||
		el["e-blog"].Type != "content.blog" || el["e-20"].CreatedBy != users[0].Ref || el["e-20"].CreatedAt != "2024-03-01T10:00:00Z" ||
		strings.Join(el["e-20"].Tags, ",") != "SECRET-News,SECRET-Tag" || el["e-media"].State != "draft" {
		t.Fatalf("elements: %+v", el)
	}
	// Security: a post behind a password or a private one never arrives as public
	if el["e-22"].State != "draft" || el["e-23"].State != "draft" || el["e-24"].Ref != "" {
		t.Errorf("protected %q private %q never saved %q", el["e-22"].State, el["e-23"].State, el["e-24"].Ref)
	}
	if p := el["e-20"].Properties; len(p) != 2 || p[0].Name != "featured_image" || p[0].Value != "/.ewiki-import/file/f-30" || p[1].Name != "seo_title" || p[1].Value != "SECRET seo" {
		t.Errorf("properties: %+v", p)
	}
	rev := map[string]importfile.Line{}
	for _, r := range ofKind(lines, "revision") {
		rev[r.Element] = r
	}
	if len(rev) != 8 || rev["e-20"].At != "2024-03-02T11:30:00Z" || rev["e-20"].Author != users[0].Ref || rev["e-blog"].Body.Format != "config" ||
		!strings.Contains(importfile.Shown(rev["e-blog"].Body), `"category":"/.ewiki-import/ref/c-blog"`) || !strings.Contains(importfile.Shown(rev["e-media"].Body), `href="/.ewiki-import/file/f-31"`) {
		t.Errorf("revisions: %+v", rev)
	}
	files := map[string]importfile.Line{}
	for _, f := range ofKind(lines, "file") {
		files[f.Ref] = f
	}
	if len(files) != 2 || files["f-30"].Element != "e-20" || files["f-30"].Name != "secret-photo.jpg" || files["f-30"].MediaType != "image/jpeg" || files["f-30"].Description != "SECRET alt" ||
		stored[importfile.FilesDir+files["f-30"].Versions[0].SHA256] != "photo bytes" || files["f-31"].Element != "e-media" {
		t.Errorf("files (the one named 2023/01 is not the one in 2019/09): %+v", files)
	}
	com := ofKind(lines, "comment")
	if len(com) != 2 || com[0].AuthorName != "SECRET Visitor" || com[0].Author != "" || com[1].Parent != com[0].Ref || com[1].Author != users[0].Ref || com[1].AuthorName != "" ||
		com[0].At != "2024-03-03T08:00:00Z" || importfile.Shown(com[0].Body) != "<p>SECRET comment</p>" {
		t.Errorf("comments: %+v\nbody %q", com, importfile.Shown(com[0].Body))
	}
	sc := ofKind(lines, "shortcut")
	if len(sc) != 2 || sc[0].To != "e-10" || sc[0].Title != "SECRET About" || sc[1].URL != "https://partner.example.org/" {
		t.Errorf("shortcuts: %+v", sc)
	}
	red := map[string]string{}
	for _, r := range ofKind(lines, "redirect") {
		red[r.Source.Path] = r.To
	}
	if len(red) != 6 || red["/secret-about/secret-team"] != "e-11" || red["/2024/03/secret-classic"] != "e-20" {
		t.Errorf("redirects: %v", red)
	}
	skipped := map[string]int{}
	for _, s := range ofKind(lines, "skipped") {
		skipped[s.Source.Kind]++
	}
	if skipped["attachment"] != 1 || skipped["menu entry"] != 1 || skipped["acme_thing"] != 1 || skipped["post"] != 1 || skipped["wp_block"] != 1 {
		t.Errorf("skipped: %v", skipped)
	}
}

// What the import file must never hold.
func TestBuildKeepsSecretsOut(t *testing.T) {
	_, lines, _, _ := build(t, true)
	data, _ := json.Marshal(lines)
	for _, bad := range []string{"SECRETPASSWORD", "visitor@example.org", "visitor.example.org", "203.0.113.7", "steal()", "SECRET script", "evil()", "javascript:", "onclick", "SECRET never saved"} {
		if strings.Contains(string(data), bad) {
			t.Errorf("the import file holds %q", bad)
		}
	}
}

func TestConvertContent(t *testing.T) {
	_, lines, _, _ := build(t, true)
	body := map[string]string{}
	for _, r := range ofKind(lines, "revision") {
		body[r.Element] = importfile.Shown(r.Body)
	}
	q := func(s string) string { return strings.ReplaceAll(s, `"`, "&#34;") }
	for name, c := range map[string]struct {
		in   string
		want []string
		not  []string
	}{
		"classic": {body["e-20"], []string{
			"<p>SECRET first line<br>\nsecond line</p>", "<h2>SECRET heading</h2>",
			`<a href="/.ewiki-import/ref/e-10">the page</a>`, `one bad and one <a href="/.ewiki-import/ref/e-11">by number</a>`,
			`<figure><img alt="SECRET alt" height="200" src="/.ewiki-import/file/f-30" width="300"><figcaption>SECRET caption</figcaption></figure>`,
			`<figure><img alt="SECRET alt" src="/.ewiki-import/file/f-30"></figure><figure><img alt="SECRET alt" src="/.ewiki-import/file/f-30"></figure>`,
			"stay [sic] and [1].",
			`<span data-macro="import-missing" data-params="` + q(`{"params":{"id":"7","title":"SECRET form"},"source":"shortcode orderform"}`) + `"></span>`,
			q(`"address":"https://video.example.org/embed/1"`), q(`"source":"element iframe"`), `<a href="https://video.example.org/embed/1">`,
			"<pre>keep\n\nthis [gallery] as it is</pre>",
		}, []string{"<script", "<iframe", "wp-shortcode", "class="}},
		"blocks": {body["e-21"], []string{
			"<p>SECRET paragraph</p>",
			`<div data-macro="grid" data-params="` + q(`{"desktop":"2"}`) + `"><p>SECRET left</p><hr><p>SECRET right</p></div>`,
			`<div data-macro="button" data-params="` + q(`{"link":"/.ewiki-import/ref/e-10","look":"primary","text":"SECRET button"}`) + `"></div>`,
			`<div data-macro="import-raw-html" data-params="`, `SECRET raw`, q(`"source":"block html"`),
			q(`"source":"block embed"`), `<a href="https://video.example.org/watch?v=1">`,
			q(`"source":"block query"`),
			// a shared block is copied; one that contains itself ends, one that is not there is marked
			"<p>SECRET shared text</p>", q(`"params":{"ref":61},"source":"block block"`),
			`<div data-macro="recent" data-params="` + q(`{"_import":{"params":{"postsToShow":3},"source":"block latest-posts"},"scope":"all"}`) + `"></div>`,
			q(`"params":{"priceSetting":"SECRET value"},"source":"block acme/price-widget"`), "SECRET widget</div>",
		}, []string{"<!--", "style=", "block post-title", "block post-template"}},
	} {
		for _, w := range c.want {
			if !strings.Contains(c.in, w) {
				t.Errorf("%s: missing %s\n%s", name, w, c.in)
			}
		}
		for _, n := range c.not {
			if strings.Contains(c.in, n) {
				t.Errorf("%s: must not hold %s\n%s", name, n, c.in)
			}
		}
	}
}

// Without the folder uploads the export still builds: files are listed as
// skipped and pictures keep their old address.
func TestBuildWithoutFiles(t *testing.T) {
	_, lines, _, _ := build(t, false)
	if f := ofKind(lines, "file"); len(f) != 0 {
		t.Errorf("files: %+v", f)
	}
	n := 0
	for _, s := range ofKind(lines, "skipped") {
		if s.Source.Kind == "attachment" {
			n++
		}
	}
	if n != 3 {
		t.Errorf("skipped attachments: %d", n)
	}
	for _, r := range ofKind(lines, "revision") {
		if r.Element == "e-20" && !strings.Contains(importfile.Shown(r.Body), `src="https://old.example.org/wp-content/uploads/2024/03/secret-photo-300x200.jpg"`) {
			t.Errorf("the picture lost its address: %s", importfile.Shown(r.Body))
		}
	}
}

// The wiki keeps every converted body as it is.
func TestSanitizerKeepsConvertedBodies(t *testing.T) {
	policy := core_html.Policy()
	extras := regexp.MustCompile(` (rel|target)="[^"]*"`)
	check := func(where, body string) {
		got := extras.ReplaceAllString(policy.Sanitize(body), "")
		if got != body {
			i := 0
			for i < len(got) && i < len(body) && got[i] == body[i] {
				i++
			}
			t.Errorf("%s: the sanitizer changes a body at %d:\nconverted: %.300q\nsanitized: %.300q", where, i, body[max(0, i-80):], got[max(0, i-80):])
		}
	}
	_, lines, _, _ := build(t, true)
	for _, l := range lines {
		if l.Body != nil && l.Body.Format == "html" {
			check(l.Kind+" "+l.Element, importfile.Shown(l.Body))
		}
	}
	// hostile and odd markup
	wiki, err := capabilities.Load()
	if err != nil {
		t.Fatal(err)
	}
	_, blocks, err := LoadMapping()
	if err != nil {
		t.Fatal(err)
	}
	for i, in := range []string{
		`<p title="a <b> & c" lang="de-AT" dir="up" align="middle">x</p><table width="100%" height="auto"><tr><td colspan="2" rowspan="x" valign="top" scope="col">c</td></tr></table>`,
		`<ol start="3" reversed type="a"><li>x</li></ol><blockquote cite="javascript:x">q</blockquote><ins datetime="2024-03-01T10:00:00+01:00" cite="https://example.com/">i</ins><del datetime="yesterday">d</del>`,
		`<img src="data:image/png;base64,AAAA" onerror="x()"><img src="//evil.example/x.png"><a href=" javascript:alert(1)">a</a><a href="https://example.com/?a=1&b=2">b</a>`,
		`<svg><script>x()</script></svg><math><mi>x</mi></math><style>p{}</style><form action="/x"><input name="a"><button>go</button></form><object data="x"></object>`,
		`<div><p>unclosed <b>bold <i>both</b> italic</i><table><tr><td>cell<p>in cell</table><details open><summary>s</summary>d</details>`,
		strings.Repeat("<div>", 400) + "deep" + strings.Repeat("</div>", 400),
		"<!-- wp:paragraph --><p>open and never closed</p><!-- wp:columns --><div>x</div>",
		`[caption]only text[/caption] [gallery ids="x,y"] [a b="1"][/a] [[escaped]] [video src="https://example.com/v.mp4"]`,
	} {
		out := newConverter(wiki, blocks, nobody{}).convert(in)
		check("case "+strconv.Itoa(i), out)
		for _, bad := range []string{"<script", "onerror", "javascript:", "<style", "<form", "<input", "data:image"} {
			if strings.Contains(out, bad) {
				t.Errorf("case %d: %q in the output: %s", i, bad, out)
			}
		}
	}

	// optional: import files built from real exports
	dir := os.Getenv("EWIKI_IMPORT_FILES")
	if dir == "" {
		return
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.ewikiimport"))
	bodies := 0
	for _, file := range files {
		_, lines, _ := readImport(t, file)
		for _, l := range lines {
			if l.Body != nil && l.Body.Format == "html" {
				bodies++
				check(filepath.Base(file), importfile.Shown(l.Body))
			}
		}
	}
	t.Logf("%d bodies of %d import files checked", bodies, len(files))
}

func TestMappingIsValid(t *testing.T) {
	f, by, err := LoadMapping()
	if err != nil {
		t.Fatal(err)
	}
	wiki, err := capabilities.Load()
	if err != nil {
		t.Fatal(err)
	}
	if f.Version == "" || len(by) < 50 {
		t.Errorf("version %q, %d entries", f.Version, len(by))
	}
	for name, m := range by {
		if m.As == AsMacro && wiki.Macro(m.Target) == nil {
			t.Errorf("%s: the wiki has no block %q", name, m.Target)
		}
		if m.Note == "" {
			t.Errorf("%s: no note", name)
		}
	}
	for _, name := range []string{"grid", "button"} {
		if wiki.Macro(name) == nil {
			t.Errorf("the conversion writes the block %q, which the wiki does not have", name)
		}
	}
}

// The anonymized copy has none of the content and gives the same report
// and the same structure of the import file as the original.
func TestAnonymizedCopy(t *testing.T) {
	for _, files := range []bool{true, false} {
		orig := writeExport(t, files)
		e, err := Open(orig, DefaultLimits())
		if err != nil {
			t.Fatal(err)
		}
		want, err := Analyze(e)
		if err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(t.TempDir(), "copy")
		res, err := Anonymize(e, out, AnonymizeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		_ = e.Close()
		if res.Items != 16 || files && res.Files != 4 || !contains(res.KeptNames, "block columns") || !contains(res.KeptNames, "shortcode orderform") ||
			!contains(res.KeptNames, "setting _yoast_wpseo_title") || !contains(res.KeptNames, "type acme_thing") {
			t.Errorf("result: %+v", res)
		}
		if st, _ := os.Stat(out); st.Mode().Perm() != 0o600 {
			t.Errorf("mode %v, want 0600", st.Mode().Perm())
		}
		// nothing of the content, in no entry and in no name
		raw := map[string]string{}
		if zr, err := zip.OpenReader(out); err == nil {
			for _, zf := range zr.File {
				rc, _ := zf.Open()
				data, _ := io.ReadAll(rc)
				_ = rc.Close()
				raw[zf.Name] = string(data)
				if zf.Name != "export.xml" && len(data) != 0 {
					t.Errorf("%s is not empty", zf.Name)
				}
			}
			_ = zr.Close()
		} else {
			data, _ := os.ReadFile(out)
			raw["export.xml"] = string(data)
		}
		for name, data := range raw {
			if m := secret.FindString(name + "\n" + data); m != "" {
				i := strings.Index(name+"\n"+data, m)
				t.Errorf("%s: content survived: …%s…", name, (name + "\n" + data)[max(0, i-60):i+30])
			}
			for _, bad := range []string{"2024-03-01", "steal", "partner", "alert", "photo", "paper"} {
				if strings.Contains(data, bad) || strings.Contains(name, bad) {
					t.Errorf("%s: %q survived", name, bad)
				}
			}
		}
		for _, keep := range []string{"<wp:post_password>x</wp:post_password>", `<!-- wp:acme/price-widget {"priceSetting":"XXXXXX xxxxx"} -->`,
			`[gallery ids="30,999"]`, "[xxx]", `[orderform id="7" title="XXXXXX xxxx"]`} {
			if !strings.Contains(raw["export.xml"], keep) {
				t.Errorf("structure that must stay is missing: %s", keep)
			}
		}
		// the copy reads like the original
		c, err := Open(out, DefaultLimits())
		if err != nil {
			t.Fatal(err)
		}
		got, err := Analyze(c)
		if err != nil {
			t.Fatal(err)
		}
		for i := range got.Bodies {
			got.Bodies[i].Bytes = 0
		}
		for i := range want.Bodies {
			want.Bodies[i].Bytes = 0
		}
		got.Export.EntityBytes, want.Export.EntityBytes = 0, 0
		got.Attachments.FileBytes, want.Attachments.FileBytes = 0, 0
		a, _ := json.Marshal(got)
		b, _ := json.Marshal(want)
		if string(a) != string(b) {
			t.Errorf("the report of the copy differs from the one of the original:\n%s\n%s", a, b)
		}
		imp := filepath.Join(t.TempDir(), "copy.ewikiimport")
		if _, err := Build(c, imp, true); err != nil {
			t.Fatal(err)
		}
		_ = c.Close()
		m, lines, _ := readImport(t, imp)
		elements := 7 // without files there is no element for the media library
		if files {
			elements = 8
		}
		if m.Counts["element"] != elements || m.Counts["comment"] != 2 || m.Counts["shortcut"] != 2 || m.Counts["redirect"] != 6 || files && m.Counts["file"] != 2 {
			t.Errorf("import file of the copy: %v", m.Counts)
		}
		// links between posts and to files still match
		for _, r := range ofKind(lines, "revision") {
			if r.Element == "e-20" && (!strings.Contains(importfile.Shown(r.Body), `href="/.ewiki-import/ref/e-10"`) || files && !strings.Contains(importfile.Shown(r.Body), `src="/.ewiki-import/file/f-30"`)) {
				t.Errorf("links of the copy do not match any more: %s", importfile.Shown(r.Body))
			}
		}
	}
}

// The final check finds a word of the content that a rule would let through.
func TestAnonymizeFinalCheck(t *testing.T) {
	a := &anonymizer{secret: map[string]struct{}{}, allowed: map[string]struct{}{}}
	a.protect("A Confidential plan")
	a.allow("title plan")
	for content, leak := range map[string]bool{"<title>Title 123</title> xxxxxxxxxxxx": false, "<title>the CONFIDENTIAL one</title>": true, "<p>plan</p>": false} {
		name := filepath.Join(t.TempDir(), "copy.xml")
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := a.check(name); errors.Is(err, ErrLeak) != leak {
			t.Errorf("%q: %v", content, err)
		}
	}
}
