package wordpress

import (
	"archive/zip"
	"encoding/base64"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/plugins/content_forms"
	"github.com/mtsonline/enterprisewiki/plugins/core_html"
	"github.com/mtsonline/enterprisewiki/internal/importfile"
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

const contactTemplate = `<p>SECRET intro</p>
<label> SECRET your name
    [text* your-name autocomplete:name placeholder "SECRET hint"] </label>

<label> SECRET mail [email* your-email default:user_email] </label>
<label> SECRET topic [select topic default:2 "SECRET A|a" "SECRET B|b"] </label>
[checkbox extras "SECRET one" "SECRET two"]
<label> SECRET age [number age min:18 max:99] </label>
<label> SECRET file [file cv limit:2mb filetypes:pdf|docx] </label>
[acceptance terms] SECRET I agree to the <a href="/privacy">terms</a> [/acceptance]
[quiz q "1+1=?|2"]
[dynamictext dyn "CF7_URL"]
[submit "SECRET send"]`

const listFormJSON = `{"fields":{"3":{"id":"3","type":"name","label":"SECRET Name","required":"1"},"1":{"id":"1","type":"radio","label":"SECRET Choice",
"choices":{"2":{"label":"SECRET yes","value":"","default":"1"},"1":{"label":"SECRET no","value":""}}},"5":{"id":"5","type":"date-time","label":"SECRET When","format":"date"},
"6":{"id":"6","type":"payment-single","label":"SECRET Pay"},"7":{"id":"7","type":"captcha","label":"x"}},
"settings":{"form_title":"SECRET survey","notifications":{"1":{"email":"{admin_email}","subject":"SECRET new entry"}}}}`

// layoutJSON is the layout of a page as the page builder stores it.
const layoutJSON = `[{"id":"a1","elType":"section","settings":[],"elements":[
{"id":"b1","elType":"column","settings":{"_column_size":50},"elements":[
 {"id":"c1","elType":"widget","widgetType":"heading","settings":{"title":"SECRET layout heading","header_size":"h3","link":{"url":"https://old.example.org/secret-about/"}},"elements":[]},
 {"id":"c2","elType":"widget","widgetType":"text-editor","settings":{"editor":"<p>SECRET layout text</p>"},"elements":[]}]},
{"id":"b2","elType":"column","settings":{"_column_size":50},"elements":[
 {"id":"c3","elType":"widget","widgetType":"image","settings":{"image":{"id":30,"url":"https://old.example.org/wp-content/uploads/2024/03/secret-photo.jpg"},"caption":"SECRET caption"},"elements":[]},
 {"id":"c4","elType":"widget","widgetType":"button","settings":{"text":"SECRET go","link":{"url":"https://partner.example.org/x"}},"elements":[]}]}]},
{"id":"a2","elType":"container","settings":{"flex_direction":"column"},"elements":[
 {"id":"c5","elType":"widget","widgetType":"accordion","settings":{"tabs":[{"tab_title":"SECRET q1","tab_content":"<p>SECRET a1</p>"},{"tab_title":"SECRET q2","tab_content":"<p>SECRET a2</p>"}]},"elements":[]},
 {"id":"c6","elType":"widget","widgetType":"counter","settings":{"ending_number":1234,"title":"SECRET customers","suffix":"+"},"elements":[]},
 {"id":"c7","elType":"widget","widgetType":"html","settings":{"html":"<script>steal()</script>"},"elements":[]},
 {"id":"c8","elType":"widget","widgetType":"form","settings":{"form_name":"SECRET contact","email_to":"boss@example.org","webhooks":"https://hooks.example.org/SECRETHOOK","mailchimp_api_key":"SECRETKEY-us1","submit_actions":["email","webhook"],"form_fields":[{"custom_id":"name","field_type":"text","field_label":"SECRET label","required":"true"},{"custom_id":"topic","field_type":"select","field_label":"SECRET topic","field_options":"SECRET one|1\nSECRET two|2"},{"custom_id":"ok","field_type":"acceptance","field_label":"x","acceptance_text":"SECRET agree"},{"custom_id":"bot","field_type":"honeypot"}]},"elements":[]},
 {"id":"c9","elType":"widget","widgetType":"posts","settings":{"posts_per_page":6,"license_key":"SECRETLICENSE"},"elements":[]}]}]`

// fieldDef is the definition of a custom field as the export holds it.
func fieldDef(id, key, typ string) string {
	return wxrItem(id, "acf-field", "publish", "0", "SECRET label", key, `a:2:{s:4:"type";s:`+strconv.Itoa(len(typ))+`:"`+typ+`";s:8:"required";i:0;}`, "")
}

// libraryBlocks is a page built with the blocks of a block library.
const libraryBlocks = `<!-- wp:kadence/rowlayout {"uniqueID":"1_a","columns":2} -->
<div class="kb-row-layout-wrap"><div class="kt-row-column-wrap"><!-- wp:kadence/column {"uniqueID":"1_b"} -->
<div class="wp-block-kadence-column"><div class="kt-inside-inner-col"><!-- wp:kadence/advancedheading {"uniqueID":"1_c"} -->
<h2 class="kt-adv-heading1_c">SECRET library heading</h2>
<!-- /wp:kadence/advancedheading -->

<!-- wp:kadence/rowlayout {"uniqueID":"1_x","columns":2} -->
<div class="kb-row-layout-wrap"><div class="kt-row-column-wrap"><!-- wp:kadence/column {"uniqueID":"1_y"} -->
<div class="wp-block-kadence-column"><div class="kt-inside-inner-col"><!-- wp:paragraph --><p>SECRET inner one</p><!-- /wp:paragraph --></div></div>
<!-- /wp:kadence/column -->
<!-- wp:kadence/column {"uniqueID":"1_z"} -->
<div class="wp-block-kadence-column"><div class="kt-inside-inner-col"><!-- wp:paragraph --><p>SECRET inner two</p><!-- /wp:paragraph --></div></div>
<!-- /wp:kadence/column --></div></div>
<!-- /wp:kadence/rowlayout --></div></div>
<!-- /wp:kadence/column -->

<!-- wp:kadence/column {"uniqueID":"1_d"} -->
<div class="wp-block-kadence-column"><div class="kt-inside-inner-col"><!-- wp:kadence/advancedbtn {"uniqueID":"1_e"} -->
<div class="wp-block-kadence-advancedbtn"><!-- wp:kadence/singlebtn {"uniqueID":"1_f","text":"x"} --><a class="kb-button" href="https://old.example.org/secret-about/"><span class="kt-btn-inner-text">SECRET press</span></a><!-- /wp:kadence/singlebtn --></div>
<!-- /wp:kadence/advancedbtn --></div></div>
<!-- /wp:kadence/column --></div></div>
<!-- /wp:kadence/rowlayout -->

<!-- wp:kadence/accordion {"uniqueID":"1_g"} -->
<div class="wp-block-kadence-accordion"><div class="kt-accordion-wrap"><!-- wp:kadence/pane {"uniqueID":"1_h"} -->
<div class="kt-accordion-pane"><div class="kt-accordion-header-wrap"><button class="kt-blocks-accordion-header"><span class="kt-blocks-accordion-title">SECRET pane title</span></button></div><div class="kt-accordion-panel"><div class="kt-accordion-panel-inner"><!-- wp:paragraph --><p>SECRET pane text</p><!-- /wp:paragraph --></div></div></div>
<!-- /wp:kadence/pane --></div></div>
<!-- /wp:kadence/accordion -->

<!-- wp:kadence/spacer {"uniqueID":"1_i"} --><div class="wp-block-kadence-spacer"></div><!-- /wp:kadence/spacer -->

<!-- wp:uagb/forms {"block_id":"f1","afterSubmitToEmail":"boss@example.org","reCaptchaSecretKeyV2":"SECRETCAPTCHA"} -->
<div class="wp-block-uagb-forms"><form><input type="text" name="n"/></form></div>
<!-- /wp:uagb/forms -->`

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
		wxrItem("16", "page", "publish", "0", "SECRET Built", "secret-built", "SECRET plain copy", meta("_elementor_edit_mode", "builder")+meta("_elementor_data", layoutJSON)) +
		wxrItem("17", "page", "publish", "0", "SECRET Fields", "secret-fields", "SECRET fields page",
			meta("subtitle", "SECRET <b>subtitle</b>")+meta("_subtitle", "field_aaaa1111")+meta("intro", "<p>SECRET intro text</p>")+meta("_intro", "field_aaaa2222")+
				meta("photo", "30")+meta("_photo", "field_aaaa3333")+meta("related", "10")+meta("_related", "field_aaaa4444")+meta("day", "20250501")+meta("_day", "field_aaaa5555")+
				meta("pin", "SECRET1234")+meta("_pin", "field_aaaa6666")+meta("tags_list", `a:1:{i:0;s:1:"x";}`)+meta("_tags_list", "field_aaaa7777")+
				meta("rows", "2")+meta("_rows", "field_aaaa8888")+meta("rows_0_name", "SECRET row")+meta("_rows_0_name", "field_aaaa9999")+meta("plain_meta", "SECRET not a field")) +
		fieldDef("81", "field_aaaa2222", "wysiwyg") + fieldDef("82", "field_aaaa3333", "image") + fieldDef("83", "field_aaaa4444", "post_object") +
		fieldDef("84", "field_aaaa5555", "date_picker") + fieldDef("85", "field_aaaa6666", "password") + fieldDef("86", "field_aaaa8888", "repeater") +
		wxrItem("18", "page", "publish", "0", "SECRET Blocks", "secret-blocks", libraryBlocks, "") +
		wxrItem("14", "post", "pitch", "0", "SECRET Pitch", "secret-pitch", "SECRET idea", "") +
		wxrItem("30", "attachment", "inherit", "10", "SECRET photo", "secret-photo", "", "<wp:attachment_url>"+cdata("https://old.example.org/wp-content/uploads/2024/03/secret-photo.jpg")+"</wp:attachment_url>") +
		wxrItem("40", "nav_menu_item", "publish", "0", "SECRET Staff", "40", "", meta("_menu_item_type", "post_type")+meta("_menu_item_object_id", "10")+meta("_nav_menu_role", `a:1:{i:0;s:6:"editor";}`)) +
		wxrItem("50", "tribe_events", "publish", "0", "SECRET Event", "event/secret-event", "SECRET event text",
			meta("_EventStartDateUTC", "2025-05-01 08:00:00")+meta("_EventEndDateUTC", "2025-05-01 10:30:00")+meta("_EventURL", "https://partner.example.org/e")) +
		wxrItem("51", "sfwd-lessons", "publish", "0", "SECRET Lesson", "lessons/secret-lesson", "SECRET paid lesson", "") +
		wxrItem("52", "tablepress_table", "publish", "0", "SECRET Table", "secret-table", `[["SECRET head","B"],["SECRET <strong>cell</strong>","<script>x()</script>2"]]`, meta("_tablepress_table_options", `{"table_head":true}`)) +
		wxrItem("70", "wpcf7_contact_form", "publish", "0", "SECRET form", "secret-form", "", meta("_form", contactTemplate)+meta("_hash", "0123456789abcdef")+
			meta("_mail", `a:3:{s:6:"active";b:1;s:7:"subject";s:14:"SECRET subject";s:9:"recipient";s:16:"boss@example.org";}`)+
			meta("_mail_2", `a:1:{s:9:"recipient";s:12:"[your-email]";}`)) +
		wxrItem("72", "wpcf7_contact_form", "publish", "0", "SECRET unused", "secret-unused", "", meta("_form", "[text nick]")+meta("_mail", `a:1:{s:9:"recipient";s:19:"[_site_admin_email]";}`)) +
		wxrItem("73", "wpforms", "publish", "0", "SECRET survey", "secret-survey", listFormJSON, "") +
		wxrItem("15", "page", "publish", "0", "SECRET Survey page", "secret-survey-page", `<!-- wp:wpforms/form-selector {"formId":"73"} /-->`, "") +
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
	body := strings.ReplaceAll(importfile.Shown(rev["e-10"].Body), "\n", "")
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
		`<pre data-lang="php"><code>&lt;?php echo &#34;SECRET code&#34;; ?&gt;</code></pre>`,
		`&#34;complete&#34;:false,&#34;form&#34;:&#34;/.ewiki-import/ref/e-70&#34;,&#34;params&#34;:{&#34;id&#34;:&#34;70&#34;,&#34;title&#34;:&#34;SECRET form&#34;},&#34;source&#34;:&#34;shortcode contact-form-7&#34;}"><a href="/.ewiki-import/ref/e-70">SECRET form</a></div>`,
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
		if got := extras.ReplaceAllString(policy.Sanitize(importfile.Shown(r.Body)), ""); r.Body.Format == "html" && got != importfile.Shown(r.Body) {
			t.Errorf("%s: the sanitizer changes the body:\n%s\n%s", ref, importfile.Shown(r.Body), got)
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
	if got := importfile.Shown(rev["e-52"].Body); got != `<table><thead><tr><th>SECRET head</th><th>B</th></tr></thead><tbody><tr><td>SECRET <strong>cell</strong></td><td>2</td></tr></tbody></table>` {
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
	if reasons["wpcf7_contact_form"] != "" || !strings.Contains(reasons["shop_order"], "woocommerce") || !strings.Contains(reasons["menu entry"], "limits who sees") {
		t.Errorf("reasons: %v", reasons)
	}
	for _, secret := range []string{"buyer@example.org", "SECRET Order", "[your-email]", "_site_admin_email", "admin_email", "SECRET send"} {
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
	if found["wpforms-lite"]["items"] == 0 {
		t.Errorf("the second form plugin is not found: %v", found)
	}
	for id, kind := range map[string]string{"elementor": "widgets", "js_composer": "shortcodes", "wordpress-seo": "settings", "members": "settings", "ultimate-member": "settings", "paid-memberships-pro": "shortcodes",
		"the-events-calendar": "items", "sfwd-lms": "items", "tablepress": "items", "contact-form-7": "items", "woocommerce": "items", "nav-menu-roles": "settings", "syntaxhighlighter": "shortcodes"} {
		if found[id][kind] == 0 {
			t.Errorf("plugin %s not found by its %s: %v", id, kind, found[id])
		}
	}
	codes := map[string]int{}
	for _, f := range r.Findings {
		codes[f.Code] = f.Count
	}
	if codes["access-rules-not-in-export"] == 0 || codes["restricted-by-plugin"] != 3 || codes["restricted-content"] != 1 || codes["plugin-types-as-drafts"] != 2 || codes["plugin-items-skipped"] != 10 || codes["custom-fields"] != 9 {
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
	count := func(r *report.Report, code string) int {
		for _, f := range r.Findings {
			if f.Code == code {
				return f.Count
			}
		}
		return 0
	}
	if count(got, "custom-fields") != count(want, "custom-fields") {
		t.Errorf("custom fields of the copy: %d, of the original: %d", count(got, "custom-fields"), count(want, "custom-fields"))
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

// The forms of the two form plugins whose forms are in the export become
// form elements the wiki accepts.
func TestPluginForms(t *testing.T) {
	m, lines, _ := buildPlugins(t)
	el, config := map[string]importfile.Line{}, map[string]string{}
	for _, l := range ofKind(lines, "element") {
		el[l.Ref] = l
	}
	for _, l := range ofKind(lines, "revision") {
		if l.Body.Format == "config" {
			config[l.Element] = importfile.Shown(l.Body)
		}
	}
	for ref, c := range config {
		if f, err := content_forms.Decode([]byte(c)); err != nil {
			t.Errorf("%s: the forms element of the wiki cannot read the settings: %v", ref, err)
		} else if err := f.Validate(); err != nil {
			t.Errorf("%s: the forms element of the wiki refuses the settings: %v\n%s", ref, err, c)
		}
	}
	for _, want := range []string{
		`{"id":"text","type":"paragraph","label":"SECRET intro"}`,
		`{"id":"your_name","type":"text","label":"SECRET your name","required":true,"placeholder":"SECRET hint"}`,
		`{"id":"your_email","type":"email","label":"SECRET mail","required":true,"prefill":"user.email"}`,
		`{"id":"topic","type":"select","label":"SECRET topic","default":"b","options":[{"value":"a","label":"SECRET A"},{"value":"b","label":"SECRET B"}]}`,
		`{"id":"extras","type":"checkboxes","label":"extras","options":[{"value":"SECRET one","label":"SECRET one"},{"value":"SECRET two","label":"SECRET two"}]}`,
		`{"id":"age","type":"number","label":"SECRET age","min":18,"max":99}`,
		`{"id":"cv","type":"file","label":"SECRET file","accept":[".pdf",".docx"],"max_size_mb":2}`,
		`{"id":"terms","type":"consent","label":"SECRET I agree to the terms","required":true}`,
		`"targets":{"email":[{"body":"{{all}}","subject":"SECRET subject","to":"boss@example.org"}],"store":true}`,
	} {
		if !strings.Contains(config["e-70"], want) {
			t.Errorf("the form lacks %s\n%s", want, config["e-70"])
		}
	}
	for _, bad := range []string{"quiz", "1+1", "dyn", "CF7_URL", "submit"} {
		if strings.Contains(config["e-70"], bad) {
			t.Errorf("%q is in the form: %s", bad, config["e-70"])
		}
	}
	// Security: a placeholder as recipient is no e-mail target, and a form
	// no page shows arrives as a draft
	if strings.Contains(config["e-72"], "email") || strings.Contains(config["e-73"], "email") {
		t.Errorf("an e-mail target from a placeholder: %s %s", config["e-72"], config["e-73"])
	}
	if el["e-70"].State != "current" || el["e-72"].State != "draft" || el["e-73"].State != "current" || el["e-70"].Type != "content.forms" || el["e-70"].Category != "c-forms" {
		t.Errorf("forms: %q %q %q %q %q", el["e-70"].State, el["e-72"].State, el["e-73"].State, el["e-70"].Type, el["e-70"].Category)
	}
	if !contains(m.Questions, "form_mail") || !contains(m.Needs, "type:content.forms") {
		t.Errorf("questions %v needs %v", m.Questions, m.Needs)
	}
	if want := `{"fields":[{"id":"secret_name","type":"text","label":"SECRET Name","required":true},` +
		`{"id":"secret_choice","type":"radio","label":"SECRET Choice","default":"SECRET yes","options":[{"value":"SECRET yes","label":"SECRET yes"},{"value":"SECRET no","label":"SECRET no"}]},` +
		`{"id":"secret_when","type":"date","label":"SECRET When"}],"targets":{"store":true}}`; config["e-73"] != want {
		t.Errorf("form from a list of fields:\n%s\nwant\n%s", config["e-73"], want)
	}
}

// The layout a page builder keeps in a setting of the post becomes blocks
// of the wiki; what the conversion does not know is shown to editors
// only, and no key of a service travels with it.
func TestPluginLayout(t *testing.T) {
	_, lines, raw := buildPlugins(t)
	body := ""
	for _, l := range ofKind(lines, "revision") {
		if l.Element == "e-16" {
			body = importfile.Shown(l.Body)
		}
	}
	for _, want := range []string{
		`<div data-macro="grid" data-params="{&#34;desktop&#34;:&#34;2&#34;}"><h3><a href="/.ewiki-import/ref/e-10">SECRET layout heading</a></h3><p>SECRET layout text</p><hr><figure><img alt="" src="/.ewiki-import/file/f-30"><figcaption>SECRET caption</figcaption></figure><div data-macro="button" data-params="{&#34;link&#34;:&#34;https://partner.example.org/x&#34;,&#34;look&#34;:&#34;primary&#34;,&#34;text&#34;:&#34;SECRET go&#34;}"></div></div>`,
		`<div data-macro="accordion" data-params="{}"><h3>SECRET q1</h3><p>SECRET a1</p><hr><h3>SECRET q2</h3><p>SECRET a2</p></div>`,
		`<div data-macro="counter" data-params="{&#34;label&#34;:&#34;SECRET customers&#34;,&#34;suffix&#34;:&#34;+&#34;,&#34;value&#34;:&#34;1234&#34;}"></div>`,
		`data-macro="import-raw-html"`,
		`data-params="{&#34;complete&#34;:false,&#34;form&#34;:&#34;/.ewiki-import/ref/e-16-c8&#34;,&#34;source&#34;:&#34;widget form&#34;}"><a href="/.ewiki-import/ref/e-16-c8">SECRET contact</a></div>`,
		`data-params="{&#34;params&#34;:{&#34;posts_per_page&#34;:6},&#34;restricted&#34;:true,&#34;source&#34;:&#34;widget posts&#34;}"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %s\n%s", want, body)
		}
	}
	if strings.Contains(body, "plain copy") || strings.Contains(body, "<script") {
		t.Errorf("the plain copy or a script is in the page: %s", body)
	}
	// Security: keys and addresses of services never travel
	config, state := "", ""
	for _, l := range lines {
		if l.Kind == "revision" && l.Element == "e-16-c8" {
			config = importfile.Shown(l.Body)
		}
		if l.Kind == "element" && l.Ref == "e-16-c8" {
			state = l.State + " " + l.Type + " " + l.Category
		}
	}
	if want := `{"fields":[{"id":"name","type":"text","label":"SECRET label","required":true},` +
		`{"id":"topic","type":"select","label":"SECRET topic","options":[{"value":"1","label":"SECRET one"},{"value":"2","label":"SECRET two"}]},` +
		`{"id":"ok","type":"consent","label":"SECRET agree"}],"targets":{"email":[{"body":"{{all}}","subject":"SECRET contact","to":"boss@example.org"}],"store":true}}`; config != want {
		t.Errorf("form of the widget:\n%s\nwant\n%s", config, want)
	}
	if f, err := content_forms.Decode([]byte(config)); err != nil {
		t.Errorf("the forms element of the wiki cannot read the settings: %v", err)
	} else if err := f.Validate(); err != nil {
		t.Errorf("the forms element of the wiki refuses the settings: %v", err)
	}
	if state != "current content.forms c-forms" {
		t.Errorf("form element: %q", state)
	}
	for _, secret := range []string{"SECRETKEY", "SECRETHOOK", "SECRETLICENSE", "mailchimp_api_key", "webhooks", "license_key"} {
		if strings.Contains(raw, secret) {
			t.Errorf("%q is in the import file", secret)
		}
	}
	if got := regexp.MustCompile(` (rel|target)="[^"]*"`).ReplaceAllString(core_html.Policy().Sanitize(body), ""); got != body {
		t.Errorf("the sanitizer changes the page:\n%s\n%s", body, got)
	}
}

// Custom fields arrive as hidden properties; a password never does.
func TestPluginCustomFields(t *testing.T) {
	m, lines, raw := buildPlugins(t)
	var got []string
	for _, l := range ofKind(lines, "element") {
		if l.Ref != "e-17" {
			continue
		}
		for _, p := range l.Properties {
			if p.Group != "custom fields" || !p.Hidden {
				t.Errorf("property %s: group %q, hidden %v", p.Name, p.Group, p.Hidden)
			}
			got = append(got, p.Name+"="+p.Value)
		}
	}
	want := `day=2025-05-01;intro=<p>SECRET intro text</p>;photo=<a href="/.ewiki-import/file/f-30">SECRET photo</a>;` +
		`related=<a href="/.ewiki-import/ref/e-10">SECRET About</a>;rows_0_name=SECRET row;subtitle=SECRET &lt;b&gt;subtitle&lt;/b&gt;`
	if strings.Join(got, ";") != want {
		t.Errorf("properties:\n%s\nwant\n%s", strings.Join(got, ";"), want)
	}
	if strings.Contains(raw, "SECRET1234") || strings.Contains(raw, "SECRET not a field") {
		t.Error("a password or a setting that is no custom field is in the import file")
	}
	if !contains(m.Questions, "custom_fields") {
		t.Errorf("the import is not asked about custom fields: %v", m.Questions)
	}
}

// The blocks of a block library become blocks of the wiki: rows with
// columns (also one inside another), buttons, panels with their titles.
func TestPluginLibraryBlocks(t *testing.T) {
	_, lines, raw := buildPlugins(t)
	body := ""
	for _, l := range ofKind(lines, "revision") {
		if l.Element == "e-18" {
			body = strings.ReplaceAll(importfile.Shown(l.Body), "\n", "")
		}
	}
	for _, want := range []string{
		// a grid inside a part of a grid has no place: the outer row is
		// written one column after another, the inner row stays a grid
		`<h2>SECRET library heading</h2><div data-macro="grid" data-params="{&#34;desktop&#34;:&#34;2&#34;}"><p>SECRET inner one</p><hr><p>SECRET inner two</p></div><div data-macro="button" data-params="{&#34;link&#34;:&#34;/.ewiki-import/ref/e-10&#34;,&#34;look&#34;:&#34;primary&#34;,&#34;text&#34;:&#34;SECRET press&#34;}"></div>`,
		`<h3>SECRET pane title</h3><p>SECRET pane text</p>`,
		`&#34;afterSubmitToEmail&#34;:&#34;boss@example.org&#34;`, `&#34;restricted&#34;:true,&#34;source&#34;:&#34;block uagb/forms&#34;`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	if strings.Contains(raw, "SECRETCAPTCHA") || strings.Contains(body, "<form") || strings.Contains(body, "<input") {
		t.Errorf("a secret or a form control is in the page: %s", body)
	}
	if got := regexp.MustCompile(` (rel|target)="[^"]*"`).ReplaceAllString(core_html.Policy().Sanitize(body), ""); got != body {
		t.Errorf("the sanitizer changes the page:\n%s\n%s", body, got)
	}
	if t.Failed() {
		t.Log(body)
	}
}
