package importfile

// Pages are in the import file the way the wiki stores them: Markdown
// (decision of 17.12.2026, docs/*/developer/import-file.md). A source
// that gives HTML (the import helper) converts it with the code of the
// wiki itself, so the file and an export of the wiki have one form.

import (
	"encoding/json"
	"fmt"

	"github.com/mtsonline/enterprisewiki/plugins/core_html"
)

// The formats of a body.
const (
	FormatMarkdown = "markdown" // a page (core.html) as the wiki stores it
	FormatConfig   = "config"   // the settings of an element type (blog, form)
)

// LossPageChanged is the loss of a page whose content the wiki would
// change (a kind of the manifest's losses).
const LossPageChanged = "content of a page the wiki would change"

// PageBody is a page given as HTML, cleaned and converted to Markdown as
// the wiki does it. err names what the cleaning or the conversion would
// remove or change (the body is still returned; the caller counts the
// loss): a correct file has none.
func PageBody(html string) (*Body, error) {
	raw, err := json.Marshal(core_html.Body{Format: "html", Source: html})
	if err != nil {
		return nil, err
	}
	t := &core_html.Type{}
	stored, err := t.Normalize(raw)
	if err != nil {
		return nil, err
	}
	var b core_html.Body
	if err := json.Unmarshal(stored, &b); err != nil {
		return nil, err
	}
	body := &Body{Format: FormatMarkdown, Source: b.Source}
	if err := t.CheckKept(raw); err != nil {
		return body, fmt.Errorf("the content would change: %w", err)
	}
	return body, nil
}
