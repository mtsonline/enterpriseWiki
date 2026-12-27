package confluence

import (
	"archive/zip"
	"bufio"
	"encoding/json"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/importfile"
	"github.com/mtsonline/enterprisewiki/plugins/core_html"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/capabilities"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/htmltidy"
)

// fakeResolver resolves every target, so that the test sees the addresses
// the conversion writes.
type fakeResolver struct{}

func (fakeResolver) page(_, title string) string {
	if title == "outside" {
		return ""
	}
	return "e-1"
}
func (fakeResolver) post(_, _ string) string { return "e-2" }
func (fakeResolver) statusColours(id, text string) (string, string, bool) {
	if id == "9" || text == "Coloured" {
		return "#36B37E", "#ffffff", false
	}
	return "", "", false
}
func (fakeResolver) byID(id string) string {
	if id == "77" {
		return "e-77"
	}
	return ""
}
func (fakeResolver) blog(space string) string {
	switch space {
	case "OTHER":
		return "c-b2"
	case "GONE":
		return ""
	}
	return "c-b1"
}
func (fakeResolver) file(page, _ string) string {
	if page != "" {
		return "f-other"
	}
	return "f-1"
}
func (fakeResolver) user(_, _ string) string { return "u-1" }
func (fakeResolver) space(key string) string {
	switch key {
	case "OTHER":
		return "c-s2"
	case "GONE":
		return ""
	}
	return "c-s1"
}
func (fakeResolver) categoryOf(_, _ string) string { return "c-p1" }
func (fakeResolver) ownCategory(ref string) string {
	if ref == "e-77" {
		return "c-p77"
	}
	return ""
}
func (fakeResolver) categoryIn(_ string) string { return "c-p9" }
func (fakeResolver) parentCategory() string     { return "c-p0" }
func (fakeResolver) current() string            { return "e-1" }
func (fakeResolver) currentSpace() string       { return "KEY" }
func (fakeResolver) spaceKeys() []string        { return []string{"KEY", "OTHER"} }

func testConverter(t *testing.T) *converter {
	t.Helper()
	wiki, err := capabilities.Load()
	if err != nil {
		t.Fatal(err)
	}
	mapping, err := LoadMapping()
	if err != nil {
		t.Fatal(err)
	}
	return newConverter(wiki, mapping, fakeResolver{})
}

