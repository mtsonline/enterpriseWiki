package content

import (
	"context"
	"fmt"
	"html"
	"strconv"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
)

// Paging of lists from sources (macros, blog, FAQ …): the editor chooses
// the most entries in total ("limit", up to the setting lists.max_items)
// and whether the list is split into pages ("paginate") from how many
// entries on ("per_page"). Pages are changed without reloading: the
// browser asks GET /api/v1/elements/{id}/macro/{index}?page=N for the one
// macro again; without a script the links (?mp=INDEX-N) open the page.

// Paging is the resolved paging of one list.
type Paging struct {
	Limit    int  // most entries in total
	Paginate bool // split into pages
	PerPage  int  // entries per page (when paginating)
	Page     int  // current page (1 …)
}

// Offset is the first entry of the current page.
func (p Paging) Offset() int {
	if !p.Paginate {
		return 0
	}
	return (p.Page - 1) * p.PerPage
}

// Size is the number of entries to load for the current page.
func (p Paging) Size() int {
	if !p.Paginate {
		return p.Limit
	}
	return max(0, min(p.PerPage, p.Limit-p.Offset()))
}

// Pages is the number of pages for total entries.
func (p Paging) Pages(total int) int {
	total = min(total, p.Limit)
	if !p.Paginate || total <= p.PerPage {
		return 1
	}
	return (total + p.PerPage - 1) / p.PerPage
}

// ListParams are the macro parameters of paging (append to Params).
func ListParams(defLimit int) []MacroParam {
	lm := func(en, de string) map[string]string { return map[string]string{"en": en, "de": de} }
	return []MacroParam{
		{Name: "limit", Labels: lm("Most entries", "Höchstzahl Einträge"), Type: "number", Default: strconv.Itoa(defLimit)},
		{Name: "paginate", Labels: lm("Split into pages", "Auf Seiten aufteilen"), Type: "select", Options: []string{"no", "yes"}, Default: "no",
			OptionLabels: map[string]map[string]string{"no": lm("No", "Nein"), "yes": lm("Yes", "Ja")}},
		{Name: "per_page", Labels: lm("Entries per page (pages from this number on)", "Einträge pro Seite (Seiten ab dieser Anzahl)"), Type: "number", Default: "10"},
	}
}

// Paging reads the paging parameters of a macro; limit is bounded by the
// setting lists.max_items.
func (mc MacroContext) Paging(defLimit int) Paging {
	most := 1000
	if mc.Service != nil {
		most = mc.Service.MaxListItems()
	}
	num := func(k string, def, lo, hi int) int {
		v, err := strconv.Atoi(mc.Params[k])
		if err != nil || v < lo {
			return def
		}
		return min(v, hi)
	}
	p := Paging{Limit: num("limit", min(defLimit, most), 1, most), Paginate: mc.Params["paginate"] == "yes", PerPage: num("per_page", 10, 1, 200), Page: 1}
	if p.Paginate && mc.Page > 1 {
		p.Page = min(mc.Page, p.Pages(p.Limit))
	}
	return p
}

// Pager returns the page navigation of a macro list ("" for one page).
func (mc MacroContext) Pager(p Paging, total int) string {
	pages := p.Pages(total)
	if pages <= 1 || mc.ElementID <= 0 {
		return ""
	}
	de := mc.Lang == "de"
	label, prev, next, cur := "Pages", "Previous page", "Next page", "Page %d of %d"
	if de {
		label, prev, next, cur = "Seiten", "Vorherige Seite", "Nächste Seite", "Seite %d von %d"
	}
	link := func(n int, text, aria string, rel string) string {
		attrs := fmt.Sprintf(`href="?mp=%d-%d" data-macro-page="%d" data-macro-index="%d" data-element="%d"`, mc.Index, n, n, mc.Index, mc.ElementID)
		if aria != "" {
			attrs += ` aria-label="` + html.EscapeString(aria) + `"`
		}
		if rel != "" {
			attrs += ` rel="` + rel + `"`
		}
		if n == p.Page {
			attrs += ` aria-current="page"`
		}
		return `<li><a ` + attrs + `>` + html.EscapeString(text) + `</a></li>`
	}
	var b []byte
	b = fmt.Appendf(b, `<nav class="ew-pager" aria-label="%s"><p class="sr-only">%s</p><ul>`, html.EscapeString(label), html.EscapeString(fmt.Sprintf(cur, p.Page, pages)))
	if p.Page > 1 {
		b = append(b, link(p.Page-1, "‹", prev, "prev")...)
	}
	for n := 1; n <= pages; n++ {
		// first, last and two around the current page
		if n == 1 || n == pages || n >= p.Page-2 && n <= p.Page+2 {
			b = append(b, link(n, strconv.Itoa(n), fmt.Sprintf(cur, n, pages), "")...)
		} else if n == p.Page-3 || n == p.Page+3 {
			b = append(b, `<li aria-hidden="true">…</li>`...)
		}
	}
	if p.Page < pages {
		b = append(b, link(p.Page+1, "›", next, "next")...)
	}
	b = append(b, `</ul></nav>`...)
	return string(b)
}

