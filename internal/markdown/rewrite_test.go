package markdown

import (
	"strings"
	"testing"
)

// TestRewrite: text and the parameters of blocks are given to the
// callbacks; code blocks, code spans and what they do not change stay as
// written.
func TestRewrite(t *testing.T) {
	src := "# Title\n\nSee [page](/x/a) and `code /x/a` and :status[/x/a]{color=green}.\n\n" +
		"::pageproperties{page=/x/a show=all}\n\n" +
		"```\n/x/a\n::pageproperties{page=/x/a}\n```\n\n" +
		"- item :date[]{value=2000-01-01} 10:30 http://y/b\n" +
		"  ::children{page=/x/a}\n\n" +
		":::panel{title=\"A /x/a\"}\ninside [l](/x/a)\n:::\n"
	var names []string
	out := Rewrite(src, func(s string) string { return strings.ReplaceAll(s, "/x/a", "/e/1") },
		func(name string, p map[string]string) (string, map[string]string) {
			names = append(names, name)
			if v, ok := p["page"]; ok && v == "/x/a" {
				p["page"] = "1"
				if name == "children" {
					return "import-missing", p
				}
				return name, p
			}
			return name, nil
		})
	want := "# Title\n\nSee [page](/e/1) and `code /x/a` and :status[/e/1]{color=green}.\n\n" +
		"::pageproperties{page=1 show=all}\n\n" +
		"```\n/x/a\n::pageproperties{page=/x/a}\n```\n\n" +
		"- item :date[]{value=2000-01-01} 10:30 http://y/b\n" +
		"  ::import-missing{page=1}\n\n" +
		":::panel{title=\"A /x/a\"}\ninside [l](/e/1)\n:::\n"
	if out != want {
		t.Fatalf("got\n%q\nwant\n%q", out, want)
	}
	if strings.Join(names, ",") != "status,pageproperties,date,children,panel" {
		t.Fatalf("blocks: %v", names)
	}
	// nothing changed: the same text, byte for byte
	if same := Rewrite(src, func(s string) string { return s }, func(n string, _ map[string]string) (string, map[string]string) { return n, nil }); same != src {
		t.Fatalf("changed without a change:\n%s", same)
	}
	// a code span with a longer run of backticks, an escaped backtick
	in := "a ``x ` /x/a`` b \\` /x/a\n"
	if got := Rewrite(in, func(s string) string { return strings.ReplaceAll(s, "/x/a", "/e/1") }, nil); got != "a ``x ` /x/a`` b \\` /e/1\n" {
		t.Fatalf("code span: %q", got)
	}
}
