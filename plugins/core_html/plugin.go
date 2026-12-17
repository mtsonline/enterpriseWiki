// Package core_html provides the "core.html" element type: rich text pages
// stored as sanitized HTML or as Markdown.
//
// Other plugins can build on it by embedding Type (see plugins/example_notice).
package core_html

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"html"
	"io/fs"
	"net/http"
	"regexp"
	"strings"

	"github.com/microcosm-cc/bluemonday"
	xhtml "golang.org/x/net/html"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	"github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/markdown"
)

//go:embed plugin.json
var manifest []byte

//go:embed locales/*.json
var locales embed.FS

// Plugin is the core.html plugin.
type Plugin struct{}

func init() { coreplugin.Register(&Plugin{}) }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { sub, _ := fs.Sub(locales, "locales"); return sub }

// Setup registers the element type.
func (p *Plugin) Setup(h *coreplugin.Host) error {
	h.RegisterElementType(&Type{})
	// Conversions for the editors (no macro is executed): the simple editor
	// edits HTML with macro placeholders, both save Markdown.
	h.BodyLimit("POST", "/edit-html", limits.RequestContentKB)
	h.BodyLimit("POST", "/to-markdown", limits.RequestContentKB)
	// action: core.html.to_html
	h.Handle("POST", "/edit-html", func(w http.ResponseWriter, r *http.Request) (any, error) {
		src, err := convertInput(r)
		if err != nil {
			return nil, err
		}
		return map[string]string{"html": ToHTML(&Body{Format: "markdown", Source: src})}, nil
	})
	// action: core.html.to_markdown
	h.Handle("POST", "/to-markdown", func(w http.ResponseWriter, r *http.Request) (any, error) {
		src, err := convertInput(r)
		if err != nil {
			return nil, err
		}
		return map[string]string{"markdown": markdown.FromHTML(policy.Sanitize(src))}, nil
	})
	if h.DB != nil && h.Content != nil && h.Workers != nil {
		registerConversion(h)
	}
	if h.Content != nil {
		registerTasks(h)
	}
	return nil
}

// convertInput reads {"source": "..."} of a conversion request (signed-in
// users only, at most MaxSize).
func convertInput(r *http.Request) (string, error) {
	if p := identity.From(r.Context()); p == nil || p.UserID == 0 && !p.InProcess() {
		return "", apperr.ErrUnauthorized
	}
	r.Body = http.MaxBytesReader(nil, r.Body, MaxSize+4096)
	var in struct {
		Source string `json:"source"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return "", err
	}
	return in.Source, nil
}

// Body is the stored content of a core.html element.
type Body struct {
	Format string `json:"format"` // html | markdown
	Source string `json:"source"`
}

// MaxSize is the maximum size of a page source.
const MaxSize = 2 << 20

// Policy returns the sanitizer used for all rich text.
func Policy() *bluemonday.Policy { return richText(true) }

// CommentPolicy returns the sanitizer of comments. Anyone who may comment
// writes them, guests too, so they get less than pages: no macro markup
// (comments hold no blocks), no ids (a comment never takes an anchor of
// the page), classes only for the language of code (a comment cannot look
// like a part of the wiki), and links with rel="nofollow ugc".
func CommentPolicy() *bluemonday.Policy {
	p := richText(false)
	p.RequireNoFollowOnLinks(true) // as the UGC policy already does: a rule here
	return p
}

// richText is the sanitizer of pages (page) or of comments.
func richText(page bool) *bluemonday.Policy {
	p := bluemonday.UGCPolicy()
	if page {
		p.AllowAttrs("class").Matching(bluemonday.SpaceSeparatedTokens).Globally()
		p.AllowAttrs("id").Matching(bluemonday.Paragraph).OnElements("h1", "h2", "h3", "h4", "h5", "h6")
	} else {
		p.AllowAttrs("class").Matching(regexp.MustCompile(`^language-[A-Za-z0-9+#._-]{1,40}$`)).OnElements("code")
	}
	p.AllowAttrs("data-type", "data-checked").OnElements("ul", "li")
	// code blocks: the info of the editor ("go lines") and line numbers
	p.AllowAttrs("data-lang").Matching(regexp.MustCompile(`^[A-Za-z0-9+#._ -]{0,40}$`)).OnElements("pre")
	p.AllowAttrs("data-lines").Matching(regexp.MustCompile(`^$`)).OnElements("pre")
	p.AllowAttrs("type", "checked", "disabled").OnElements("input")
	p.AllowElements("input", "mark", "figure", "figcaption", "u", "s", "kbd")
	// a numbered list that does not begin at 1 (Markdown "3. item")
	p.AllowAttrs("start").Matching(regexp.MustCompile(`^[1-9][0-9]{0,8}$`)).OnElements("ol")
	if page {
		// macros: <div data-macro="name" data-params='{"k":"v"}'>body</div>
		p.AllowAttrs("data-macro").Matching(regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)).OnElements("div", "span")
		p.AllowAttrs("data-params").Matching(regexp.MustCompile(`^[\s\S]*$`)).OnElements("div", "span")
	}
	p.AllowAttrs("colspan", "rowspan", "scope").OnElements("td", "th")
	// a free background of a table cell (see cellColors)
	p.AllowAttrs("data-ew-bg").Matching(regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)).OnElements("td", "th")
	p.RequireNoReferrerOnLinks(true)
	p.AddTargetBlankToFullyQualifiedLinks(true)
	return p
}

