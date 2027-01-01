package content

import (
	"html"
	"regexp"
	"strings"
	"sync"

	"github.com/microcosm-cc/bluemonday"

	"github.com/mtsonline/enterprisewiki/internal/markdown"
)

// The description of a category is Markdown (decision of 31.12.2026),
// written with the editor and shown as a lead text: the formatting of text
// only (bold, italic, links, lists, quotes, code), no blocks, headings or
// pictures. It is kept as the person wrote it and cleaned each time it is
// shown; where only text fits (feeds, the description for search engines,
// lists of spaces) the text without formatting is used.

// descriptionPolicy keeps the formatting of text and nothing else: no
// pictures (an address of another site would tell it who reads the page),
// no blocks of the core (data-macro), no ids, classes or styles.
var descriptionPolicy = sync.OnceValue(func() *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowStandardURLs()
	p.AllowElements("p", "br", "strong", "em", "b", "i", "s", "del", "code", "blockquote", "ul", "ol", "li", "a")
	p.AllowAttrs("href").OnElements("a")
	p.AllowAttrs("start").Matching(regexp.MustCompile(`^[0-9]{1,6}$`)).OnElements("ol")
	// links to other sites: a new tab, no referrer, no follow for search
	// engines; links in the wiki stay plain
	p.RequireNoFollowOnLinks(false) // AllowStandardURLs asks it for every link
	p.RequireNoFollowOnFullyQualifiedLinks(true)
	p.RequireNoReferrerOnFullyQualifiedLinks(true)
	p.AddTargetBlankToFullyQualifiedLinks(true)
	return p
})

// DescriptionHTML renders the Markdown of a description to cleaned HTML.
func DescriptionHTML(src string) string {
	src = strings.TrimSpace(src)
	if src == "" {
		return ""
	}
	out, err := markdown.ToHTML(src)
	if err != nil {
		return "<p>" + html.EscapeString(src) + "</p>"
	}
	return strings.TrimSpace(descriptionPolicy().Sanitize(out))
}

var (
	descTags  = regexp.MustCompile(`<[^>]*>`)
	descSpace = regexp.MustCompile(`\s+`)
)

// DescriptionText is a description as text without formatting, on one line.
func DescriptionText(src string) string {
	h := DescriptionHTML(src)
	h = strings.NewReplacer("</p>", " ", "<br>", " ", "<br/>", " ", "</li>", " ").Replace(h)
	return strings.TrimSpace(descSpace.ReplaceAllString(html.UnescapeString(descTags.ReplaceAllString(h, "")), " "))
}

// DescriptionsHTML renders every language of a description map.
func DescriptionsHTML(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for lang, src := range m {
		if h := DescriptionHTML(src); h != "" {
			out[lang] = h
		}
	}
	return out
}

// WithDescriptionsHTML fills the shown form of the descriptions (for the
// API of the interface; lists of many categories leave it out).
func (c *Category) WithDescriptionsHTML() *Category {
	c.DescriptionsHTML = DescriptionsHTML(c.Descriptions)
	return c
}
