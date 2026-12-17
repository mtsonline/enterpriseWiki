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
	}
	for _, s := range kept {
		if err := (&Type{}).CheckKept(htmlRaw(s)); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
	lost := []string{
		`<p style="color:red">red</p>`,
		`<p>a</p><script>alert(1)</script>`,
		`<ol start="3"><li>x</li></ol>`,
		`<p><img src="/api/v1/files/abc" alt="pic" width="200"></p>`,
		`<h2 id="intro">Title</h2>`,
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
