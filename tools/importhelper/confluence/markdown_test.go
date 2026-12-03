package confluence

import (
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/plugins/core_html"
)

func TestMarkdownToStorage(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"headings and text", "# Title\n\nSome **bold** and *em* and `a<b`\nnext line\n\n## Two ##", `<h1>Title</h1><p>Some <strong>bold</strong> and <em>em</em> and <code>a&lt;b</code> next line</p><h2>Two</h2>`},
		{"lists", "- a\n- b\n  - c\n  - d\n- e\n\n1. one\n2. two", `<ul><li>a</li><li>b<ul><li>c</li><li>d</li></ul></li><li>e</li></ul><ol><li>one</li><li>two</li></ol>`},
		{"code", "```go\nif a < b {\n}\n```\nafter", `<ac:structured-macro ac:name="code"><ac:parameter ac:name="language">go</ac:parameter><ac:plain-text-body><![CDATA[if a < b {` + "\n" + `}]]></ac:plain-text-body></ac:structured-macro><p>after</p>`},
		{"links", "[site](https://example.com/a?b=1&c=2) <https://example.com> [rel](../x.md) ![alt text](pic.png)", `<p><a href="https://example.com/a?b=1&amp;c=2">site</a> <a href="https://example.com">https://example.com</a> rel <ac:image ac:alt="alt text"><ri:attachment ri:filename="pic.png"/></ac:image></p>`},
		{"quote rule", "> said\n> more\n\n---", `<blockquote><p>said more</p></blockquote><hr/>`},
		{"table", "| A | B |\n|---|---|\n| 1 | ~~2~~ |", `<table><tbody><tr><th>A</th><th>B</th></tr><tr><td>1</td><td><s>2</s></td></tr></tbody></table>`},
		{"html stays text", `<script>alert(1)</script> \*not em\*`, `<p>&lt;script&gt;alert(1)&lt;/script&gt; *not em*</p>`},
	}
	for _, tc := range cases {
		if got := markdownToStorage(tc.in); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, tc.want)
		}
	}
}

// The Markdown macro of an app goes the whole way to the HTML of the wiki.
func TestConvertMarkdownMacro(t *testing.T) {
	in := `<ac:structured-macro ac:name="markdown"><ac:plain-text-body><![CDATA[# T` + "\n\n- [x](javascript:alert(1))\n- **b**\n\n```\n<b>\n```" + `]]></ac:plain-text-body></ac:structured-macro>`
	out, err := testConverter(t).convert(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<h1>T</h1>`, `<ul><li>x</li><li><strong>b</strong></li></ul>`, `<pre><code>&lt;b&gt;</code></pre>`} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %s\n%s", want, out)
		}
	}
	if got := sanitize(core_html.Policy(), out); got != out {
		t.Errorf("the sanitizer changes the result\nconverted: %s\nsanitized: %s", out, got)
	}
}
