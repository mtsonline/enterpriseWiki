package content

import (
	"strings"
	"testing"
)

// The description of a category is Markdown shown as a lead: the
// formatting of text stays, everything else goes (no pictures, blocks,
// scripts, headings).
func TestDescriptionHTML(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"Plain text", "<p>Plain text</p>"},
		{"**Bold** and *italic* and `code`", "<p><strong>Bold</strong> and <em>italic</em> and <code>code</code></p>"},
		{"[Docs](/c/3)", `<p><a href="/c/3">Docs</a></p>`},
		{"[Out](https://example.com/x)", `<p><a href="https://example.com/x" rel="nofollow noreferrer noopener" target="_blank">Out</a></p>`},
		{"- one\n- two", "<ul>\n<li>one</li>\n<li>two</li>\n</ul>"},
		{"# Heading", "Heading"},
		{"![a picture](https://example.com/p.png)", "<p></p>"},
		{"<script>alert(1)</script>Text", "Text"},
		{"[bad](javascript:alert(1))", "<p>bad</p>"},
		{":::panel\nin a block\n:::", "in a block"},
	}
	for _, c := range cases {
		got := DescriptionHTML(c.in)
		if c.want == "Heading" || c.want == "in a block" {
			// the text stays, the element around it goes
			if strings.Contains(got, "<h1") || strings.Contains(got, "data-macro") || !strings.Contains(got, c.want) {
				t.Errorf("%q: %q", c.in, got)
			}
			continue
		}
		if got != c.want {
			t.Errorf("%q:\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

func TestDescriptionText(t *testing.T) {
	if got := DescriptionText("**Tools** for the *team*:\n\n- [Wiki](/c/2)\n- Chat & more"); got != "Tools for the team: Wiki Chat & more" {
		t.Errorf("got %q", got)
	}
}
