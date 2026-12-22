package core_html

import (
	"encoding/json"
	"testing"
)

func htmlRaw(s string) json.RawMessage {
	b, _ := json.Marshal(Body{Format: "html", Source: s})
	return b
}

// TestCheckKept: what the cleaning and the conversion to Markdown keep
// passes; whatever either removes or changes is named.
func TestCheckKept(t *testing.T) {
	kept := []string{
		`<p>first <strong>bold</strong> and <b>bold</b>, <em>it</em> <a href="https://example.com/x">link</a></p>`,
		`<h2 id="title">Title</h2><ul><li>one</li><li>two<ul><li>sub</li></ul></li></ul>`,
		`<table><thead><tr><th>A</th><th>B</th></tr></thead><tbody><tr><td>1</td><td>2</td></tr></tbody></table>`,
		`<div data-macro="toc" data-params='{"depth":"2"}'></div><p>after</p>`,
		`<p>text <span data-macro="status" data-params='{"color":"green","title":"OK"}'></span></p>`,
		"<pre><code class=\"language-go\">x := 1\ny := 2</code></pre><blockquote><p>quoted</p></blockquote><hr>",
		// what Markdown has a form for since 17.12.2026
		`<ol start="3"><li>x</li></ol>`,
		`<p><img src="/api/v1/files/abc" alt="pic" width="200"></p>`,
		`<p><img src="/api/v1/files/abc" alt="pic" width="200" height="100" title="T"></p>`,
		`<h2 id="intro">Title</h2>`,
		`<h2 id="a">A</h2><h2 id="a-1">A</h2><h3 id="x">A</h3>`,
		// what stays HTML in the Markdown
		`<p class="lead" lang="de" dir="ltr">Text</p>`,
		`<p>a <span class="x">b</span> <sub>1</sub><sup>2</sup> <kbd>Ctrl</kbd> <abbr title="t">a</abbr> <u>u</u> <mark>m</mark></p>`,
		`<table><tbody><tr><td class="ew-cell--blue">1</td><td colspan="2" data-ew-bg="#336699">2</td></tr></tbody></table>`,
		`<figure><img src="/a.png" alt="A"><figcaption>Cap</figcaption></figure>`,
		`<details><summary>More</summary><p>Hidden</p></details>`,
		`<dl><dt>Term</dt><dd>Meaning</dd></dl>`,
		`<p><img src="/a.png" alt="A" width="50%"></p>`,
		`<ul data-type="taskList"><li data-checked="true">done</li><li data-checked="false">open</li></ul>`,
		`<pre data-lang="go lines"><code>a</code></pre>`,
		`<div data-macro="import-missing" data-params='{"_import":{"source":"x","params":{"a":"b"}},"complete":true}'><p>in</p></div>`,
		// forms that carry nothing: anchors made from titles, a div without
		// attributes, the code in a code block, a block's text as a paragraph
		`<div data-macro="accordion" data-params="{}"><h3>First</h3><p>a</p><hr><h3>Second</h3><p>b</p></div>`,
		`<div>Widget</div>`,
		"<pre>keep\n  this</pre>",
		`<div data-macro="expand" data-params='{"title":"Q"}'>Answer</div>`,
		`<p>line<br>next</p>`,
		`<p>a <s>gone</s> <span data-macro="style" data-params='{"color":"red","text":"red"}'></span></p>`,
		`<figure><img src="/a.png" alt="A"></figure>✅ loose <strong>text</strong><p>after</p>`,
		`<p>a</p><p></p><p> </p><p>b</p>`,
		`<table><tbody><tr><td>cell</td></tr></tbody></table>`,
		// forms of other editors (an import): empty lines, line breaks at
		// the end of a block, lists that follow each other, formatting cut
		// into pieces or next to a word, wrappers without attributes
		`<p>a</p><p><br></p><p>b<br></p><p><strong>c<br></strong>d</p>`,
		`<ul><li>one</li></ul><ul><li>two</li></ul><ol><li>1</li></ol><ol><li>2</li></ol>`,
		`<p><strong>Tit</strong><strong>le</strong> and <strong>note:</strong>text <span>bare</span></p>`,
		`<div>first line</div><div>second line</div>`,
		`<p>only text</p><p></p>`,
		`<ul><li><p>first</p><p>second</p><pre>a

b</pre></li><li>tight<ul><li>sub</li></ul><p>after the list</p></li></ul>`,
		`<table><tbody><tr><th>A</th><th>B</th></tr><tr><td>1</td><td>2</td></tr></tbody></table>`,
		`<table><tbody><tr><th>row</th><td>value</td></tr></tbody></table>`,
		`<div data-macro="panel"><p>kept</p><ul><li data-checked="false"><pre>code</pre></li></ul><p>as Markdown</p></div>`,
		`<p>word<span data-macro="date" data-params='{"value":"2000-01-01"}'></span> <code><a href="https://example.com/x">f()</a></code></p>`,
		`<ul data-type="taskList"><li data-checked="false"><p>task</p><ul><li>sub</li></ul></li></ul>`,
		// spaces at the edges of formatting (as the simple editor writes them)
		`<p>Simple text koala<b> bold</b> and <em>it </em>after</p>`,
		// a form the conversion has no Markdown for stays HTML (keptMarkdown)
		`<ul><li>item<ul><li>sub</li></ul><p><br><br></p></li></ul><p>after</p>`,
	}
	for _, s := range kept {
		if err := (&Type{}).CheckKept(htmlRaw(s)); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
	lost := []string{
		`<p style="color:red">red</p>`,
		`<p>a</p><script>alert(1)</script>`,
		`<p onclick="x()">a</p>`,
		`<p><a href="javascript:alert(1)">x</a></p>`,
		`<iframe src="https://example.com"></iframe>`,
	}
	for _, s := range lost {
		if err := (&Type{}).CheckKept(htmlRaw(s)); err == nil {
			t.Errorf("%s: a loss not named", s)
		}
	}
	md, _ := json.Marshal(Body{Format: "markdown", Source: "# Title\n\n<p onclick=\"x()\">a</p>\n"})
	if err := (&Type{}).CheckKept(md); err == nil {
		t.Error("Markdown with an event handler: not named")
	}
	md, _ = json.Marshal(Body{Format: "markdown", Source: "# Title\n\nText with **bold**.\n"})
	if err := (&Type{}).CheckKept(md); err != nil {
		t.Errorf("plain Markdown: %v", err)
	}
}

// TestCheckKeptStillNames: the forms that carry nothing never hide a
// change: a lost paragraph break, a lost own anchor, a changed text.
func TestCheckKeptStillNames(t *testing.T) {
	for _, c := range [][2]string{
		{`<p>a</p><p>b</p>`, `<p>a b</p>`},
		{`<h2 id="own">T</h2>`, `<h2 id="t">T</h2>`},
		{`<div data-macro="x"><p>a</p><p>b</p></div>`, `<div data-macro="x">a b</div>`},
	} {
		if err := differs("changes", c[0], c[1]); err == nil {
			t.Errorf("%s -> %s: not named", c[0], c[1])
		}
	}
}

// TestKeptMarkdownStaysMarkdown: forms that only look different stay
// Markdown; the safety net (a block kept as HTML) is for real differences.
func TestKeptMarkdownStaysMarkdown(t *testing.T) {
	for in, want := range map[string]string{
		`<p>Simple text koala<b> bold</b></p>`:           "Simple text koala **bold**\n",
		"<p>Simple text koala<b>\u00a0bold</b></p>":      "Simple text koala\u00a0**bold**\n",
		`<p><em>it </em>after <s>x</s></p>`:              "*it* after ~~x~~\n",
		`<p><strong>Tit</strong><strong>le</strong></p>`: "**Title**\n",
	} {
		if got := keptMarkdown(in); got != want {
			t.Errorf("%s\n got %q\nwant %q", in, got, want)
		}
	}
}
