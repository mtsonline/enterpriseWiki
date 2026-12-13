package content_blog

import (
	"context"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/content"
)

// article adds the schema.org data of a post to its head for guests
// (content.PageHeadHook): a BlogPosting with title, description, language,
// address and dates. A post is a page created through a blog. No author:
// search engines get no names of people from the wiki.
func (p *Plugin) article(ctx context.Context, hd *content.PageHead) {
	if hd.Type != "element" || hd.NoIndex {
		return
	}
	var created, updated time.Time
	var blogType string
	// acl: internal – the post is shown to a guest already (prerender);
	// only the type of the blog it was created through is read
	err := p.host.DB.QueryRow(ctx, `SELECT e.created_at, e.updated_at, b.type FROM elements e JOIN elements b ON b.id = e.owner_instance WHERE e.id = $1`, hd.ID).
		Scan(&created, &updated, &blogType)
	if err != nil || blogType != TypeID {
		return // no post of a blog (or not readable): nothing to add
	}
	base := strings.TrimRight(p.host.Config.Get().Server.BaseURL, "/")
	if base == "" {
		return
	}
	post := map[string]any{
		"@context":      "https://schema.org",
		"@type":         "BlogPosting",
		"headline":      hd.Title,
		"inLanguage":    hd.Lang,
		"datePublished": created.UTC().Format(time.RFC3339),
		"dateModified":  updated.UTC().Format(time.RFC3339),
	}
	if hd.Description != "" {
		post["description"] = hd.Description
	}
	if u := p.host.Content.Path(ctx, "element", hd.ID, hd.Lang); u != "" {
		post["url"] = base + u
	}
	hd.StructuredData = append(hd.StructuredData, post)
}
