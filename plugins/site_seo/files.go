package site_seo

import (
	"bytes"
	"context"
	"encoding/xml"
	"slices"
	"strconv"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/content"
)

// closedAreas are the addresses of the application that are no pages for
// search engines: its own views (search, settings, administration), the
// sign-in and the health checks ("$" ends a path, RFC 9309: /login$ does
// not close a page /login-help). The API stays open unless the settings
// close it: a search engine that renders a page loads its content and
// pictures from there.
var closedAreas = []string{"/" + content.AppPrefix + "/", "/admin$", "/login$", "/logout$", "/healthz$", "/readyz$", "/tls-allowed$"}

// robots builds robots.txt: everything closed while guests see nothing,
// else the closed areas, the own closed paths and the sitemap.
func (s *site) robots(ctx context.Context, set settings, _ int) ([]byte, error) {
	open, err := s.guestsSeeSomething(ctx)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString("User-agent: *\n")
	if !open {
		b.WriteString("Disallow: /\n")
		return b.Bytes(), nil
	}
	for _, p := range closedAreas {
		b.WriteString("Disallow: " + p + "\n")
	}
	if set.apiClosed {
		b.WriteString("Disallow: /api/\n")
	}
	for _, p := range set.disallow {
		b.WriteString("Disallow: " + p + "\n")
	}
	if !set.noSitemap && s.base() != "" {
		b.WriteString("\nSitemap: " + s.base() + "/sitemap.xml\n")
	}
	return b.Bytes(), nil
}

// guestsSeeSomething reports whether a guest may read any category or page.
func (s *site) guestsSeeSomething(ctx context.Context) (bool, error) {
	f, err := s.host.ACL.ElementFilter(ctx, nil, acl.View)
	if err != nil {
		return false, err
	}
	return f.All || len(f.Cats) > 0 || len(f.Extra) > 0, nil
}

// entry is one address of the sitemap.
type entry struct {
	typ      string // element or category
	id       int64
	modified time.Time
	langs    []string // the languages it is written in
}

// sitemap builds sitemap.xml with what guests may read. Up to one part
// (site.seo.sitemap_part addresses, at most 50,000 by sitemaps.org) it is
// that part; above, it is an index of the parts
// /sitemap.xml?part=1 … (part > 0 builds that part). There is none (nil)
// while it is switched off, the address of the wiki is not set, guests
// see nothing or the part does not exist.
func (s *site) sitemap(ctx context.Context, set settings, part int) ([]byte, error) {
	if set.noSitemap || s.base() == "" {
		return nil, nil
	}
	if open, err := s.guestsSeeSomething(ctx); err != nil || !open {
		return nil, err
	}
	most := int(s.host.Limit(id + ".sitemap_max"))
	// every entry gives at most one address per language: a part of size
	// per never holds more than site.seo.sitemap_part addresses
	per := max(1, int(s.host.Limit(id+".sitemap_part"))/max(1, len(s.host.Content.Languages())))
	total, newest, err := s.guestCount(ctx, most)
	if err != nil {
		return nil, err
	}
	parts := (total + per - 1) / per
	switch {
	case part == 0 && parts > 1:
		return s.sitemapIndex(parts, newest), nil
	case part == 0:
		part = 1
	case part > parts:
		return nil, nil
	}
	entries, err := s.guestEntries(ctx, most, (part-1)*per, per)
	if err != nil {
		return nil, err
	}
	paths := map[string]map[int64]map[string]string{}
	for _, typ := range []string{"category", "element"} {
		var ids []int64
		for _, e := range entries {
			if e.typ == typ {
				ids = append(ids, e.id)
			}
		}
		m, err := s.host.Content.PathsMany(ctx, typ, ids)
		if err != nil {
			return nil, err
		}
		paths[typ] = m
	}
	langs := s.host.Content.Languages()
	def := s.host.Content.DefaultLanguage()
	var b bytes.Buffer
	b.WriteString(xml.Header)
	b.WriteString(`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:xhtml="http://www.w3.org/1999/xhtml">` + "\n")
	seen := map[string]bool{}
	for _, e := range entries {
		addrs, langOf := addresses(e, paths[e.typ][e.id], langs, def)
		for _, a := range addrs {
			if seen[a] {
				continue
			}
			seen[a] = true
			b.WriteString("<url><loc>")
			escape(&b, s.base()+a)
			b.WriteString("</loc><lastmod>" + e.modified.UTC().Format(time.RFC3339) + "</lastmod>")
			if len(addrs) > 1 {
				for _, x := range addrs {
					b.WriteString(`<xhtml:link rel="alternate" hreflang="`)
					escape(&b, langOf[x])
					b.WriteString(`" href="`)
					escape(&b, s.base()+x)
					b.WriteString(`"/>`)
				}
			}
			b.WriteString("</url>\n")
		}
	}
	b.WriteString("</urlset>\n")
	return b.Bytes(), nil
}

