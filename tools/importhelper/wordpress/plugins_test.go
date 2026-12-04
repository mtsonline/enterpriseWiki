package wordpress

import (
	"archive/zip"
	"encoding/base64"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/plugins/core_html"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/importfile"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/report"
)

// builderPage is a page as a page builder writes it: its layout as
// shortcodes, with a part only members may read.
var builderPage = `[vc_row css=".vc_custom_1{padding:10px}"][vc_column width="1/2"][vc_column_text]

SECRET left text

[/vc_column_text][vc_btn title="SECRET more" link="url:https%3A%2F%2Fold.example.org%2Fsecret-about%2F|title:x"][/vc_column][vc_column width="1/2"][vc_custom_heading text="SECRET heading" font_container="tag:h3|text_align:left"][vc_single_image image="30" img_size="full"][/vc_column][/vc_row]
[vc_row][vc_column][vc_tta_accordion][vc_tta_section title="SECRET first" tab_id="1"][vc_column_text]SECRET panel one[/vc_column_text][/vc_tta_section][vc_tta_section title="SECRET second" tab_id="2"][vc_column_text]SECRET panel two[/vc_column_text][/vc_tta_section][/vc_tta_accordion][vc_raw_html]` +
	base64.StdEncoding.EncodeToString([]byte("%3Cscript%3Esteal()%3C%2Fscript%3E")) + `[/vc_raw_html][vc_toggle title="SECRET question"]SECRET answer[/vc_toggle][vc_separator][/vc_column][/vc_row]
[membership level="2"]SECRET for members only[/membership]
[contact-form-7 id="70" title="SECRET form"]
[toc]
[sourcecode language="php"]<?php echo "SECRET code"; ?>[/sourcecode]`

func pluginWXR() string {
	lang := `<category domain="language" nicename="de">` + cdata("Deutsch") + `</category><category domain="post_translations" nicename="pll_5f3a">` + cdata("pll_5f3a") + `</category>`
	return `<?xml version="1.0" encoding="UTF-8" ?>
<rss version="2.0" xmlns:excerpt="http://wordpress.org/export/1.2/excerpt/" xmlns:content="http://purl.org/rss/1.0/modules/content/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:wp="http://wordpress.org/export/1.2/">
<channel><title>SECRET Site</title><link>https://old.example.org</link><language>de-AT</language><wp:wxr_version>1.2</wp:wxr_version>
<wp:base_site_url>https://old.example.org</wp:base_site_url>
<wp:author><wp:author_id>5</wp:author_id><wp:author_login>` + cdata("secret.editor") + `</wp:author_login><wp:author_email>` + cdata("editor@example.org") + `</wp:author_email><wp:author_display_name>` + cdata("SECRET Editor") + `</wp:author_display_name></wp:author>
` +
		wxrItem("10", "page", "publish", "0", "SECRET About", "secret-about", builderPage, lang+meta("_wpb_vc_js_status", "true")+
			meta("_yoast_wpseo_title", "%%title%% %%sep%% %%sitename%%")+meta("_yoast_wpseo_metadesc", "SECRET description")+meta("_yoast_wpseo_meta-robots-noindex", "1")) +
		wxrItem("11", "page", "publish", "0", "SECRET Members", "secret-members", "SECRET members page", meta("_members_access_role", "subscriber")) +
		wxrItem("12", "page", "publish", "0", "SECRET Open", "secret-open", "SECRET open page", meta("um_content_restriction", `a:2:{s:26:"_um_custom_access_settings";s:1:"0";s:14:"_um_accessible";s:1:"0";}`)) +
		wxrItem("13", "page", "publish", "0", "SECRET Closed", "secret-closed", "SECRET closed page", meta("um_content_restriction", `a:2:{s:26:"_um_custom_access_settings";s:1:"1";s:14:"_um_accessible";s:1:"2";}`)) +
		wxrItem("14", "post", "pitch", "0", "SECRET Pitch", "secret-pitch", "SECRET idea", "") +
		wxrItem("30", "attachment", "inherit", "10", "SECRET photo", "secret-photo", "", "<wp:attachment_url>"+cdata("https://old.example.org/wp-content/uploads/2024/03/secret-photo.jpg")+"</wp:attachment_url>") +
		wxrItem("40", "nav_menu_item", "publish", "0", "SECRET Staff", "40", "", meta("_menu_item_type", "post_type")+meta("_menu_item_object_id", "10")+meta("_nav_menu_role", `a:1:{i:0;s:6:"editor";}`)) +
		wxrItem("50", "tribe_events", "publish", "0", "SECRET Event", "event/secret-event", "SECRET event text",
			meta("_EventStartDateUTC", "2025-05-01 08:00:00")+meta("_EventEndDateUTC", "2025-05-01 10:30:00")+meta("_EventURL", "https://partner.example.org/e")) +
		wxrItem("51", "sfwd-lessons", "publish", "0", "SECRET Lesson", "lessons/secret-lesson", "SECRET paid lesson", "") +
		wxrItem("52", "tablepress_table", "publish", "0", "SECRET Table", "secret-table", `[["SECRET head","B"],["SECRET <strong>cell</strong>","<script>x()</script>2"]]`, meta("_tablepress_table_options", `{"table_head":true}`)) +
		wxrItem("70", "wpcf7_contact_form", "publish", "0", "SECRET form", "secret-form", "[text* your-name]", meta("_mail", "a:1:{s:9:\"recipient\";s:17:\"boss@example.org\";}")) +
		wxrItem("71", "shop_order", "wc-completed", "0", "SECRET Order", "order-71", "", meta("_billing_email", "buyer@example.org")) +
		`</channel></rss>`
}

