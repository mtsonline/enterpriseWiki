package site_seo

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/auth"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
	"github.com/mtsonline/enterprisewiki/internal/safe"
)

// The largest CSV of redirects one import takes (bytes).
const maxImport = 2 << 20

// Redirect is an own redirect as the API shows it.
type Redirect struct {
	ID         int64      `json:"id"`
	From       string     `json:"from"`
	To         string     `json:"to"`          // the target as entered: /e/12, /c/7, a path or an address
	TargetType string     `json:"target_type"` // element, category, path or url
	Status     int        `json:"status"`
	Hits       int64      `json:"hits"`
	LastHitAt  *time.Time `json:"last_hit_at"`
}

// target is where a redirect leads, as stored.
type target struct {
	element, category int64
	url               string // a local path or an http(s) address
}

// hits counts the hits of redirects in memory and adds them to the
// database at most once a minute per node (every node counts its own
// requests, so this is no job of one node), so a crawler never makes a
// write per request. Counts of the last minute may be lost in a crash:
// they are statistics, not input of anybody.
type hits struct {
	mu       sync.Mutex
	n        map[int64]int64
	last     time.Time  // the last flush
	flushing sync.Mutex // one flush at a time
}

// add counts a hit and reports whether a flush is due.
func (h *hits) add(id int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.n == nil {
		h.n = map[int64]int64{}
	}
	h.n[id]++
	if time.Since(h.last) < time.Minute && len(h.n) < 10000 {
		return false
	}
	h.last = time.Now()
	return true
}

func (h *hits) take() map[int64]int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := h.n
	h.n = nil
	return n
}

// flushHits writes the counted hits.
func (s *site) flushHits(ctx context.Context) error {
	s.hits.flushing.Lock()
	defer s.hits.flushing.Unlock()
	n := s.hits.take()
	if len(n) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(n))
	counts := make([]int64, 0, len(n))
	for id, c := range n {
		ids, counts = append(ids, id), append(counts, c)
	}
	// acl: internal – statistics of the redirects
	_, err := s.host.DB.Exec(ctx, `UPDATE plugin_seo_redirects r SET hits = r.hits + x.c, last_hit_at = now()
		FROM unnest($1::bigint[], $2::bigint[]) AS x(id, c) WHERE r.id = x.id`, ids, counts)
	return err
}

// cleanFrom normalizes the address a redirect starts from: a path of the
// site (a leading slash, no trailing one), not an address of the
// application, no spaces or control characters.
func cleanFrom(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		raw = u.EscapedPath() // an old address of the own site, given in full
	}
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || !utf8.ValidString(raw) ||
		strings.ContainsFunc(raw, func(r rune) bool { return r <= 0x20 || r == 0x7f }) || len(raw) > 2000 {
		return "", apperr.BadRequest("redirect: %q is no path of this site", raw)
	}
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i] // the query does not count (it is passed on)
	}
	p := path.Clean(raw)
	first, _, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/")
	if p == "/" || content.Reserved(strings.ToLower(first)) || p == "/robots.txt" || p == "/sitemap.xml" {
		return "", apperr.BadRequest("redirect: %q is an address of the wiki itself", raw)
	}
	return p, nil
}

