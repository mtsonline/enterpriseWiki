package core_macros

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/media"
)

// pdfBook shows a PDF of the media library in a page as a flip book: one
// page at a time as an image, with buttons and keys to turn the pages and
// a text version of each page (accessibility: the images need a text
// alternative). It shows only a PDF the viewer may view; the page images
// carry the watermark of the file, and a protected file has no text
// version and no download link (see media.Service.PageText).
type pdfBook struct{ svc *media.Service }

func (pdfBook) Name() string              { return "pdf" }
func (pdfBook) Group() string             { return "media" }
func (pdfBook) Labels() map[string]string { return lm("PDF as a flip book", "PDF als Blätterbuch") }
func (pdfBook) Description() map[string]string {
	return lm("Shows a PDF of the media library in the page: page by page, with a text version.",
		"Zeigt ein PDF der Medienbibliothek in der Seite: Seite für Seite, mit Textfassung.")
}
func (pdfBook) HasBody() bool { return false }

func (pdfBook) Params() []content.MacroParam {
	return []content.MacroParam{
		{Name: "medium", Labels: lm("PDF", "PDF"), Type: "custom:medium.pdf", Required: true},
		{Name: "page", Labels: lm("Start at page", "Beginnen auf Seite"), Type: "number", Default: "1"},
	}
}

func (b pdfBook) Render(ctx context.Context, mc content.MacroContext) (string, error) {
	if b.svc == nil {
		return "", nil
	}
	id, err := strconv.ParseInt(strings.TrimSpace(mc.Params["medium"]), 10, 64)
	if err != nil || id <= 0 {
		return "", nil
	}
	m, err := b.svc.Get(ctx, id) // with the permissions of the viewer
	if err != nil || m.Mime != "application/pdf" {
		return fmt.Sprintf(`<p class="ew-muted" role="note">%s</p>`, esc(pick(lm("This PDF is not available.", "Dieses PDF ist nicht verfügbar."), mc.Lang))), nil
	}
	title := m.Title
	if title == "" {
		title = m.Name
	}
	start := intParam(mc.Params, "page", 1, 1, 5000)
	// without JavaScript (and for robots): the title and, if allowed, the file
	var fallback string
	if !m.ViewOnly {
		fallback = fmt.Sprintf(`<a href="/api/v1/media/%d/view">%s</a>`, m.ID, esc(title))
	} else {
		fallback = esc(title)
	}
	return fmt.Sprintf(`<figure class="ew-pdfbook" data-ew-widget="core.macros.pdfbook" data-medium="%d" data-page="%d" data-title="%s"><figcaption>%s</figcaption></figure>`,
		m.ID, start, esc(title), fallback), nil
}
