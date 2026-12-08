package mail

import (
	"sync"

	"github.com/microcosm-cc/bluemonday"
)

// htmlPolicy cleans HTML that others wrote for an e-mail (SDK plugins):
// text formatting, lists, tables and links (http, https, mailto) only. No
// images, styles or scripts: a remote image would tell its sender when
// and where the mail was read.
var htmlPolicy = sync.OnceValue(func() *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowElements("p", "br", "hr", "b", "strong", "i", "em", "u", "s", "small", "sub", "sup", "code", "pre", "blockquote",
		"h1", "h2", "h3", "h4", "h5", "h6", "ul", "ol", "li", "dl", "dt", "dd",
		"table", "thead", "tbody", "tfoot", "tr", "th", "td", "caption", "span", "div")
	p.AllowAttrs("href").OnElements("a")
	p.AllowURLSchemes("http", "https", "mailto")
	p.RequireParseableURLs(true)
	p.RequireNoFollowOnLinks(true)
	p.AllowAttrs("colspan", "rowspan", "scope").OnElements("th", "td")
	return p
})

// SanitizeHTML cleans HTML of others for an e-mail.
func SanitizeHTML(s string) string { return htmlPolicy().Sanitize(s) }