// parseTarget reads where a redirect leads, with the permissions of the
// caller: /e/ID and /c/ID and readable paths of pages become the page
// (they follow moves); other local paths stay paths; other sites must be
// in the allowed hosts (settings, one per line) or the site itself.
func (s *site) parseTarget(ctx context.Context, raw string) (target, error) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		if auth.SafeNext(raw) != raw || strings.ContainsFunc(raw, func(r rune) bool { return r <= 0x20 || r == 0x7f }) || len(raw) > 2000 {
			return target{}, apperr.BadRequest("redirect: %q is no valid target", raw)
		}
		p, _, _ := strings.Cut(raw, "?")
		segs := strings.Split(strings.Trim(p, "/"), "/")
		if len(segs) == 2 && (segs[0] == "e" || segs[0] == "c") {
			id, err := strconv.ParseInt(segs[1], 10, 64)
			if err == nil && id > 0 {
				return s.pageTarget(ctx, segs[0], id)
			}
		}
		if res, err := s.host.Content.Resolve(ctx, p); err == nil && !strings.Contains(raw, "?") {
			return s.pageTarget(ctx, res.Type[:1], res.ID)
		}
		return target{url: raw}, nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || len(raw) > 2000 {
		return target{}, apperr.BadRequest("redirect: %q is no valid target", raw)
	}
	host := strings.ToLower(u.Hostname())
	allowed := false
	if b, err := url.Parse(s.base()); err == nil && strings.EqualFold(b.Hostname(), host) {
		allowed = true
	}
	for _, h := range s.allowedHosts() {
		allowed = allowed || h == host
	}
	if !allowed {
		return target{}, apperr.BadRequest("redirect: the host %q is not allowed (settings: allowed hosts)", host)
	}
	return target{url: u.String()}, nil
}

// pageTarget is a page (kind "e") or category ("c") the caller may view.
func (s *site) pageTarget(ctx context.Context, kind string, id int64) (target, error) {
	if kind == "e" {
		if _, err := s.host.Content.ElementAccess(ctx, id, acl.View); err != nil {
			return target{}, apperr.BadRequest("redirect: page %d not found", id)
		}
		return target{element: id}, nil
	}
	if !s.host.ACL.Can(ctx, identity.From(ctx), id, acl.View) {
		return target{}, apperr.BadRequest("redirect: category %d not found", id)
	}
	return target{category: id}, nil
}

// allowedHosts are the hosts of other sites redirects may lead to.
func (s *site) allowedHosts() []string {
	raw, _ := s.host.Settings()["redirect_hosts"].(string)
	var out []string
	for _, l := range strings.Split(raw, "\n") {
		if l = strings.ToLower(strings.TrimSpace(l)); l != "" && !strings.ContainsAny(l, " /:@") {
			out = append(out, l)
		}
	}
	return out
}

// redirect answers an address that is no page (content.Redirector).
func (s *site) redirect(ctx context.Context, p string) (string, int, bool) {
	var id int64
	var el, cat *int64
	var u *string
	var status int
	// acl: internal – the redirect itself is public; a page target is
	// named by its readable path only if the caller may view it
	err := s.host.DB.QueryRow(ctx, `SELECT id, target_element, target_category, target_url, status FROM plugin_seo_redirects WHERE from_path = $1`, p).
		Scan(&id, &el, &cat, &u, &status)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			s.host.Log.Warn("search engines: reading a redirect failed", "err", err)
		}
		return "", 0, false
	}
	if s.hits.add(id) {
		safe.Go(s.host.Log, "redirect hits", func() { // #nosec G118 -- the counts are written after the request on purpose
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := s.flushHits(ctx); err != nil {
				s.host.Log.Warn("search engines: counting the hits of redirects failed", "err", err)
			}
		})
	}
	switch {
	case u != nil:
		return *u, status, true
	case el != nil:
		return s.pagePath(ctx, "element", *el), status, true
	default:
		return s.pagePath(ctx, "category", *cat), status, true
	}
}

// pagePath is the readable path of a page in the default language if the
// caller may view it, else its lasting link (/e/12): a redirect never
// tells the title of a page the caller may not see.
func (s *site) pagePath(ctx context.Context, typ string, id int64) string {
	lasting := "/" + typ[:1] + "/" + strconv.FormatInt(id, 10)
	visible := false
	if typ == "element" {
		_, err := s.host.Content.ElementAccess(ctx, id, acl.View)
		visible = err == nil
	} else {
		visible = s.host.ACL.Can(ctx, identity.From(ctx), id, acl.View)
	}
	if !visible {
		return lasting
	}
	if p := s.host.Content.Path(ctx, typ, id, s.host.Content.DefaultLanguage()); p != "" {
		return p
	}
	return lasting
}