// sitemapIndex lists the parts of a large sitemap.
func (s *site) sitemapIndex(parts int, newest time.Time) []byte {
	var b bytes.Buffer
	b.WriteString(xml.Header)
	b.WriteString(`<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")
	for i := 1; i <= parts; i++ {
		b.WriteString("<sitemap><loc>")
		escape(&b, s.base()+"/sitemap.xml?part="+strconv.Itoa(i))
		b.WriteString("</loc><lastmod>" + newest.UTC().Format(time.RFC3339) + "</lastmod></sitemap>\n")
	}
	b.WriteString("</sitemapindex>\n")
	return b.Bytes()
}

// addresses returns the distinct addresses of an entry, in the order of
// the configured languages, and the language each one is for. Only the
// languages the entry is written in count (its titles): an address is
// never claimed for a language the page lacks. Two languages with the
// same address give one address (for the first of them). Without a
// readable path the lasting link (/e/12, /c/7) is the address.
func addresses(e entry, byLang map[string]string, langs []string, def string) ([]string, map[string]string) {
	var out []string
	langOf := map[string]string{}
	for _, l := range langs {
		if !slices.Contains(e.langs, l) {
			continue
		}
		a := byLang[l]
		if a == "" {
			a = byLang[def]
		}
		if a == "" {
			a = "/" + e.typ[:1] + "/" + strconv.FormatInt(e.id, 10)
		}
		if _, ok := langOf[a]; !ok {
			langOf[a] = l
			out = append(out, a)
		}
	}
	if len(out) == 0 { // titles in no configured language
		a := byLang[def]
		if a == "" {
			a = "/" + e.typ[:1] + "/" + strconv.FormatInt(e.id, 10)
		}
		out, langOf[a] = []string{a}, def
	}
	return out, langOf
}

func escape(b *bytes.Buffer, v string) { _ = xml.EscapeText(b, []byte(v)) }

// guestQuery returns the query of the categories and pages a guest may
// read, the newest most of them: never deleted, hidden or archived ones
// (also not below such a category), never personal areas, never blocks
// (they are hidden), never those marked "do not index". Columns: type, id, last change, languages.
func (s *site) guestQuery(ctx context.Context, most int) (string, []any, bool, error) {
	f, err := s.host.ACL.ElementFilter(ctx, nil, acl.View)
	if err != nil {
		return "", nil, false, err
	}
	if !(f.All || len(f.Cats) > 0 || len(f.Extra) > 0) {
		return "", nil, false, nil
	}
	// a category is listed when no category above it (or itself) is
	// deleted, hidden (except the site root, which is always hidden),
	// archived or personal
	const listed = `NOT EXISTS (SELECT 1 FROM categories a WHERE a.path @> c.path
		AND (a.deleted_at IS NOT NULL OR (a.hidden AND NOT a.site) OR a.archived_at IS NOT NULL OR a.personal_root))`
	args := []any{}
	cond := f.SQL("e", &args)
	args = append(args, f.All, f.Cats, most)
	n := len(args)
	// acl: filtered (ElementFilter of a guest; categories by their view permission)
	q := `SELECT 'element' AS typ, e.id, e.updated_at AS modified, ARRAY(SELECT jsonb_object_keys(e.titles)) AS langs FROM elements e JOIN categories c ON c.id = e.category_id
		WHERE e.deleted_at IS NULL AND NOT e.hidden AND ` + cond + ` AND ` + listed + `
		AND NOT EXISTS (SELECT 1 FROM plugin_seo_pages sp WHERE sp.element_id = e.id AND sp.noindex)
		UNION ALL
		SELECT 'category', c.id, c.updated_at, ARRAY(SELECT jsonb_object_keys(c.titles)) FROM categories c
		WHERE ($` + strconv.Itoa(n-2) + ` OR c.id = ANY($` + strconv.Itoa(n-1) + `::bigint[])) AND ` + listed + `
		AND NOT EXISTS (SELECT 1 FROM plugin_seo_pages sp WHERE sp.category_id = c.id AND sp.noindex)
		ORDER BY 3 DESC, 2 DESC LIMIT $` + strconv.Itoa(n)
	return q, args, true, nil
}

// guestCount returns how many entries the sitemap has (at most most) and
// the newest change among them.
func (s *site) guestCount(ctx context.Context, most int) (int, time.Time, error) {
	q, args, ok, err := s.guestQuery(ctx, most)
	if err != nil || !ok {
		return 0, time.Time{}, err
	}
	var n int
	var newest *time.Time
	// acl: filtered (ElementFilter of a guest; categories by their view permission)
	if err := s.host.DB.QueryRow(ctx, `SELECT count(*), max(modified) FROM (`+q+`) x`, args...).Scan(&n, &newest); err != nil {
		return 0, time.Time{}, err
	}
	if newest == nil {
		return n, time.Time{}, nil
	}
	return n, *newest, nil
}

// guestEntries returns the entries from offset on, at most limit, in a
// lasting order (by type and id), so that the parts of a large sitemap
// do not shift when pages change.
func (s *site) guestEntries(ctx context.Context, most, offset, limit int) ([]entry, error) {
	q, args, ok, err := s.guestQuery(ctx, most)
	if err != nil || !ok {
		return nil, err
	}
	args = append(args, offset, limit)
	n := len(args)
	// acl: filtered (ElementFilter of a guest; categories by their view permission)
	rows, err := s.host.DB.Query(ctx, `SELECT typ, id, modified, langs FROM (`+q+`) x ORDER BY typ, id OFFSET $`+strconv.Itoa(n-1)+` LIMIT $`+strconv.Itoa(n), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []entry
	for rows.Next() {
		var e entry
		if err := rows.Scan(&e.typ, &e.id, &e.modified, &e.langs); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
