package core_html

import (
	"strings"
	"testing"
)

// TestCommentHTML: comments are Markdown with less than pages. Every line
// break stays, links get nofollow, there are no blocks, no ids, no classes
// of the wiki, and headings fit below the heading of the comments.
func TestCommentHTML(t *testing.T) {
	for _, c := range []struct{ name, src, want, never string }{
		{"line break", "one\ntwo", "one<br>\ntwo", ""},
		{"link", "see https://example.com/a?b=1&c=2.", `<a href="https://example.com/a?b=1&amp;c=2" rel="nofollow noreferrer noopener" target="_blank">`, ""},
		{"markdown", "**b** *i* `c`", "<strong>b</strong> <em>i</em> <code>c</code>", ""},
		{"code", "```go\nx\n```", `<code class="language-go">x`, ""},
		{"script", "a <script>alert(1)</script>", "<p>a </p>", "script"},
		{"handler", `<img src="/x.png" onerror="alert(1)">`, `<img src="/x.png">`, "onerror"},
		{"no blocks", ":::info\nhi\n:::", ":::info<br>", "data-macro"},
		{"no raw macro", `<div data-macro="include" data-params="{}">x</div>`, "<div>x</div>", "data-macro"},
		{"no ids", `<span id="main" lang="en" class="ew-dialog">t</span>`, `<span lang="en">t</span>`, "id="},
		{"no names", `<map name="m"></map><img src="/a.png" usemap="#m">`, `<img src="/a.png">`, "usemap"},
		{"heading", "# Top {#top}\n\n## Next", "<h3>Top</h3>\n<h4>Next</h4>", "<h1"},
		{"deep heading", "##### Deep", "<h6>Deep</h6>", ""},
		{"table", "| a | b |\n|---|---|\n| 1 | 2 |", "<td>1</td>", ""},
		{"task", "- [x] done", `<input checked="" disabled="" type="checkbox"> done`, ""},
		{"image size", "![a](/api/v1/media/1/view){width=20}", `<img src="/api/v1/media/1/view" alt="a" width="20">`, ""},
	} {
		got := CommentHTML(c.src)
		if !strings.Contains(got, c.want) || c.never != "" && strings.Contains(got, c.never) {
			t.Errorf("%s: %q gives %q, want %q without %q", c.name, c.src, got, c.want, c.never)
		}
	}
	// the import compares with the comment before it is fitted into the page
	if got := CommentSanitized("# Top"); !strings.Contains(got, "<h1>Top</h1>") {
		t.Errorf("sanitized: %q", got)
	}
}