var (
	policy        = Policy()
	commentPolicy = CommentPolicy()
)

// CommentHTML renders the Markdown of a comment to sanitized HTML as it is
// shown under a page: see CommentSanitized and commentShown.
func CommentHTML(src string) string { return commentShown(CommentSanitized(src)) }

// CommentSanitized renders the Markdown of a comment to sanitized HTML
// (CommentPolicy), before it is fitted into the page. The import compares
// the HTML of a comment with this.
func CommentSanitized(src string) string {
	out, err := markdown.CommentToHTML(src)
	if err != nil {
		return "<pre>" + html.EscapeString(src) + "</pre>"
	}
	return cellColors(commentPolicy.Sanitize(out))
}

// commentShown fits sanitized HTML of a comment into the page:
//   - it removes the attributes that name an element (id, name, usemap).
//     The rich text policy allows them on every element; a comment must
//     never clobber a name of the page or of its scripts.
//   - headings go two levels down (h1 becomes h3, at most h6): the
//     comments are a section with a heading of level 2 (WCAG 1.3.1).
func commentShown(src string) string {
	if !strings.Contains(src, "id=") && !strings.Contains(src, "name=") && !strings.Contains(src, "usemap=") && !strings.Contains(src, "<h") {
		return src
	}
	z := xhtml.NewTokenizer(strings.NewReader(src))
	var b strings.Builder
	for {
		tt := z.Next()
		if tt == xhtml.ErrorToken {
			return b.String()
		}
		if tt != xhtml.StartTagToken && tt != xhtml.SelfClosingTagToken && tt != xhtml.EndTagToken {
			b.Write(z.Raw())
			continue
		}
		tok := z.Token()
		changed := false
		if lower, ok := commentHeading[tok.Data]; ok {
			tok.Data, changed = lower, true
		}
		attrs := tok.Attr[:0]
		for _, a := range tok.Attr {
			if a.Key != "id" && a.Key != "name" && a.Key != "usemap" {
				attrs = append(attrs, a)
			}
		}
		if len(attrs) != len(tok.Attr) {
			tok.Attr, changed = attrs, true
		}
		if !changed {
			b.Write(z.Raw())
			continue
		}
		tok.DataAtom = 0
		b.WriteString(tok.String())
	}
}

// commentHeading is the level of a heading in a comment as shown.
var commentHeading = map[string]string{"h1": "h3", "h2": "h4", "h3": "h5", "h4": "h6", "h5": "h6"}

// Type implements content.ElementType for rich text.
type Type struct{}

// TypeID implements content.ElementType.
func (t *Type) TypeID() string { return "core.html" }

// Labels implements content.ElementType.
func (t *Type) Labels() map[string]string {
	return map[string]string{"en": "Page", "de": "Seite"}
}

