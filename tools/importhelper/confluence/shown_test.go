package confluence

import (
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/importfile"
	"github.com/mtsonline/enterprisewiki/internal/markdown"
	"github.com/mtsonline/enterprisewiki/plugins/core_html"
)

var shownPolicy = core_html.Policy()

// shown is a body as the wiki shows it: a page (Markdown) rendered and
// cleaned, without the line breaks between tags; settings as they are.
func shown(b *importfile.Body) string {
	if b == nil || b.Format != importfile.FormatMarkdown {
		if b == nil {
			return ""
		}
		return b.Source
	}
	out, err := markdown.ToHTML(b.Source)
	if err != nil {
		return "render error: " + err.Error()
	}
	return strings.TrimSpace(strings.ReplaceAll(shownPolicy.Sanitize(out), ">\n<", "><"))
}
