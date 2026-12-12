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
// not close a page /login-help). The API stays open: a search engine that
// renders a page loads its content and pictures from there.
var closedAreas = []string{"/" + content.AppPrefix + "/", "/admin$", "/login$", "/logout$", "/healthz$", "/readyz$", "/tls-allowed$"}

// robots builds robots.txt: everything closed while guests see nothing,
// else the closed areas, the own closed paths and the sitemap.
func (s *site) robots(ctx context.Context, set settings) ([]byte, error) {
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

// sitemap builds sitemap.xml with what guests may read. There is none
// (nil) while it is switched off, the address of the wiki is not set or
// guests see nothing.
func (s *site) sitemap(ctx context.Context, set settings) ([]byte, error) {
	if set.noSitemap || s.base() == "" {
		return nil, nil
	}
	if open, err := s.guestsSeeSomething(ctx); err != nil || !open {
		return nil, err
	}
	entries, err := s.guestEntries(ctx, int(s.host.Limit(id+".sitemap_max")))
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
	limit := int(s.host.Limit(id + ".sitemap_max"))
	for _, e := range entries {
		addrs, langOf := addresses(e, paths[e.typ][e.id], langs, def)
		for _, a := range addrs {
			if seen[a] || len(seen) == limit {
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

// guestEntries returns the categories and pages a guest may read, newest
// first, at most max: never deleted, hidden or archived ones (also not
// below such a category), never personal areas, never blocks (they are
// hidden).
func (s *site) guestEntries(ctx context.Context, max int) ([]entry, error) {
	f, err := s.host.ACL.ElementFilter(ctx, nil, acl.View)
	if err != nil {
		return nil, err
	}
	if !(f.All || len(f.Cats) > 0 || len(f.Extra) > 0) {
		return nil, nil
	}
	// a category is listed when no category above it (or itself) is
	// deleted, hidden (except the site root, which is always hidden),
	// archived or personal
	const listed = `NOT EXISTS (SELECT 1 FROM categories a WHERE a.path @> c.path
		AND (a.deleted_at IS NOT NULL OR (a.hidden AND NOT a.site) OR a.archived_at IS NOT NULL OR a.personal_root))`
	args := []any{}
	cond := f.SQL("e", &args)
	args = append(args, f.All, f.Cats, max)
	n := len(args)
	q := `SELECT 'element', e.id, e.updated_at, ARRAY(SELECT jsonb_object_keys(e.titles)) FROM elements e JOIN categories c ON c.id = e.category_id
		WHERE e.deleted_at IS NULL AND NOT e.hidden AND ` + cond + ` AND ` + listed + `
		UNION ALL
		SELECT 'category', c.id, c.updated_at, ARRAY(SELECT jsonb_object_keys(c.titles)) FROM categories c
		WHERE ($` + strconv.Itoa(n-2) + ` OR c.id = ANY($` + strconv.Itoa(n-1) + `::bigint[])) AND ` + listed + `
		ORDER BY 3 DESC, 2 DESC LIMIT $` + strconv.Itoa(n)
	// acl: filtered (ElementFilter of a guest; categories by their view permission)
	rows, err := s.host.DB.Query(ctx, q, args...)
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
