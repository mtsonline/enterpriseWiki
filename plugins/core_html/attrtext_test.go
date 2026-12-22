package core_html

import (
	"strings"
	"testing"
)

// TestAttributeTexts: alt and title keep any text, also with punctuation
// (the base policy dropped them at a colon, a question mark or a quote);
// the text is escaped.
func TestAttributeTexts(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`<img src="/x.png" alt="Diagramm: Ablauf (2024)?">`, `alt="Diagramm: Ablauf (2024)?"`},
		{`<img src="/x.png" alt="Foto &quot;Team&quot; – Büro &amp; Lager; 50 %">`, `alt="Foto &#34;Team&#34; – Büro &amp; Lager; 50 %"`},
		{`<a href="/e/1" title="Seite: Übersicht?">x</a>`, `title="Seite: Übersicht?"`},
		{`<table><tr><td title="a: b">x</td></tr></table>`, `<td title="a: b">`},
		{`<img src="/x.png" alt="&lt;script&gt;alert(1)&lt;/script&gt;">`, `alt="&lt;script&gt;alert(1)&lt;/script&gt;"`},
	} {
		got := Policy().Sanitize(c.in)
		if !strings.Contains(got, c.want) {
			t.Errorf("%s\n got %s\nwant %s", c.in, got, c.want)
		}
	}
	// alt only on images
	if got := Policy().Sanitize(`<p alt="x">y</p>`); strings.Contains(got, "alt=") {
		t.Errorf("alt on a paragraph: %s", got)
	}
}