// sanitizerBody uses everything the conversion can write.
const sanitizerBody = `<h1 style="text-align: center">Title &amp; "more" 'here'</h1>` +
	`<p style="margin-left: 30px">Text <strong>bold</strong> <em>em</em> <u>u</u> <s>s</s> <sub>1</sub> <sup>2</sup> <code>c</code> <span style="color: rgb(255,0,0)">red</span><br/>next</p>` +
	`<ul><li>a<ul><li>b</li></ul></li></ul><ol><li>1</li></ol><blockquote><p>q</p></blockquote><hr/>` +
	`<table><colgroup><col style="width: 120px"/><col style="width: 33.5%"/></colgroup><tbody><tr><th colspan="2" style="text-align: right">h</th></tr>` +
	`<tr><td rowspan="1" data-highlight-colour="red" style="text-align: center; width: 40px">c</td><td>d</td></tr></tbody></table>` +
	`<p><a href="https://example.com/a?b=c&amp;d=e">link</a> <a href="javascript:alert(1)">bad</a> <a href="#anchor">in page</a>` +
	`<ac:link ac:anchor="part"><ri:page ri:content-title="Other"/><ac:plain-text-link-body><![CDATA[to <page>]]></ac:plain-text-link-body></ac:link>` +
	`<ac:link><ri:page ri:content-title="outside"/></ac:link><ac:link><ri:user ri:userkey="k"/></ac:link>` +
	`<ac:link><ri:attachment ri:filename="a b.pdf"/></ac:link><ac:link ac:anchor="top"/>` +
	`<ac:image ac:width="200" ac:alt="An image" ac:title="t"><ri:attachment ri:filename="i.png"/></ac:image>` +
	`<ac:image><ri:url ri:value="https://example.com/i.png"/><ac:caption><p>caption</p></ac:caption></ac:image>` +
	`<ac:emoticon ac:name="tick"/><time datetime="2026-12-03"/><ac:inline-comment-marker ac:ref="abc">marked</ac:inline-comment-marker></p>` +
	`<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>complete</ac:task-status><ac:task-body>done <strong>x</strong></ac:task-body></ac:task>` +
	`<ac:task><ac:task-status>incomplete</ac:task-status><ac:task-body>open</ac:task-body></ac:task></ac:task-list>` +
	`<ac:layout><ac:layout-section ac:type="two_equal"><ac:layout-cell><p>left</p></ac:layout-cell><ac:layout-cell><p>right</p></ac:layout-cell></ac:layout-section></ac:layout>` +
	`<ac:structured-macro ac:name="info"><ac:parameter ac:name="title">T "q"</ac:parameter><ac:parameter ac:name="icon">false</ac:parameter><ac:rich-text-body><p>in</p></ac:rich-text-body></ac:structured-macro>` +
	`<ac:structured-macro ac:name="panel"><ac:parameter ac:name="bgColor">#fff</ac:parameter><ac:rich-text-body><p>in</p></ac:rich-text-body></ac:structured-macro>` +
	`<ac:structured-macro ac:name="code"><ac:parameter ac:name="language">Go</ac:parameter><ac:plain-text-body><![CDATA[if a < b && c > d { "x" }]]></ac:plain-text-body></ac:structured-macro>` +
	`<ac:structured-macro ac:name="noformat"><ac:plain-text-body><![CDATA[plain <b>]]></ac:plain-text-body></ac:structured-macro>` +
	`<ac:structured-macro ac:name="html"><ac:plain-text-body><![CDATA[<script>alert(1)</script><b onclick="x()">raw</b>]]></ac:plain-text-body></ac:structured-macro>` +
	`<ac:structured-macro ac:name="section"><ac:rich-text-body><ac:structured-macro ac:name="column"><ac:parameter ac:name="width">30%</ac:parameter><ac:rich-text-body><p>one</p></ac:rich-text-body></ac:structured-macro>` +
	`<ac:structured-macro ac:name="column"><ac:rich-text-body><p>two</p></ac:rich-text-body></ac:structured-macro></ac:rich-text-body></ac:structured-macro>` +
	`<ac:structured-macro ac:name="children"><ac:parameter ac:name="depth">2</ac:parameter></ac:structured-macro>` +
	`<ac:structured-macro ac:name="toc"><ac:parameter ac:name="maxLevel">3</ac:parameter></ac:structured-macro>` +
	`<p><ac:structured-macro ac:name="status"><ac:parameter ac:name="title">OK</ac:parameter><ac:parameter ac:name="colour">Green</ac:parameter></ac:structured-macro></p>` +
	`<ac:structured-macro ac:name="no-such-macro"><ac:parameter ac:name="p"><ac:link><ri:page ri:content-title="Other"/></ac:link></ac:parameter><ac:rich-text-body><p>kept <em>text</em></p></ac:rich-text-body></ac:structured-macro>` +
	`<ac:structured-macro ac:name="deck"><ac:rich-text-body><ac:structured-macro ac:name="card"><ac:parameter ac:name="label">One &lt;1&gt;</ac:parameter><ac:rich-text-body><p>a</p></ac:rich-text-body></ac:structured-macro>` +
	`<ac:structured-macro ac:name="card"><ac:parameter ac:name="label">Two</ac:parameter><ac:rich-text-body><p>b</p></ac:rich-text-body></ac:structured-macro></ac:rich-text-body></ac:structured-macro>` +
	`<ac:structured-macro ac:name="drawio"><ac:parameter ac:name="diagramName">plan</ac:parameter></ac:structured-macro>` +
	`<ac:structured-macro ac:name="show-if"><ac:rich-text-body><p>some</p></ac:rich-text-body></ac:structured-macro>` +
	`<ac:structured-macro ac:name="highlight"><ac:rich-text-body>marked</ac:rich-text-body></ac:structured-macro>` +
	`<ac:structured-macro ac:name="table"><ac:rich-text-body><ac:structured-macro ac:name="tr"><ac:rich-text-body><ac:structured-macro ac:name="td"><ac:rich-text-body>cell</ac:rich-text-body></ac:structured-macro></ac:rich-text-body></ac:structured-macro></ac:rich-text-body></ac:structured-macro>` +
	`<ac:structured-macro ac:name="mathblock"><ac:plain-text-body><![CDATA[a < b]]></ac:plain-text-body></ac:structured-macro>` +
	`<p><span style="background-color: rgb(255,255,0)">yellow</span></p>` +
	`<unknownelement attr="v">kept too</unknownelement><center>centered</center><font color="red">f</font>` +
	`<ac:adf-extension><ac:adf-node type="panel"><ac:adf-content><p>adf</p></ac:adf-content></ac:adf-node><ac:adf-fallback><div><p>fallback</p></div></ac:adf-fallback></ac:adf-extension>`

