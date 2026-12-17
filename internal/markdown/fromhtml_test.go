package markdown

import (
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
