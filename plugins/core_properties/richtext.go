package core_properties

import (
	"context"
	"encoding/json"

	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/plugins/core_html"
)

// RichTextMax is the most characters a formatted text may have (the
// expert setting core.properties.richtext_chars may set less).
const RichTextMax = 4000

// limitRichText is the expert setting for the length of a formatted text.
const limitRichText = "core.properties.richtext_chars"

// richBody is a formatted text as the body of a page, for the renderer of
// pages (core.html): the same cleaning, the same blocks.
func richBody(md string) json.RawMessage {
	return mustJSON(map[string]string{"format": "markdown", "source": md})
}

// RichTextPlain is a formatted text without its marks (sorting, filters,
// the search, one line in reports).
func RichTextPlain(md string) string {
	return (&core_html.Type{}).Text(richBody(md))
}

// richHTML renders a formatted text of an element for the reader: cleaned
// as a page, its blocks with the rights of the reader.
func (p *Plugin) richHTML(ctx context.Context, rc content.RenderContext, md string) string {
	out, err := (&core_html.Type{}).Render(ctx, rc, richBody(md))
	if err != nil {
		return ""
	}
	return out
}
