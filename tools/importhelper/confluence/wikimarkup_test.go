package confluence

import (
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/plugins/core_html"
)

func TestWikiMarkupToStorage(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"heading and text", "h2. Title *now*\n\nFirst line\nsecond _line_\n\nNext", `<h2>Title <strong>now</strong></h2><p>First line<br/>second <em>line</em></p><p>Next</p>`},
		{"signs stay text", "a < b & c * d", `<p>a &lt; b &amp; c * d</p>`},
		{"escape", `not \*bold\* here`, `<p>not *bold* here</p>`},
		{"lists", "* a\n** b\n*# c\n* d\n\n# one\n# two", `<ul><li>a<ul><li>b</li></ul><ol><li>c</li></ol></li><li>d</li></ul><ol><li>one</li><li>two</li></ol>`},
		{"table", "||A||B||\n|1|[x|Page]|", `<table><tbody><tr><th>A</th><th>B</th></tr><tr><td>1</td><td><ac:link><ri:page ri:content-title="Page"/><ac:plain-text-link-body><![CDATA[x]]></ac:plain-text-link-body></ac:link></td></tr></tbody></table>`},
		{"empty cell", "|a| |c|\n|d|e| |", `<table><tbody><tr><td>a</td><td></td><td>c</td></tr><tr><td>d</td><td>e</td><td></td></tr></tbody></table>`},
		{"links", "[https://example.com/a?b=1&c=2] [Text|KEY:Other page#part] [~jdoe] [^plan.pdf] [#top]",
			`<p><a href="https://example.com/a?b=1&amp;c=2">https://example.com/a?b=1&amp;c=2</a> <ac:link ac:anchor="part"><ri:page ri:space-key="KEY" ri:content-title="Other page"/><ac:plain-text-link-body><![CDATA[Text]]></ac:plain-text-link-body></ac:link> <ac:link><ri:user ri:username="jdoe"/></ac:link> <ac:link><ri:attachment ri:filename="plan.pdf"/></ac:link> <ac:link ac:anchor="top"></ac:link></p>`},
		{"image", "!photo.png|width=200,alt=A view!", `<p><ac:image ac:width="200" ac:alt="A view"><ri:attachment ri:filename="photo.png"/></ac:image></p>`},
		{"code is not markup", "{code:java}\nif (a[0] > *b*) {}\n{code}", `<ac:structured-macro ac:name="code"><ac:parameter ac:name="language">java</ac:parameter><ac:plain-text-body><![CDATA[if (a[0] > *b*) {}]]></ac:plain-text-body></ac:structured-macro>`},
		{"macro with body", "{info:title=Read this}\nh3. Inside\n{info}\nafter {toc:maxLevel=2}", `<ac:structured-macro ac:name="info"><ac:parameter ac:name="title">Read this</ac:parameter><ac:rich-text-body><h3>Inside</h3></ac:rich-text-body></ac:structured-macro><p>after <ac:structured-macro ac:name="toc"><ac:parameter ac:name="maxLevel">2</ac:parameter></ac:structured-macro></p>`},
		{"rule quote mono", "----\nbq. said\n{{mono *x*}} ??source??", `<hr/><blockquote><p>said</p></blockquote><p><code>mono *x*</code> <cite>source</cite></p>`},
	}
	for _, tc := range cases {
		if got := wikiToStorage(tc.in); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, tc.want)
		}
	}
}

// Old markup goes the whole way: storage format, then the HTML of the wiki
// that its sanitizer keeps. Hostile markup stays text.
func TestWikiMarkupBecomesWikiHTML(t *testing.T) {
	in := "h1. T\n{note}\n* [Other]\n{note}\n<script>alert(1)</script> [x|javascript:alert(1)] \x00" + "7\x00 {unknownmacro:a=b}\n" + strings.Repeat("{panel}", 50)
	out, err := testConverter(t).convert(wikiToStorage(in))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<h1>T</h1>`, `data-macro="panel"`, `<ul><li><a href="/.ewiki-import/ref/e-1">Other</a></li></ul>`, `&lt;script&gt;alert(1)&lt;/script&gt;`, `macro unknownmacro`} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %s\n%s", want, out)
		}
	}
	if got := sanitize(core_html.Policy(), out); got != out {
		t.Errorf("the sanitizer changes the result\nconverted: %s\nsanitized: %s", out, got)
	}
}
