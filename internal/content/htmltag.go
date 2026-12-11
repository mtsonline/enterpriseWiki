package content

import (
	"html"
	"strings"

	xhtml "golang.org/x/net/html"
)

// tagString writes a start tag with its attributes escaped (for the steps
// that change a tag of sanitized HTML: sizes of images, hidden addresses).
func tagString(tok xhtml.Token) string {
	var b strings.Builder
	b.WriteString("<" + tok.Data)
	for _, a := range tok.Attr {
		b.WriteString(" " + a.Key + `="` + html.EscapeString(a.Val) + `"`)
	}
	if tok.Type == xhtml.SelfClosingTagToken {
		b.WriteString("/")
	}
	b.WriteString(">")
	return b.String()
}