// newRedirect is a checked redirect to add.
type newRedirect struct {
	from   string
	to     target
	status int
}

// insertedRedirect is a redirect with the id it got.
type insertedRedirect struct {
	id int64
	newRedirect
}

// checkRedirect validates one redirect with the permissions of the caller.
func (s *site) checkRedirect(ctx context.Context, from, to string, status int) (newRedirect, error) {
	f, err := cleanFrom(from)
	if err != nil {
		return newRedirect{}, err
	}
	if status == 0 {
		status = http.StatusMovedPermanently
	}
	if status != http.StatusMovedPermanently && status != http.StatusFound {
		return newRedirect{}, apperr.BadRequest("redirect: status %d is neither 301 nor 302", status)
	}
	// a page at this address would win: the redirect would never be used
	// (asked with the permissions of the caller: no hint at pages the
	// caller may not see; for them the page wins only where it is shown)
	if _, err := s.host.Content.Resolve(ctx, f); err == nil {
		return newRedirect{}, apperr.Conflict("redirect: %q is the address of a page", f)
	}
	t, err := s.parseTarget(ctx, to)
	if err != nil {
		return newRedirect{}, err
	}
	if t.url != "" && strings.HasPrefix(t.url, "/") {
		if p, _, _ := strings.Cut(t.url, "?"); path.Clean(p) == f {
			return newRedirect{}, apperr.BadRequest("redirect: %q leads to itself", f)
		}
	}
	return newRedirect{from: f, to: t, status: status}, nil
}

// insert stores redirects in one transaction: no chains (a target that is
// the start of another redirect, or a start that is the target of one),
// at most site.seo.redirects_max in all.
func (s *site) insert(ctx context.Context, q db.Querier, list []newRedirect) ([]insertedRedirect, error) {
	uid := identity.From(ctx).ID()
	var by *int64
	if uid > 0 {
		by = &uid
	}
	froms := make([]string, 0, len(list))
	for _, r := range list {
		froms = append(froms, r.from)
	}
	for _, r := range list {
		if r.to.url != "" && strings.HasPrefix(r.to.url, "/") {
			p, _, _ := strings.Cut(r.to.url, "?")
			p = path.Clean(p)
			var n int
			// acl: internal – checking for chains among the redirects
			if err := q.QueryRow(ctx, `SELECT count(*) FROM plugin_seo_redirects WHERE from_path = $1`, p).Scan(&n); err != nil {
				return nil, err
			}
			if n > 0 || contains(froms, p) {
				return nil, apperr.BadRequest("redirect: %q leads to another redirect (%q); let it lead to the end", r.from, p)
			}
		}
	}
	var chained string
	// acl: internal – as above
	err := q.QueryRow(ctx, `SELECT from_path FROM plugin_seo_redirects WHERE split_part(target_url, '?', 1) = ANY($1) LIMIT 1`, froms).Scan(&chained)
	if err == nil {
		return nil, apperr.BadRequest("redirect: the redirect from %q leads to an address that would become another redirect", chained)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	done := make([]insertedRedirect, 0, len(list))
	for _, r := range list {
		var el, cat *int64
		var u *string
		switch {
		case r.to.element > 0:
			el = &r.to.element
		case r.to.category > 0:
			cat = &r.to.category
		default:
			u = &r.to.url
		}
		// acl: internal – the caller holds site.seo.manage (checked by the route)
		var rid int64
		err := q.QueryRow(ctx, `INSERT INTO plugin_seo_redirects(from_path, target_element, target_category, target_url, status, created_by)
			VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (from_path) DO NOTHING RETURNING id`, r.from, el, cat, u, r.status, by).Scan(&rid)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, apperr.Conflict("redirect: %q exists already", r.from)
		}
		if err != nil {
			return nil, err
		}
		done = append(done, insertedRedirect{id: rid, newRedirect: r})
	}
	var total int64
	// acl: internal – as above
	if err := q.QueryRow(ctx, `SELECT count(*) FROM plugin_seo_redirects`).Scan(&total); err != nil {
		return nil, err
	}
	if most := s.host.Limit(id + ".redirects_max"); total > most {
		return nil, apperr.Conflict("redirect: at most %d redirects (site.seo.redirects_max)", most)
	}
	return done, nil
}