// linkExtras are the attributes the sanitizer adds to every link.
var linkExtras = strings.NewReplacer(` rel="nofollow noreferrer noopener"`, "", ` rel="nofollow noreferrer"`, "", ` target="_blank"`, "")

func sanitize(policy interface{ Sanitize(string) string }, s string) string {
	return linkExtras.Replace(policy.Sanitize(s))
}

// The conversion must only write what the sanitizer of the wiki keeps:
// passing the result through the sanitizer changes nothing, and the page
// as Markdown (as the wiki stores it) keeps all of it.
func TestSanitizerKeepsConvertedBodies(t *testing.T) {
	policy := core_html.Policy()
	out, err := testConverter(t).convert(sanitizerBody)
	if err != nil {
		t.Fatal(err)
	}
	if got := sanitize(policy, out); got != out {
		t.Errorf("the sanitizer changes the converted body\nconverted: %s\nsanitized: %s", out, got)
	}
	// and the page as Markdown, the way the wiki stores it, keeps all of it
	if _, err := importfile.PageBody(htmltidy.Fragment(out)); err != nil {
		t.Errorf("the page as Markdown: %v", err)
	}

	// optional: the bodies of import files built from real exports
	dir := os.Getenv("EWIKI_IMPORT_FILES")
	if dir == "" {
		return
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.ewikiimport"))
	bodies, changed := 0, 0
	for _, file := range files {
		zr, err := zip.OpenReader(file)
		if err != nil {
			t.Fatal(err)
		}
		rc, err := zr.Open(importfile.ContentName)
		if err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(rc)
		sc.Buffer(nil, 64<<20)
		for sc.Scan() {
			var l importfile.Line
			if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
				t.Fatal(err)
			}
			if l.Body == nil || l.Body.Format != importfile.FormatMarkdown {
				continue // settings of an element type are no page
			}
			bodies++
			raw, err := json.Marshal(l.Body)
			if err != nil {
				t.Fatal(err)
			}
			if err := (&core_html.Type{}).CheckKept(raw); err != nil {
				changed++
				if changed <= 5 {
					t.Errorf("%s: the wiki would change a page: %v", filepath.Base(file), err)
				}
			}
		}
		_ = rc.Close()
		_ = zr.Close()
	}
	t.Logf("%d pages of %d import files checked, %d the wiki would change", bodies, len(files), changed)
}

// The options of a block written for a panel with colours pass the check
// of the wiki, which refuses a background without a readable text colour.
func TestPanelOptionsFitTheWiki(t *testing.T) {
	for _, bg := range []string{"#ffebe6", "#152241", "#777777", "#ffffff", "#000000", "#0052cc"} {
		text := optionsText(map[string]string{"bg_color": bg, "text_color": textOn(bg), "border_style": "dashed", "border_width": "3", "border_color": "#000080"})
		o, err := content.DecodeBlockOptions(text)
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		if err := content.CheckBlockOptions(o); err != nil {
			t.Errorf("%s: %v", text, err)
		}
	}
}