func buildPlugins(t *testing.T) (*importfile.Manifest, []importfile.Line, string) {
	t.Helper()
	dir := t.TempDir()
	name := filepath.Join(dir, "site.zip")
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for entry, data := range map[string]string{"site.xml": pluginWXR(), "wp-content/uploads/2024/03/secret-photo.jpg": "JPEG"} {
		w, _ := zw.Create(entry)
		_, _ = w.Write([]byte(data))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	e, err := Open(name, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	out := filepath.Join(dir, "out.ewikiimport")
	if _, err := Build(e, out, true); err != nil {
		t.Fatal(err)
	}
	m, lines, _ := readImport(t, out)
	raw, _ := os.ReadFile(out)
	return m, lines, string(raw)
}

// The layout of a page builder becomes blocks of the wiki, and what a
// plugin shows to some people only never arrives for everybody.
func TestPluginContent(t *testing.T) {
	m, lines, raw := buildPlugins(t)
	el, rev := map[string]importfile.Line{}, map[string]importfile.Line{}
	for _, l := range ofKind(lines, "element") {
		el[l.Ref] = l
	}
	for _, l := range ofKind(lines, "revision") {
		rev[l.Element] = l
	}
	body := strings.ReplaceAll(rev["e-10"].Body.Source, "\n", "")
	for _, want := range []string{
		`<div data-macro="grid" data-params="{&#34;desktop&#34;:&#34;2&#34;}"><p>SECRET left text</p>`,
		`data-macro="button" data-params="{&#34;link&#34;:&#34;/.ewiki-import/ref/e-10&#34;,&#34;look&#34;:&#34;primary&#34;,&#34;text&#34;:&#34;SECRET more&#34;}"`,
		`<hr><h3>SECRET heading</h3><figure><img alt="" src="/.ewiki-import/file/f-30"></figure></div>`,
		`<div data-macro="accordion" data-params="{}"><h3>SECRET first</h3>`,
		`<hr><h3>SECRET second</h3>`,
		`data-macro="import-raw-html" data-params="{&#34;html&#34;:&#34;`, `steal()`, `&#34;source&#34;:&#34;shortcode vc_raw_html&#34;}"></div>`,
		`<div data-macro="expand" data-params="{&#34;_import&#34;:{&#34;params&#34;:{&#34;title&#34;:&#34;SECRET question&#34;},&#34;source&#34;:&#34;shortcode vc_toggle&#34;},&#34;title&#34;:&#34;SECRET question&#34;}">SECRET answer</div>`,
		`<div data-macro="divider"`,
		`<div data-macro="toc"`,
		`<pre><code>&lt;?php echo &#34;SECRET code&#34;; ?&gt;</code></pre>`,
		`&#34;source&#34;:&#34;shortcode contact-form-7&#34;`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	// Security: content for members is in a block only editors see
	i := strings.Index(body, "SECRET for members only")
	open := strings.LastIndex(body[:max(i, 0)], "<div data-macro=")
	if i < 0 || open < 0 || !strings.Contains(body[open:i], `import-missing`) || !strings.Contains(body[open:i], `&#34;restricted&#34;:true`) {
		t.Errorf("content for members is not in a restricted block:\n%s", body)
	}
	if strings.Contains(body, "<script") || strings.Contains(body, "[vc_") || strings.Contains(body, "[/vc_") {
		t.Errorf("a script or a shortcode of the builder is left in the page:\n%s", body)
	}
	// the wiki keeps the page as it is
	policy := core_html.Policy()
	extras := regexp.MustCompile(` (rel|target)="[^"]*"`)
	for ref, r := range rev {
		if got := extras.ReplaceAllString(policy.Sanitize(r.Body.Source), ""); r.Body.Format == "html" && got != r.Body.Source {
			t.Errorf("%s: the sanitizer changes the body:\n%s\n%s", ref, r.Body.Source, got)
		}
	}

	// Security: limited by a plugin, a type for some people only, a status
	// of a plugin: all drafts. A limit that is switched off limits nothing.
	for ref, want := range map[string]string{"e-10": "current", "e-11": "draft", "e-12": "current", "e-13": "draft", "e-14": "draft", "e-50": "current", "e-51": "draft", "e-52": "draft"} {
		if el[ref].State != want {
			t.Errorf("%s arrives as %q, want %q", ref, el[ref].State, want)
		}
	}
	if !contains(m.Questions, "protected") {
		t.Errorf("the import is not asked about protected content: %v", m.Questions)
	}
	if el["e-50"].Category != "c-type-tribe_events" || el["e-51"].Category != "c-type-sfwd-lessons" {
		t.Errorf("categories of plugin types: %q %q", el["e-50"].Category, el["e-51"].Category)
	}
	props := func(ref string) string {
		var out []string
		for _, p := range el[ref].Properties {
			out = append(out, p.Name+"="+p.Value)
		}
		return strings.Join(out, ";")
	}
	if got := props("e-10"); got != "noindex=true;seo_description=SECRET description;translation_group=pll_5f3a" {
		t.Errorf("properties of the page: %s", got)
	}
	if got := props("e-50"); got != "event_end=2025-05-01T10:30:00Z;event_start=2025-05-01T08:00:00Z;event_url=https://partner.example.org/e" {
		t.Errorf("properties of the event: %s", got)
	}
	if rev["e-10"].Lang != "de" {
		t.Errorf("language of the page: %q", rev["e-10"].Lang)
	}
	if got := rev["e-52"].Body.Source; got != `<table><thead><tr><th>SECRET head</th><th>B</th></tr></thead><tbody><tr><td>SECRET <strong>cell</strong></td><td>2</td></tr></tbody></table>` {
		t.Errorf("table: %s", got)
	}
	// Security: a menu entry for some roles is no link for everybody;
	// forms with their e-mail settings and orders are never carried over
	if n := len(ofKind(lines, "shortcut")); n != 0 {
		t.Errorf("%d links of the navigation, want none", n)
	}
	reasons := map[string]string{}
	for _, l := range ofKind(lines, "skipped") {
		reasons[l.Source.Kind] = l.Reason
	}
	if !strings.Contains(reasons["wpcf7_contact_form"], "contact-form-7") || !strings.Contains(reasons["shop_order"], "woocommerce") || !strings.Contains(reasons["menu entry"], "limits who sees") {
		t.Errorf("reasons: %v", reasons)
	}
	for _, secret := range []string{"boss@example.org", "buyer@example.org", "SECRET Order", "your-name"} {
		if strings.Contains(raw, secret) {
			t.Errorf("%q is in the import file", secret)
		}
	}
}

// The report names the plugins by their traces and warns where rules on
// who may read are not in the export. It holds no content.
func TestPluginReport(t *testing.T) {
	name := filepath.Join(t.TempDir(), "site.xml")
	if err := os.WriteFile(name, []byte(pluginWXR()), 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := Open(name, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	r, err := Analyze(e)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]map[string]int{}
	for _, p := range r.Plugins {
		found[p.ID] = p.Evidence
	}
	for id, kind := range map[string]string{"js_composer": "shortcodes", "wordpress-seo": "settings", "members": "settings", "ultimate-member": "settings", "paid-memberships-pro": "shortcodes",
		"the-events-calendar": "items", "sfwd-lms": "items", "tablepress": "items", "contact-form-7": "items", "woocommerce": "items", "nav-menu-roles": "settings", "syntaxhighlighter": "shortcodes"} {
		if found[id][kind] == 0 {
			t.Errorf("plugin %s not found by its %s: %v", id, kind, found[id])
		}
	}
	codes := map[string]int{}
	for _, f := range r.Findings {
		codes[f.Code] = f.Count
	}
	if codes["access-rules-not-in-export"] == 0 || codes["restricted-by-plugin"] != 3 || codes["restricted-content"] != 1 || codes["plugin-types-as-drafts"] != 2 || codes["plugin-items-skipped"] != 2 {
		t.Errorf("findings: %v", codes)
	}
	var text strings.Builder
	if err := r.WriteText(&text, "de"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text.String(), "SECRET") || strings.Contains(text.String(), "example.org") {
		t.Errorf("content in the report:\n%s", text.String())
	}
	if !strings.Contains(text.String(), "WPBakery Page Builder (js_composer)") {
		t.Errorf("the report does not list the plugins:\n%s", text.String())
	}
}

// The catalogue is consistent: every block the mapping builds exists in
// the wiki, and no trace is so short that it matches by accident.
func TestPluginCatalogue(t *testing.T) {
	f, err := LoadPlugins()
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Plugins) < 150 {
		t.Errorf("only %d plugins in the catalogue", len(f.Plugins))
	}
	name := regexp.MustCompile(`^[A-Za-z0-9_-]{2,40}\*?$`)
	for _, p := range f.Plugins {
		for _, list := range [][]string{p.Signs.Shortcodes, p.Signs.Types, p.Signs.Taxonomies, p.ContentTypes, p.DraftTypes, p.RestrictMeta} {
			for _, s := range list {
				if !name.MatchString(s) {
					t.Errorf("%s: %q is no name", p.ID, s)
				}
			}
		}
		for _, s := range append(append([]string{}, p.Signs.Meta...), p.Signs.Blocks...) {
			if len(s) < 3 {
				t.Errorf("%s: the prefix %q is too short", p.ID, s)
			}
		}
		for _, s := range append(append([]string{}, p.ContentTypes...), p.DraftTypes...) {
			if !contains(p.Signs.Types, s) {
				t.Errorf("%s: %q becomes an element but is no type of the plugin", p.ID, s)
			}
		}
	}
}

// The anonymized copy of an export with traces of plugins holds none of
// its content, and its report names the same plugins.
func TestPluginAnonymizedCopy(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "site.xml")
	if err := os.WriteFile(name, []byte(pluginWXR()), 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := Open(name, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	want, err := Analyze(e)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "copy.xml")
	if _, err := Anonymize(e, out, AnonymizeOptions{}); err != nil {
		t.Fatal(err)
	}
	_ = e.Close()
	data, _ := os.ReadFile(out)
	for _, bad := range []string{"SECRET", "secret", "boss@", "buyer@", "partner", "steal", "2025-05-01", "subscriber", "pll_5f3a"} {
		if i := strings.Index(string(data), bad); i >= 0 {
			t.Errorf("%q survived: …%s…", bad, string(data)[max(0, i-80):min(len(data), i+40)])
		}
	}
	c, err := Open(out, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	got, err := Analyze(c)
	if err != nil {
		t.Fatal(err)
	}
	ids := func(r []report.Plugin) string {
		var out []string
		for _, p := range r {
			out = append(out, p.ID)
		}
		return strings.Join(out, ",")
	}
	if ids(got.Plugins) != ids(want.Plugins) {
		t.Errorf("plugins of the copy:\n%s\nof the original:\n%s", ids(got.Plugins), ids(want.Plugins))
	}
	names := func(r []report.Macro) string {
		var out []string
		for _, m := range r {
			out = append(out, m.Name)
		}
		return strings.Join(out, " ")
	}
	if names(got.Macros) != names(want.Macros) {
		t.Errorf("blocks and shortcodes of the copy:\n%s\nof the original:\n%s", names(got.Macros), names(want.Macros))
	}
}