// auditRedirect writes the audit entry of an added redirect (event:
// redirect.create, redirect.import_csv or redirect.import).
func auditRedirect(ctx context.Context, q db.Querier, event string, rid int64, r newRedirect, extra map[string]any) error {
	after := map[string]any{"from": r.from, "status": r.status}
	switch {
	case r.to.element > 0:
		after["element"] = r.to.element
	case r.to.category > 0:
		after["category"] = r.to.category
	default:
		after["url"] = r.to.url
	}
	for k, v := range extra {
		after[k] = v
	}
	return audit.Log(ctx, q, event, "redirect", rid, nil, after)
}

// importCSV reads lines "from,to[,status]" (a first line "from,to,…" is
// a heading); every error is named with its line, and then nothing is
// added.
func (s *site) importCSV(ctx context.Context, raw string) ([]newRedirect, []map[string]any) {
	rd := csv.NewReader(strings.NewReader(raw))
	rd.FieldsPerRecord = -1
	rd.TrimLeadingSpace = true
	var out []newRedirect
	var errs []map[string]any
	most := int(s.host.Limit(id + ".redirects_max"))
	for line := 1; ; line++ {
		rec, err := rd.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			errs = append(errs, map[string]any{"line": line, "error": "not CSV"})
			break
		}
		if line == 1 && len(rec) > 0 && strings.EqualFold(strings.TrimSpace(rec[0]), "from") {
			continue
		}
		if len(rec) == 1 && strings.TrimSpace(rec[0]) == "" {
			continue
		}
		if len(rec) < 2 || len(rec) > 3 {
			errs = append(errs, map[string]any{"line": line, "error": "two or three fields: from, to, status"})
			continue
		}
		status := 0
		if len(rec) == 3 && strings.TrimSpace(rec[2]) != "" {
			if status, err = strconv.Atoi(strings.TrimSpace(rec[2])); err != nil {
				status = -1
			}
		}
		r, err := s.checkRedirect(ctx, rec[0], rec[1], status)
		if err != nil {
			_, _, msg := apperr.Status(err)
			errs = append(errs, map[string]any{"line": line, "error": msg})
		} else {
			out = append(out, r)
		}
		if len(out)+len(errs) > most || len(errs) >= 100 {
			errs = append(errs, map[string]any{"line": line, "error": fmt.Sprintf("stopped: at most %d lines", most)})
			break
		}
	}
	return out, errs
}

