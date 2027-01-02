package mail

import (
	"html"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"unicode"

	"github.com/microcosm-cc/bluemonday"
)

// htmlPolicy cleans HTML that others wrote for an e-mail (SDK plugins):
// text formatting, lists, tables, links (http, https, mailto), pictures
// that are parts of the message (cid:) and the inline styles the editor of
// the wiki produces. Nothing is loaded from other servers: a remote image
// would tell its sender when and where the mail was read. No scripts, no
// style sheets, no url() in styles, nothing that moves a part over another
// (position, z-index, transform), so no part can cover the rest, for
// example the link to leave a list.
var htmlPolicy = sync.OnceValue(func() *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowElements("p", "br", "hr", "b", "strong", "i", "em", "u", "s", "small", "sub", "sup", "code", "pre", "blockquote",
		"h1", "h2", "h3", "h4", "h5", "h6", "ul", "ol", "li", "dl", "dt", "dd",
		"table", "thead", "tbody", "tfoot", "tr", "th", "td", "caption", "span", "div", "mark", "figure", "figcaption")
	p.AllowAttrs("href").OnElements("a")
	p.AllowURLSchemes("http", "https", "mailto")
	// a picture of the message itself: cid:<Content-ID>
	p.AllowURLSchemeWithCustomPolicy("cid", func(u *url.URL) bool { return ContentIDValid(u.Opaque) })
	p.AllowAttrs("src").Matching(cidSrcRe).OnElements("img")
	p.AllowAttrs("alt").OnElements("img")
	p.AllowAttrs("width", "height").Matching(pixelsRe).OnElements("img", "table", "td", "th")
	p.RequireParseableURLs(true)
	p.RequireNoFollowOnLinks(true)
	p.AllowAttrs("colspan", "rowspan", "scope").OnElements("th", "td")
	// tables as columns for mail programs (their old attributes)
	p.AllowAttrs("align").Matching(regexp.MustCompile(`^(left|right|center)$`)).OnElements("table", "td", "th", "div", "p", "img")
	p.AllowAttrs("valign").Matching(regexp.MustCompile(`^(top|middle|bottom)$`)).OnElements("td", "th", "tr")
	p.AllowAttrs("bgcolor").Matching(colorRe).OnElements("table", "td", "th", "tr")
	p.AllowAttrs("cellpadding", "cellspacing", "border").Matching(regexp.MustCompile(`^[0-9]{1,2}$`)).OnElements("table")
	p.AllowAttrs("role").Matching(regexp.MustCompile(`^presentation$`)).OnElements("table")
	for prop, re := range mailStyleValues {
		p.AllowStyles(prop).Matching(re).Globally()
	}
	return p
})

var (
	cidSrcRe  = regexp.MustCompile(`^cid:[A-Za-z0-9._-]{1,64}@[A-Za-z0-9.-]{1,100}$`)
	pixelsRe  = regexp.MustCompile(`^[0-9]{1,4}%?$`)
	colorExpr = `(#[0-9a-fA-F]{3,8}|rgba?\(\s*[0-9]{1,3}%?\s*,\s*[0-9]{1,3}%?\s*,\s*[0-9]{1,3}%?\s*(,\s*(0|1|0?\.[0-9]{1,3})\s*)?\)|[a-zA-Z]{3,20})`
	colorRe   = regexp.MustCompile(`^` + colorExpr + `$`)
	lenExpr   = `(0|auto|-?[0-9]{1,4}(\.[0-9]{1,3})?(px|em|rem|%|pt))`
	// one to four lengths (margin: 0 auto 8px)
	lengthsRe = regexp.MustCompile(`^` + lenExpr + `( ` + lenExpr + `){0,3}$`)
	lengthRe  = regexp.MustCompile(`^` + lenExpr + `$`)
	// border: width, style and color in any order
	borderPart = `(0|[0-9]{1,2}(\.[0-9]{1,2})?(px|em|pt)|none|solid|dashed|dotted|double|` + colorExpr + `)`
	borderRe   = regexp.MustCompile(`^` + borderPart + `( ` + borderPart + `){0,2}$`)
)

// mailStyleValues are the inline styles an e-mail of a plugin may carry,
// each with the pattern of its value: what the editor of the wiki produces
// (colors, backgrounds, fonts, spacing, borders, alignment, widths).
var mailStyleValues = map[string]*regexp.Regexp{
	"color":            colorRe,
	"background-color": colorRe,
	"background":       colorRe, // a color only: no url(), no gradients
	"font-size":        regexp.MustCompile(`^(` + lenExpr[1:len(lenExpr)-1] + `|small|medium|large|x-large|xx-large|smaller|larger)$`),
	"font-weight":      regexp.MustCompile(`^(normal|bold|bolder|lighter|[1-9]00)$`),
	"font-style":       regexp.MustCompile(`^(normal|italic)$`),
	"font-family":      regexp.MustCompile(`^[A-Za-z0-9 ,'-]{1,200}$`),
	"text-align":       regexp.MustCompile(`^(left|right|center|justify|start|end)$`),
	"text-decoration":  regexp.MustCompile(`^(none|underline|line-through|overline)( (underline|line-through|overline))*$`),
	"line-height":      regexp.MustCompile(`^(normal|[0-9]{1,2}(\.[0-9]{1,3})?|` + lenExpr[1:len(lenExpr)-1] + `)$`),
	"vertical-align":   regexp.MustCompile(`^(top|middle|bottom|baseline|sub|super)$`),
	"white-space":      regexp.MustCompile(`^(normal|nowrap|pre|pre-wrap|pre-line)$`),
	"border-collapse":  regexp.MustCompile(`^(collapse|separate)$`),
	"overflow":         regexp.MustCompile(`^(auto|hidden|visible)$`),
	"margin":           lengthsRe, "margin-top": lengthRe, "margin-right": lengthRe, "margin-bottom": lengthRe, "margin-left": lengthRe,
	"padding": lengthsRe, "padding-top": lengthRe, "padding-right": lengthRe, "padding-bottom": lengthRe, "padding-left": lengthRe,
	"border": borderRe, "border-top": borderRe, "border-right": borderRe, "border-bottom": borderRe, "border-left": borderRe,
	"border-radius": lengthsRe,
	"width":         lengthRe, "max-width": lengthRe, "min-width": lengthRe, "height": lengthRe,
}

// SanitizeHTML cleans HTML of others for an e-mail.
func SanitizeHTML(s string) string { return htmlPolicy().Sanitize(s) }

// PreheaderHTML is the hidden start of an HTML part with the preview text
// that mail programs show next to the subject: plain text (escaped, one
// line of at most 200 characters), not shown in the message itself and
// hidden from screen readers, which read the message. The wiki adds it
// after cleaning, so its styles are its own.
func PreheaderHTML(text string) string {
	text = strings.Join(strings.FieldsFunc(text, unicode.IsControl), " ")
	if r := []rune(text); len(r) > 200 {
		text = string(r[:200])
	}
	return `<div style="display:none;max-height:0;max-width:0;overflow:hidden;opacity:0;mso-hide:all" aria-hidden="true">` + html.EscapeString(text) + `</div>`
}
