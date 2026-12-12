package site_seo

import (
	"context"
	"strconv"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/content"
)

// structured adds the schema.org data of a page for guests: on the start
// page the website (its name and address), on every other
// page the path to it (BreadcrumbList) through the categories a guest may
// see. Kinds of content (articles, events, questions) add their own data
// in their plugins (content.PageHeadHook).
func (s *site) structured(ctx context.Context, h *content.PageHead, typ string) {
	base := s.base()
	if base == "" {
		return
	}
	if h.Type == "home" {
		name := s.host.Config.Get().UI.SiteName
		h.StructuredData = append(h.StructuredData, map[string]any{
			"@context": "https://schema.org",
			"@type":    "WebSite",
			"name":     name,
			"url":      base + "/",
		})
		return
	}
	crumbs, err := s.trail(ctx, typ, h.ID, h.Lang)
	if err != nil {
		s.host.Log.Warn("search engines: reading the path of a page failed", "type", typ, "id", h.ID, "err", err)
		return
	}
	if len(crumbs) == 0 {
		return
	}
	items := make([]map[string]any, 0, len(crumbs))
	for i, c := range crumbs {
		items = append(items, map[string]any{"@type": "ListItem", "position": i + 1, "name": c.name, "item": base + c.path})
	}
	h.StructuredData = append(h.StructuredData, map[string]any{
		"@context":        "https://schema.org",
		"@type":           "BreadcrumbList",
		"itemListElement": items,
	})
}

type crumb struct{ name, path string }

// trail returns the categories above a page (and the page itself) that a
// guest may see, from the top, with their names in lang and addresses. It
// stops at the first category a guest may not see: no name of a closed
// category is ever told.
func (s *site) trail(ctx context.Context, typ string, id int64, lang string) ([]crumb, error) {
	def := s.host.Content.DefaultLanguage()
	var cat int64
	var own map[string]string
	if typ == "element" {
		// acl: internal – the page is shown to a guest already (prerender)
		if err := s.host.DB.QueryRow(ctx, `SELECT category_id, titles FROM elements WHERE id = $1`, id).Scan(&cat, &own); err != nil {
			return nil, err
		}
	} else {
		cat = id
	}
	// acl: internal – each category is checked for guests below
	rows, err := s.host.DB.Query(ctx, `SELECT a.id, a.titles FROM categories c JOIN categories a ON a.path @> c.path
		WHERE c.id = $1 AND NOT a.site ORDER BY nlevel(a.path)`, cat)
	if err != nil {
		return nil, err
	}
	type node struct {
		id     int64
		titles map[string]string
	}
	var chain []node
	for rows.Next() {
		var n node
		if err := rows.Scan(&n.id, &n.titles); err != nil {
			rows.Close()
			return nil, err
		}
		chain = append(chain, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(chain))
	for _, n := range chain {
		ids = append(ids, n.id)
	}
	paths, err := s.host.Content.PathsMany(ctx, "category", ids)
	if err != nil {
		return nil, err
	}
	var out []crumb
	for _, n := range chain {
		if !s.host.ACL.Can(ctx, nil, n.id, acl.View) {
			return out, nil // a closed category: the trail ends here
		}
		out = append(out, crumb{name: pick(n.titles, lang, def), path: pathOr(paths[n.id], lang, def, "/c/"+strconv.FormatInt(n.id, 10))})
	}
	if typ == "element" {
		ep, err := s.host.Content.PathsMany(ctx, "element", []int64{id})
		if err != nil {
			return nil, err
		}
		out = append(out, crumb{name: pick(own, lang, def), path: pathOr(ep[id], lang, def, "/e/"+strconv.FormatInt(id, 10))})
	}
	return out, nil
}

func pick(m map[string]string, lang, def string) string {
	if v := m[lang]; v != "" {
		return v
	}
	if v := m[def]; v != "" {
		return v
	}
	for _, v := range m {
		if v != "" {
			return v
		}
	}
	return ""
}

func pathOr(m map[string]string, lang, def, lasting string) string {
	if v := m[lang]; v != "" {
		return v
	}
	if v := m[def]; v != "" {
		return v
	}
	return lasting
}