// redirectRoutes registers the routes of the own redirects (all need
// site.seo.manage).
func (s *site) redirectRoutes() {
	// GET /redirects?q=&page=: the redirects, newest first, 100 a page.
	// action: site.seo.redirects.list
	s.host.Handle("GET", "/redirects", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := perm.Require(r.Context(), id+".manage"); err != nil {
			return nil, err
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		page = max(page, 1)
		like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(r.URL.Query().Get("q")) + "%"
		ctx := r.Context()
		var total int
		// acl: internal – site.seo.manage checked
		if err := s.host.DB.QueryRow(ctx, `SELECT count(*) FROM plugin_seo_redirects WHERE from_path ILIKE $1 OR coalesce(target_url, '') ILIKE $1`, like).Scan(&total); err != nil {
			return nil, err
		}
		// acl: internal – as above
		rows, err := s.host.DB.Query(ctx, `SELECT id, from_path, target_element, target_category, target_url, status, hits, last_hit_at FROM plugin_seo_redirects
			WHERE from_path ILIKE $1 OR coalesce(target_url, '') ILIKE $1 ORDER BY id DESC LIMIT 100 OFFSET $2`, like, (page-1)*100)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []Redirect{}
		for rows.Next() {
			var x Redirect
			var el, cat *int64
			var u *string
			if err := rows.Scan(&x.ID, &x.From, &el, &cat, &u, &x.Status, &x.Hits, &x.LastHitAt); err != nil {
				return nil, err
			}
			switch {
			case el != nil:
				x.To, x.TargetType = "/e/"+strconv.FormatInt(*el, 10), "element"
			case cat != nil:
				x.To, x.TargetType = "/c/"+strconv.FormatInt(*cat, 10), "category"
			case strings.HasPrefix(*u, "/"):
				x.To, x.TargetType = *u, "path"
			default:
				x.To, x.TargetType = *u, "url"
			}
			items = append(items, x)
		}
		return map[string]any{"items": items, "total": total}, rows.Err()
	})
	// POST /redirects {from, to, status}: add one redirect.
	// action: site.seo.redirects.create
	s.host.Handle("POST", "/redirects", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := perm.Require(r.Context(), id+".manage"); err != nil {
			return nil, err
		}
		var in struct {
			From   string `json:"from"`
			To     string `json:"to"`
			Status int    `json:"status"`
		}
		if err := httpx.Decode(r, &in); err != nil {
			return nil, err
		}
		nr, err := s.checkRedirect(r.Context(), in.From, in.To, in.Status)
		if err != nil {
			return nil, err
		}
		if err := s.inTx(r.Context(), []newRedirect{nr}, "redirect.create"); err != nil {
			return nil, err
		}
		return httpx.Created{V: map[string]string{"from": nr.from}}, nil
	})
	// POST /redirects/import {csv}: add many redirects (from,to[,status]
	// per line); with any error nothing is added and the errors are named.
	// action: site.seo.redirects.import
	s.host.Handle("POST", "/redirects/import", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := perm.Require(r.Context(), id+".manage"); err != nil {
			return nil, err
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxImport+4096)
		var in struct {
			CSV string `json:"csv"`
		}
		if err := httpx.Decode(r, &in); err != nil {
			return nil, err
		}
		if len(in.CSV) > maxImport {
			return nil, apperr.TooLarge("redirects: at most 2 MB of CSV")
		}
		list, errs := s.importCSV(r.Context(), in.CSV)
		if len(errs) > 0 {
			return map[string]any{"added": 0, "errors": errs}, nil
		}
		if err := s.inTx(r.Context(), list, "redirect.import_csv"); err != nil {
			return nil, err
		}
		return map[string]any{"added": len(list), "errors": []any{}}, nil
	})
	// DELETE /redirects/{id}: remove a redirect.
	// action: site.seo.redirects.delete
	s.host.Handle("DELETE", "/redirects/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := perm.Require(r.Context(), id+".manage"); err != nil {
			return nil, err
		}
		rid, err := httpx.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		// the redirect and its audit entry together
		err = db.Tx(ctx, s.host.DB, func(tx pgx.Tx) error {
			var from string
			var el, cat *int64
			var u *string
			var status int
			// acl: internal – site.seo.manage checked
			err := tx.QueryRow(ctx, `DELETE FROM plugin_seo_redirects WHERE id = $1 RETURNING from_path, target_element, target_category, target_url, status`, rid).
				Scan(&from, &el, &cat, &u, &status)
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("redirect")
			}
			if err != nil {
				return err
			}
			return audit.Log(ctx, tx, "redirect.delete", "redirect", rid,
				map[string]any{"from": from, "element": el, "category": cat, "url": u, "status": status}, nil)
		})
		if err != nil {
			return nil, err
		}
		return httpx.NoContent{}, nil
	})
}

// inTx adds checked redirects in one transaction, each with its audit
// entry (event).
func (s *site) inTx(ctx context.Context, list []newRedirect, event string) error {
	tx, err := s.host.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	done, err := s.insert(ctx, tx, list)
	if err != nil {
		return err
	}
	for _, d := range done {
		if err := auditRedirect(ctx, tx, event, d.id, d.newRedirect, nil); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
