package markdown

import (
	"html"
	"strings"
	"testing"
)

func TestFromHTML(t *testing.T) {
	cases := []struct{ in, want string }{
		{`<h2>Title</h2><p>Hello <strong>bold</strong> and <em>it</em>, <a href="/x" title="T">link</a>.</p>`, "## Title\n\nHello **bold** and *it*, [link](/x \"T\").\n"},
		{`<ul><li>one</li><li>two<ul><li>nested</li></ul></li></ul>`, "- one\n- two\n  - nested\n"},
		{`<ol start="3"><li>a</li><li>b</li></ol>`, "3. a\n4. b\n"},
		{`<blockquote><p>q1</p><p>q2</p></blockquote>`, "> q1\n>\n> q2\n"},
		{`<pre><code class="language-go">x := "` + "`" + `"</code></pre>`, "```go\nx := \"`\"\n```\n"},
		{`<pre data-lang="go lines"><code>a</code></pre>`, "```go lines\na\n```\n"},
		{`<pre data-lines=""><code class="language-go">a</code></pre>`, "```go lines\na\n```\n"},
		{`<table><thead><tr><th>A</th><th>B</th></tr></thead><tbody><tr><td>1</td><td>x|y</td></tr></tbody></table>`, "| A | B |\n| --- | --- |\n| 1 | x\\|y |\n"},
		{`<table><tr><td colspan="2">merged</td></tr></table>`, `<table><tbody><tr><td colspan="2">merged</td></tr></tbody></table>`},
		{`<div data-macro="toc" data-params='{"levels":"3"}'></div>`, "::toc{levels=3}\n"},
		{`<div data-macro="columns"><div data-macro="panel" data-params='{"type":"info"}'><p>in</p></div></div>`, "::::columns\n:::panel{type=info}\nin\n:::\n::::\n"},
		{`<p>Status <span data-macro="status" data-params='{"color":"green"}'>DONE</span></p>`, "Status :status[DONE]{color=green}\n"},
		{`<p>5 * 3 = 15 [x] #tag :note</p>`, "5 \\* 3 = 15 \\[x\\] #tag \\:note\n"},
		{`<p># not a heading</p><p>- not a list</p>`, "\\# not a heading\n\n\\- not a list\n"},
		{`<p>line<br>break <u>under</u></p>`, "line\\\nbreak <u>under</u>\n"},
		{`<ul><li data-checked="true">done</li><li data-checked="false">open</li></ul>`, "- [x] done\n- [ ] open\n"},
		{`<ul><li><input checked="" disabled="" type="checkbox"> done</li><li><input disabled="" type="checkbox"> open</li></ul>`, "- [x] done\n- [ ] open\n"},
		{`<figure><img src="/a.png" alt="A"><figcaption>Cap</figcaption></figure>`, `<figure><img src="/a.png" alt="A"/><figcaption>Cap</figcaption></figure>`},
	}
	for _, c := range cases {
		got := FromHTML(c.in)
		if !strings.Contains(got, c.want) {
			t.Errorf("%s\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

// Converting and rendering again keeps the content.
func TestRoundTrip(t *testing.T) {
	in := `<h2>Hi</h2><p>A <strong>b</strong> <code>c</code> <a href="https://x.org">d</a> 10:30 *star*</p><ul><li>x</li></ul><div data-macro="panel" data-params='{"title":"T \"q\""}'><p>body</p><div data-macro="toc"></div></div><p><span data-macro="status" data-params='{"color":"red"}'>NO</span></p>`
	md := FromHTML(in)
	out, err := ToHTML(md)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<h2 id="hi">Hi</h2>`, `<strong>b</strong>`, `<code>c</code>`, `<a href="https://x.org">d</a>`, `10:30 *star*`, `<li>x</li>`,
		`data-macro="panel" data-params="{&#34;title&#34;:&#34;T \&#34;q\&#34;&#34;}"`, `<div data-macro="toc"></div>`, `<span data-macro="status" data-params="{&#34;color&#34;:&#34;red&#34;}">NO</span>`} {
		if !strings.Contains(out, want) {
			t.Errorf("round trip lost %q\nmd: %s\nhtml: %s", want, md, out)
		}
	}
}

// TestAnchorsAndWidths: own anchors of headings and widths of images go
// through Markdown and back; anchors the title would make anyway are not
// written, and text that looks like an attribute stays text.
func TestAnchorsAndWidths(t *testing.T) {
	cases := []struct{ in, md, html string }{
		{`<h2 id="intro">Introduction</h2>`, "## Introduction {#intro}\n", `<h2 id="intro">Introduction</h2>`},
		{`<h2 id="introduction">Introduction</h2>`, "## Introduction\n", `<h2 id="introduction">Introduction</h2>`},
		{`<h2>Introduction</h2>`, "## Introduction\n", `<h2 id="introduction">Introduction</h2>`},
		// a second "title" would become title-1: its own anchor is written
		{`<h2 id="a">A</h2><h2 id="a-1">A</h2>`, "## A\n\n## A\n", `<h2 id="a-1">A</h2>`},
		{`<h2 id="title">X</h2><h2 id="x">Title</h2>`, "## X {#title}\n\n## Title {#x}\n", `<h2 id="x">Title</h2>`},
		{`<h3>Formula {#x}</h3>`, "### Formula \\{#x}\n", `<h3 id="formula-x">Formula {#x}</h3>`},
		{`<p><img src="/a.png" alt="A" width="200"> after</p>`, "![A](/a.png){width=200} after\n", `<img src="/a.png" alt="A" width="200"> after`},
		{`<p><img src="/a.png" alt="A" width="200" height="100" title="T"></p>`, "![A](/a.png \"T\"){width=200 height=100}\n", `<img src="/a.png" alt="A" title="T" width="200" height="100">`},
		{`<p><img src="/a.png" alt="A" height="80"></p>`, "![A](/a.png){height=80}\n", `<img src="/a.png" alt="A" height="80">`},
		// what Markdown has no form for stays HTML: nothing is lost
		{`<p><img src="/a.png" alt="A" width="50%"></p>`, "<p><img src=\"/a.png\" alt=\"A\" width=\"50%\"/></p>\n", `<p><img src="/a.png" alt="A" width="50%"/></p>`},
		{`<p class="lead">Text</p>`, "<p class=\"lead\">Text</p>\n", `<p class="lead">Text</p>`},
		{`<p>a <span class="x">b</span></p>`, "a <span class=\"x\">b</span>\n", `<span class="x">b</span>`},
		{`<table><tbody><tr><td class="ew-cell--blue">1</td></tr></tbody></table>`, "<table><tbody><tr><td class=\"ew-cell--blue\">1</td></tr></tbody></table>\n", `<td class="ew-cell--blue">1</td>`},
		{`<ol start="3"><li>x</li></ol>`, "3. x\n", `<ol start="3">`},
		// parameters of blocks that are no texts keep their JSON text
		{`<div data-macro="import-missing" data-params='{"_import":{"source":"x","params":{"a":"b"}},"complete":true,"n":3}'><p>in</p></div>`,
			":::import-missing{_import=\"{\\\"source\\\":\\\"x\\\",\\\"params\\\":{\\\"a\\\":\\\"b\\\"}}\" complete=true n=3}\nin\n:::\n", `data-macro="import-missing"`},
	}
	for _, c := range cases {
		md := FromHTML(c.in)
		if md != c.md {
			t.Errorf("%s\n md %q\nwant %q", c.in, md, c.md)
		}
		out, err := ToHTML(md)
		if err != nil || !strings.Contains(out, c.html) {
			t.Errorf("%s\n html %q\nwant %q (%v)", c.in, out, c.html, err)
		}
	}
	// only these forms count, never an escaped brace
	for in, want := range map[string]string{
		"## Formula {x=1}\n":           `<h2 id="formula-x1">Formula {x=1}</h2>`,
		"## Title \\{#a}\n":            `<h2 id="title-a">Title {#a}</h2>`,
		"![A](/a.png)\\{width=200}\n":  `<img src="/a.png" alt="A">{width=200}`,
		"![A](/a.png){width=99999}\n":  `<img src="/a.png" alt="A">{width=99999}`,
		"![A](/a.png) {width=200}\n":   `<img src="/a.png" alt="A"> {width=200}`,
		"## `a` *b* {#c}\n":            `<h2 id="c"><code>a</code> <em>b</em></h2>`,
		"Setext {#s}\n===\n":           `<h1 id="s">Setext</h1>`,
		"![A](/a.png){width=1} text\n": `<img src="/a.png" alt="A" width="1"> text`,
	} {
		out, err := ToHTML(in)
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("%q\n html %q\nwant %q (%v)", in, out, want, err)
		}
	}
}

// TestFormsOfOtherEditors: HTML as editors of other systems write it (an
// import) keeps what it shows. Each of these was changed before: a line
// break at the end of a block became a backslash, lists that follow each
// other became one, formatting cut into pieces or next to a word lost its
// marks, a block inside a word became text.
func TestFormsOfOtherEditors(t *testing.T) {
	cases := []struct{ in, md, html string }{
		// an empty line of the source: a paragraph with a line break only
		{`<p>a</p><p><br></p><p>b</p>`, "a\n\n<p><br/></p>\n\nb\n", "<p>a</p>\n<p><br/></p>\n<p>b</p>\n"},
		{`<p>line<br></p><p>next</p>`, "line<br>\n\nnext\n", "<p>line<br></p>\n<p>next</p>\n"},
		{`<p>a<br><br></p>`, "a<br><br>\n", "<p>a<br><br></p>\n"},
		{`<ul><li>item<br></li><li>last</li></ul>`, "- item<br>\n- last\n", "<li>item<br></li>"},
		// a line break inside formatting stands behind it
		{`<p><strong>bold<br></strong>after</p>`, "**bold**\\\nafter\n", "<p><strong>bold</strong><br>\nafter</p>\n"},
		// one line in Markdown: a heading, a cell
		{`<h2>Two<br>lines</h2>`, "## Two<br>lines\n", "Two<br>lines</h2>"},
		{`<table><thead><tr><th>A</th></tr></thead><tbody><tr><td>x<br>y</td></tr></tbody></table>`, "| A |\n| --- |\n| x<br>y |\n", "<td>x<br>y</td>"},
		// lists that follow each other stay lists of their own
		{`<ul><li>one</li></ul><ul><li>two</li></ul><ul><li>three</li></ul>`, "- one\n\n* two\n\n- three\n", "<ul>\n<li>one</li>\n</ul>\n<ul>\n<li>two</li>\n</ul>\n<ul>\n<li>three</li>\n</ul>\n"},
		{`<ol><li>one</li></ol><ol><li>two</li></ol>`, "1. one\n\n1) two\n", "<ol>\n<li>one</li>\n</ol>\n<ol>\n<li>two</li>\n</ol>\n"},
		// formatting cut into pieces is one
		{`<p><strong>Tit</strong><strong>le</strong> <em>a</em><i>b</i></p>`, "**Title** *ab*\n", "<p><strong>Title</strong> <em>ab</em></p>\n"},
		// marks Markdown would not read as marks stay HTML
		{`<p>A <strong>note:</strong>text</p>`, "A <strong>note:</strong>text\n", "<p>A <strong>note:</strong>text</p>\n"},
		{`<p>A <strong>note</strong>: text, <em>(x)</em> y</p>`, "A **note**: text, *(x)* y\n", "<p>A <strong>note</strong>: text, <em>(x)</em> y</p>\n"},
		// a block inside a word, a block with elements inside
		{`<p>word<span data-macro="date" data-params='{"value":"2000-01-01"}'></span></p>`,
			"word<span data-macro=\"date\" data-params=\"{&#34;value&#34;:&#34;2000-01-01&#34;}\"></span>\n",
			"<p>word<span data-macro=\"date\" data-params=\"{&#34;value&#34;:&#34;2000-01-01&#34;}\"></span></p>\n"},
		{`<p>to <span data-macro="import-missing" data-params='{"source":"link"}'><strong>bold</strong> page</span></p>`,
			"to <span data-macro=\"import-missing\" data-params=\"{&#34;source&#34;:&#34;link&#34;}\">**bold** page</span>\n",
			"<strong>bold</strong> page</span>"},
		// code is text only: a link inside stays HTML
		{`<p>see <code><a href="/x">call()</a></code></p>`, "see <code>[call()](/x)</code>\n", `<code><a href="/x">call()</a></code>`},
		// an item with more than its text and lists keeps its empty lines
		{`<ul><li>a<ul><li>b</li></ul><p>c</p></li></ul>`, "- a\n\n  - b\n\n  c\n", "<p>c</p>\n</li>"},
		{"<ol><li><p>a</p><pre>x\n\ny</pre></li></ol>", "1. a\n\n   ```\n   x\n\n   y\n   ```\n", "<pre><code>x\n\ny\n</code></pre>"},
		// only a first row of heading cells is the heading row of Markdown
		{`<table><tbody><tr><th>A</th></tr><tr><td>1</td></tr></tbody></table>`, "| A |\n| --- |\n| 1 |\n", "<th>A</th>"},
		{`<table><tbody><tr><th>row</th><td>value</td></tr></tbody></table>`, `<table><tbody><tr><th>row</th><td>value</td></tr></tbody></table>`, `<th>row</th><td>value</td>`},
		{`<table><tbody><tr><th>A</th></tr><tr><td><p>one</p><p>two</p></td></tr></tbody></table>`, `<td><p>one</p><p>two</p></td>`, `<td><p>one</p><p>two</p></td>`},
		// an empty line inside HTML that stays HTML does not end it
		{"<table><tbody><tr><td colspan=\"2\"><pre>a\n\nb</pre></td></tr></tbody></table>", "<pre>a\n&#10;b</pre>", "<pre>a\n&#10;b</pre></td></tr></tbody></table>\n"},
	}
	for _, c := range cases {
		md := FromHTML(c.in)
		if md != c.md && !strings.Contains(md, c.md) {
			t.Errorf("%s\n got %q\nwant %q", c.in, md, c.md)
		}
		out, err := ToHTML(md)
		if err != nil || !strings.Contains(out, c.html) {
			t.Errorf("%s\nback %q (%v)\nwant %q", c.in, out, err, c.html)
		}
	}
}

// TestFromHTMLKept: a block whose Markdown does not show the same stays
// HTML as a whole; the blocks around it are Markdown.
func TestFromHTMLKept(t *testing.T) {
	in := `<p>before</p><ul><li>item</li></ul><p>after</p>`
	md := FromHTMLKept(in, func(src, md string) bool { return !strings.Contains(src, "<ul>") })
	if want := "before\n\n<ul><li>item</li></ul>\n\nafter\n"; md != want {
		t.Errorf("got %q\nwant %q", md, want)
	}
	if md := FromHTMLKept(in, func(string, string) bool { return true }); md != FromHTML(in) {
		t.Errorf("a check that passes changed the result: %q", md)
	}
	// inside a block of the wiki the blocks are checked one by one
	in = `<div data-macro="panel"><p>kept</p><ul><li>item</li></ul></div>`
	md = FromHTMLKept(in, func(src, md string) bool { return !strings.HasPrefix(src, "<ul>") })
	if want := ":::panel\nkept\n\n<ul><li>item</li></ul>\n:::\n"; md != want {
		t.Errorf("got %q\nwant %q", md, want)
	}
}

// Code is never changed: several empty lines in a row and empty lines at
// the start stay, at the top level, in a list and in a block.
func TestEmptyLinesInCodeStay(t *testing.T) {
	code := "a;\n\n\n- b }\n\n\n\n&amp;&amp; c\n\nd"
	for _, in := range []string{
		`<pre><code>` + code + `</code></pre>`,
		`<pre><code class="language-java">` + code + `</code></pre>`,
		`<pre><code>` + "\n\n\n" + `x;</code></pre>`,
		`<ul><li><p>x</p><pre><code>` + code + `</code></pre></li></ul>`,
		`<ul><li><p>x</p><ul><li><pre><code>` + code + `</code></pre></li></ul></li></ul>`,
		`<blockquote><pre><code>` + code + `</code></pre></blockquote>`,
		`<p>before</p><pre><code>` + code + `</code></pre><p>after</p>`,
	} {
		md := FromHTML(in)
		if strings.Contains(md, keptLine) {
			t.Errorf("%s: the mark of an empty line stayed in the Markdown", in)
		}
		back, err := ToHTML(md)
		if err != nil {
			t.Fatal(err)
		}
		want := strings.TrimPrefix(html.UnescapeString(code), "\n")
		if strings.Contains(in, "x;") {
			want = "\n\nx;"
		}
		if !strings.Contains(html.UnescapeString(back), want) {
			t.Errorf("%s\nbecame\n%q\nand back\n%q", in, md, back)
		}
	}
}
