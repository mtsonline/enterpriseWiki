package core_macros

// The block "link-preview" (plan-sdk-linkvorschau-technik.md): an address
// that an SDK plugin knows (a ticket, a document of another system),
// shown with what is behind it. The author chooses who sees that:
//
//   - only those allowed (viewer): the page keeps only the address; the
//     browser of each signed-in reader asks the wiki, which asks the plugin
//     with the reader's own connection, so everyone sees only what they
//     may see over there (web/src/linkpreviews.ts, internal/app);
//   - stored for all (stored): the wiki fetched it with the connection of
//     the person who saved, and every reader of the page sees it as it was
//     then, with its date; guests only if the author allowed it.
//
// Without a preview the block is a plain link.

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
)

type linkPreview struct{}

func (linkPreview) Name() string  { return content.LinkPreviewMacro }
func (linkPreview) Group() string { return "text" }
func (linkPreview) Labels() map[string]string {
	return lm("Link preview", "Link-Vorschau")
}
func (linkPreview) Description() map[string]string {
	return lm("An address of another system with what is behind it (title, description, status), as a plugin of the wiki reads it.",
		"Eine Adresse eines anderen Systems mit dem, was dahinter steht (Titel, Beschreibung, Status), wie ein Plugin des Wikis es liest.")
}
func (linkPreview) HasBody() bool { return false }
func (linkPreview) Params() []content.MacroParam {
	return []content.MacroParam{
		// "href", not "url": "{url=" right after the brace looks like a
		// command to the rules of the firewall (CRS 932370; TestWAFMacros)
		{Name: "href", Labels: lm("Address", "Adresse"), Type: "url", Required: true},
		{Name: "mode", Labels: lm("Who sees the preview", "Wer die Vorschau sieht"), Type: "select",
			Options: []string{content.LinkPreviewViewer, content.LinkPreviewStored}, Default: content.LinkPreviewViewer,
			OptionLabels: map[string]map[string]string{
				content.LinkPreviewViewer: lm("Only those allowed: each reader with their own connection", "Nur Berechtigte: jede Person mit ihrer eigenen Verbindung"),
				content.LinkPreviewStored: lm("Stored for all: everyone who may read the page sees what your connection shows now",
					"Für alle gespeichert: Alle, die die Seite lesen dürfen, sehen, was Ihre Verbindung jetzt zeigt"),
			}},
		{Name: "guests", Labels: lm("Stored for all: guests see it too", "Für alle gespeichert: auch Gäste sehen sie"), Type: "bool"},
	}
}

// maxPreviewURL is the longest address of the block.
const maxPreviewURL = 2048

// previewURL checks the address of the block: http or https with a host,
// without a user.
func previewURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if raw == "" || len(raw) > maxPreviewURL || err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return "", apperr.BadRequest("the address must be an http or https address with a host")
	}
	return raw, nil
}

func (linkPreview) Render(ctx context.Context, mc content.MacroContext) (string, error) {
	raw, err := previewURL(mc.Params["href"])
	if err != nil {
		return "", err
	}
	mode := mc.Params["mode"]
	if !content.ValidLinkPreviewMode(mode) {
		return "", apperr.BadRequest("who sees the preview: viewer or stored")
	}
	link := fmt.Sprintf(`<a href="%s" rel="noopener noreferrer" target="_blank">%s</a>`, esc(raw), esc(raw))
	if mode == content.LinkPreviewStored {
		var p *content.StoredLinkPreview
		if mc.Service != nil {
			if p, err = mc.Service.LinkPreviewOf(ctx, mc.RenderContext, raw); err != nil {
				return "", err
			}
		}
		if p == nil {
			return `<div class="ew-link-preview">` + link + `</div>`, nil
		}
		var b strings.Builder
		b.WriteString(`<div class="ew-link-preview ew-link-preview-card">`)
		fmt.Fprintf(&b, `<a class="ew-link-preview-title" href="%s" rel="noopener noreferrer" target="_blank">%s</a>`, esc(raw), esc(firstNonEmpty(p.Title, raw)))
		if p.Status != "" {
			fmt.Fprintf(&b, ` <span class="ew-badge">%s</span>`, esc(p.Status))
		}
		if p.Description != "" {
			fmt.Fprintf(&b, `<p class="ew-link-preview-text">%s</p>`, esc(p.Description))
		}
		day := p.FetchedAt.UTC().Format("2006-01-02")
		fmt.Fprintf(&b, `<p class="ew-muted ew-link-preview-date">%s <time datetime="%s">%s</time></p></div>`,
			esc(tr(mc.Lang, "As of", "Stand:")), day, day)
		return b.String(), nil
	}
	// only those allowed: a signed-in reader's browser asks for it
	if mc.Principal == nil || mc.Principal.UserID <= 0 {
		return `<div class="ew-link-preview">` + link + `</div>`, nil
	}
	return fmt.Sprintf(`<div class="ew-link-preview" data-link-preview="%s" data-element="%d">%s</div>`, esc(raw), mc.ElementID, link), nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