// EmptyBody implements content.ElementType.
func (t *Type) EmptyBody() json.RawMessage {
	return json.RawMessage(`{"format":"markdown","source":""}`)
}

// ConvertsFrom implements content.Convertible: shared notes have the same
// body and may become a page. A type that embeds Type declares its own
// list (it would inherit this one otherwise).
func (t *Type) ConvertsFrom() []string { return []string{"content.notes"} }

// Decode parses and validates a body.
func Decode(raw json.RawMessage) (*Body, error) {
	var b Body
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&b); err != nil {
		return nil, errors.New("body must be {\"format\": \"html\"|\"markdown\", \"source\": \"...\"}")
	}
	if b.Format == "" {
		b.Format = "html"
	}
	if b.Format != "html" && b.Format != "markdown" {
		return nil, errors.New("format must be html or markdown")
	}
	if len(b.Source) > MaxSize {
		return nil, errors.New("content too large (max 2 MB)")
	}
	return &b, nil
}

// Normalize implements content.ElementType: pages are always stored as
// Markdown; HTML (old editor, API clients) is sanitized and converted.
func (t *Type) Normalize(raw json.RawMessage) (json.RawMessage, error) {
	b, err := Decode(raw)
	if err != nil {
		return nil, err
	}
	if b.Format == "html" {
		b.Source, b.Format = markdown.FromHTML(policy.Sanitize(b.Source)), "markdown"
		if len(b.Source) > MaxSize {
			return nil, errors.New("content too large (max 2 MB)")
		}
	}
	return json.Marshal(b)
}

// ToHTML converts a body to sanitized HTML.
func ToHTML(b *Body) string {
	if b.Format == "markdown" {
		out, err := markdown.ToHTML(b.Source)
		if err != nil {
			return "<pre>" + html.EscapeString(b.Source) + "</pre>"
		}
		return cellColors(policy.Sanitize(out))
	}
	return cellColors(policy.Sanitize(b.Source))
}

// MacroHTML implements content.MacroHTMLer: the HTML in which the core
// finds the blocks with data (reports).
func (t *Type) MacroHTML(raw json.RawMessage) (string, bool) {
	b, err := Decode(raw)
	if err != nil {
		return "", false
	}
	return ToHTML(b), true
}

// Render implements content.ElementType. Macros are rendered with the
// permissions of the viewer.
func (t *Type) Render(ctx context.Context, rc content.RenderContext, raw json.RawMessage) (string, error) {
	b, err := Decode(raw)
	if err != nil {
		return "", err
	}
	out := labelTasks(ToHTML(b), rc.Lang)
	if rc.Service != nil {
		out = rc.Service.RenderMacros(ctx, rc, out)
	}
	return out, nil
}

// checkboxes of task lists as rendered and sanitized (GFM: "- [x] done")
var taskBox = regexp.MustCompile(`<input( checked="")? disabled="" type="checkbox"/?>`)

var taskLabels = map[string][2]string{"en": {"Not done", "Done"}, "de": {"Offen", "Erledigt"}}

// labelTasks gives the checkboxes of task lists an accessible name (WCAG
// 4.1.2); they are read-only.
func labelTasks(s, lang string) string {
	l, ok := taskLabels[lang]
	if !ok {
		l = taskLabels["en"]
	}
	return taskBox.ReplaceAllStringFunc(s, func(m string) string {
		if strings.Contains(m, "checked") {
			return `<input checked="" disabled="" type="checkbox" aria-label="` + l[1] + `">`
		}
		return `<input disabled="" type="checkbox" aria-label="` + l[0] + `">`
	})
}

var strict = bluemonday.StrictPolicy()

// Text implements content.ElementType.
func (t *Type) Text(raw json.RawMessage) string {
	b, err := Decode(raw)
	if err != nil {
		return ""
	}
	h := ToHTML(b)
	// keep word boundaries between blocks
	h = strings.NewReplacer("</p>", "</p> ", "<br>", " ", "</li>", "</li> ", "</h1>", "</h1> ", "</h2>", "</h2> ", "</h3>", "</h3> ", "</td>", "</td> ").Replace(h)
	return strings.Join(strings.Fields(html.UnescapeString(strict.Sanitize(h))), " ")
}