// macroPage asks RenderMacros of one element for a page of one macro
// (and, with only, to render just that macro into out; with found, not to
// render it at all but to tell its name and parameters).
type macroPage struct {
	element int64
	index   int
	page    int
	only    bool
	out     *string
	found   *FoundMacro
}

// FoundMacro is a macro of an element as its page holds it.
type FoundMacro struct {
	Name   string
	Params map[string]string
	// Title and URL of the page the block stands on, in the language asked
	Title, URL string
}

type macroPageKey struct{}

// WithMacroPage returns a context in which element shows page of its
// macro number index.
func WithMacroPage(ctx context.Context, element int64, index, page int) context.Context {
	return context.WithValue(ctx, macroPageKey{}, &macroPage{element: element, index: index, page: page})
}

type sourceRefreshKey struct{}

// WithSourceRefresh returns a context in which lists from sources of
// plugins are read again, not taken from what is kept for the reader (the
// browser asks so after it showed a kept list).
func WithSourceRefresh(ctx context.Context) context.Context {
	return context.WithValue(ctx, sourceRefreshKey{}, true)
}

// guestKeyKey carries the session of a guest for lists from sources.
type guestKeyKey struct{}

// WithGuestKey lets a list from a source read through the connection of
// the wiki ask for the session of a guest: key returns the hash of the
// guest's session cookie, setting the cookie first if there is none (it
// is set only when such a list asks for it; decision of 16.12.2026).
func WithGuestKey(ctx context.Context, key func() string) context.Context {
	return context.WithValue(ctx, guestKeyKey{}, key)
}

// GuestKey returns the hash of the session of the guest of ctx ("" when
// the request has none and cannot get one).
func GuestKey(ctx context.Context) string {
	if f, _ := ctx.Value(guestKeyKey{}).(func() string); f != nil {
		return f()
	}
	return ""
}

// SourceRefresh reports whether lists from sources are to be read again.
func SourceRefresh(ctx context.Context) bool {
	v, _ := ctx.Value(sourceRefreshKey{}).(bool)
	return v
}

// MacroAt returns the name and parameters of the macro number index of an
// element, as the page holds it for the caller (GetElement checks the
// right to view; a page the caller may not see is not found, and so is a
// macro that is not there). Nothing is rendered.
func (s *Service) MacroAt(ctx context.Context, id int64, index int, lang string) (*FoundMacro, error) {
	found := &FoundMacro{}
	ctx = context.WithValue(ctx, macroPageKey{}, &macroPage{element: id, index: index, only: true, found: found})
	v, err := s.GetElement(ctx, id, lang, false)
	if err != nil {
		return nil, err
	}
	if found.Name == "" {
		return nil, apperr.NotFound("block")
	}
	found.Title, found.URL = v.Title, v.URL
	return found, nil
}

// RenderMacroPage renders only the macro number index of an element at a
// page (for the reader: GetElement checks the right to view).
func (s *Service) RenderMacroPage(ctx context.Context, id int64, index, page int, lang string) (string, error) {
	var out string
	ctx = context.WithValue(ctx, macroPageKey{}, &macroPage{element: id, index: index, page: page, only: true, out: &out})
	if _, err := s.GetElement(ctx, id, lang, false); err != nil {
		return "", err
	}
	return externalImages(s.cfg.Get(), out, lang), nil
}
