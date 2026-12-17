package site_stats

import (
	"context"
	"encoding/csv"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/csvsafe"
	"github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// The longest span one question covers, and the most pages in a list.
const (
	maxDays = 366
	// maxInstances bounds the list of instances
	maxInstances = 1000
	topMax       = 20
)

func (s *site) routes() {
	// a page shown: counted as the settings say (always 204)
	// action: site.stats.hit
	s.host.Handle("POST", "/hit", s.countHit)
	// the sums of the last days and the pages read most (of those the
	// caller may see)
	// action: site.stats.summary
	s.host.Handle("GET", "/summary", s.summary)
	// how often one page was read per day
	// action: site.stats.elements.get
	s.host.Handle("GET", "/elements/{id}", s.element)
	// who read one page (only people who agreed), per day
	// action: site.stats.elements.readers
	s.host.Handle("GET", "/elements/{id}/readers", s.readers)
	// a term searched for: counted as the settings say (always 204)
	// action: site.stats.search
	s.host.Handle("POST", "/searched", s.countSearch)
	// release the numbers of the statistics blocks on a page to all who
	// may read it (public: true), or take the release back
	// action: site.stats.elements.public
	s.host.Handle("PUT", "/elements/{id}/public", s.setPublic)
	// the sums per day and page or category as CSV (of those the caller
	// may see)
	// action: site.stats.export
	s.host.Handle("GET", "/export", s.export)
	// the instances (which category counts how), of those the caller may
	// see
	// action: site.stats.instances
	s.host.Handle("GET", "/instances", s.instances)
	// how often each value of a property was seen on the pages of a scope,
	// narrowed to other properties (JSON or CSV)
	// action: site.stats.props
	s.host.Handle("GET", "/props", s.props)
	// the reports of SDK plugins made from the hits of the statistics
	// (Host.Analytics; plan-sdk-analytics-technik.md)
	// action: site.stats.reports.list
	s.host.Handle("GET", "/reports", s.reports)
	// one report over the last days, as a checked table
	// action: site.stats.reports.get
	s.host.Handle("GET", "/reports/{plugin}/{report}", s.report)
}

// reports lists the reports of SDK plugins for the statistics page.
func (s *site) reports(w http.ResponseWriter, r *http.Request) (any, error) {
	if err := s.host.RequirePerm(r, id+".view"); err != nil {
		return nil, err
	}
	return map[string]any{"reports": s.host.Analytics.Reports()}, nil
}

// report shows one report of an SDK plugin over the last days.
func (s *site) report(w http.ResponseWriter, r *http.Request) (any, error) {
	if err := s.host.RequirePerm(r, id+".view"); err != nil {
		return nil, err
	}
	_, from := days(r)
	return s.host.Analytics.Report(r.Context(), r.PathValue("plugin"), r.PathValue("report"), from, time.Now().UTC())
}

// InstanceRow is an instance in the list of the administration.
type InstanceRow struct {
	ID         int64  `json:"id"`
	Title      string `json:"title"`
	CategoryID int64  `json:"category_id"`
	Category   string `json:"category"`
}

// instances lists the statistics instances the caller may view, with the
// title of their category (in the caller's language where there is one),
// the whole site first. It needs site.stats.view or site.stats.manage.
func (s *site) instances(w http.ResponseWriter, r *http.Request) (any, error) {
	ctx := r.Context()
	if !s.host.HasPerm(ctx, id+".view") && !s.host.HasPerm(ctx, ManagePerm) {
		return nil, s.host.RequirePerm(r, id+".view")
	}
	f, err := s.host.ACL.ElementFilter(ctx, identity.From(ctx), acl.View)
	if err != nil {
		return nil, err
	}
	lang := r.URL.Query().Get("lang")
	if len(lang) > 35 {
		lang = ""
	}
	args := []any{TypeID, lang, maxInstances}
	// acl: filtered (ElementFilter)
	rows, err := s.host.DB.Query(ctx, `SELECT e.id, COALESCE(e.titles->>$2, e.titles->>e.original_lang, ''), e.category_id,
			COALESCE(c.titles->>$2, c.titles->>'en', c.slug, '')
		FROM elements e JOIN categories c ON c.id = e.category_id
		WHERE e.type = $1 AND e.deleted_at IS NULL AND `+f.SQL("e", &args)+`
		ORDER BY c.path, e.id LIMIT $3`, args...)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[InstanceRow])
	if err != nil {
		return nil, err
	}
	return map[string]any{"instances": list}, nil
}

// days reads the span of a question (1 to maxDays, default 30) and
// returns its first day.
func days(r *http.Request) (int, time.Time) {
	n := min(max(httpx.QueryInt(r, "days", 30), 1), maxDays)
	return n, time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 1-n)
}

// Day is the count of one day, by guests and by signed-in people.
type Day struct {
	Day    string `json:"day"`
	Guests int64  `json:"guests"`
	Users  int64  `json:"users"`
}

// Top is a page read often, with its title per language.
type Top struct {
	ID     int64             `json:"id"`
	Titles map[string]string `json:"titles"`
	Count  int64             `json:"count"`
}

// summary: the sums per day over all pages and categories, the pages read
// most and the files downloaded most in the span (file elements and files
// of the media library, of those the caller may see), and the values of
// the other counts.
func (s *site) summary(w http.ResponseWriter, r *http.Request) (any, error) {
	if err := s.host.RequirePerm(r, id+".view"); err != nil {
		return nil, err
	}
	ctx := r.Context()
	n, from := days(r)
	perDay, err := s.daySums(ctx, from, "", 0)
	if err != nil {
		return nil, err
	}
	// the pages read most and the files downloaded most
	top, err := s.topOf(ctx, "element", from)
	if err != nil {
		return nil, err
	}
	downloads, err := s.topOf(ctx, "attachment", from)
	if err != nil {
		return nil, err
	}
	media, err := s.topOf(ctx, "medium", from)
	if err != nil {
		return nil, err
	}
	dims, err := s.topDims(ctx, from)
	if err != nil {
		return nil, err
	}
	return map[string]any{"days": n, "per_day": perDay, "top": top, "downloads": downloads, "media_downloads": media, "dims": dims, "geo": s.geoState(ctx)}, nil
}

// topOf are the elements of a kind (element: pages read, attachment: files
// downloaded) counted most in the span, of those the caller may see.
func (s *site) topOf(ctx context.Context, kind string, from time.Time) ([]Top, error) {
	// more than shown: some may be hidden from the caller
	rows, err := s.host.DB.Query(ctx, `SELECT object_id, sum(count) FROM plugin_stats_daily
		WHERE object_kind = $3 AND day >= $1 GROUP BY object_id ORDER BY 2 DESC, 1 LIMIT $2`, from, topMax*5, kind)
	if err != nil {
		return nil, err
	}
	type idCount struct{ id, n int64 }
	cands, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (idCount, error) {
		var x idCount
		return x, r.Scan(&x.id, &x.n)
	})
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(cands))
	for i, c := range cands {
		ids[i] = c.id
	}
	if kind == "medium" {
		// files of the media library: their own rules (title in every language)
		names, err := s.host.Media.VisibleNames(ctx, ids)
		if err != nil {
			return nil, err
		}
		top := []Top{}
		for _, c := range cands {
			if n, ok := names[c.id]; ok && len(top) < topMax {
				top = append(top, Top{ID: c.id, Titles: map[string]string{"en": n}, Count: c.n})
			}
		}
		return top, nil
	}
	seen, err := s.host.Content.VisibleElements(ctx, ids)
	if err != nil {
		return nil, err
	}
	var shown []int64
	for _, c := range cands {
		if seen[c.id] && len(shown) < topMax {
			shown = append(shown, c.id)
		}
	}
	titles := map[int64]map[string]string{}
	if len(shown) > 0 {
		// acl: only elements VisibleElements let through
		rows, err := s.host.DB.Query(ctx, `SELECT id, titles FROM elements WHERE id = ANY($1)`, shown)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			var t map[string]string
			if err := rows.Scan(&id, &t); err != nil {
				rows.Close()
				return nil, err
			}
			titles[id] = t
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	top := []Top{}
	for _, c := range cands {
		if slices.Contains(shown, c.id) {
			top = append(top, Top{ID: c.id, Titles: titles[c.id], Count: c.n})
		}
	}
	return top, nil
}

// DimCount is one value of a kind of count with its sum in the span.
type DimCount struct {
	Value string `json:"value"`
	Count int64  `json:"count"`
}

// The most values shown per kind, and the fewest searches a term needs to
// be shown (rarer terms may name a person).
const (
	dimsMax       = 20
	searchShownAt = 3
)

// topDims are the values counted most per kind in the span; search terms
// only from searchShownAt on. Every kind is there, also without values.
func (s *site) topDims(ctx context.Context, from time.Time) (map[string][]DimCount, error) {
	rows, err := s.host.DB.Query(ctx, `SELECT dim, value, n FROM (
			SELECT dim, value, sum(count) AS n, row_number() OVER (PARTITION BY dim ORDER BY sum(count) DESC, value) AS rn
			FROM plugin_stats_dims WHERE day >= $1 GROUP BY dim, value) x
		WHERE rn <= $2 AND (dim NOT IN ('search', 'search_none') OR n >= $3) ORDER BY dim, n DESC, value`, from, dimsMax, searchShownAt)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]DimCount{}
	for _, d := range []string{dimReferrer, dimDevice, dimLang, dimCountry, dimASN, dimSearch, dimSearchNone} {
		out[d] = []DimCount{}
	}
	for rows.Next() {
		var dim string
		var c DimCount
		if err := rows.Scan(&dim, &c.Value, &c.Count); err != nil {
			return nil, err
		}
		out[dim] = append(out[dim], c)
	}
	return out, rows.Err()
}

// daySums are the sums per day from from on, of one object or of all
// pages and categories (kind empty; downloads are not reads); every day of
// the span is there, also without counts.
func (s *site) daySums(ctx context.Context, from time.Time, kind string, objectID int64) ([]Day, error) {
	rows, err := s.host.DB.Query(ctx, `SELECT day, coalesce(sum(count) FILTER (WHERE audience = 'guest'), 0), coalesce(sum(count) FILTER (WHERE audience = 'user'), 0)
		FROM plugin_stats_daily WHERE day >= $1 AND (($2 = '' AND object_kind IN ('element', 'category')) OR (object_kind = $2 AND object_id = $3)) GROUP BY day`, from, kind, objectID)
	if err != nil {
		return nil, err
	}
	got := map[string]Day{}
	for rows.Next() {
		var d Day
		var day time.Time
		if err := rows.Scan(&day, &d.Guests, &d.Users); err != nil {
			rows.Close()
			return nil, err
		}
		d.Day = day.Format(time.DateOnly)
		got[d.Day] = d
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []Day{}
	for d := from; !d.After(time.Now().UTC()); d = d.AddDate(0, 0, 1) {
		k := d.Format(time.DateOnly)
		out = append(out, Day{Day: k, Guests: got[k].Guests, Users: got[k].Users})
	}
	return out, nil
}

// elementID reads the page of a question that the caller may see; a page
// they may not see answers like one that does not exist.
func (s *site) elementID(r *http.Request) (int64, error) {
	eid, err := httpx.PathID(r, "id")
	if err != nil {
		return 0, err
	}
	if _, err := s.host.Content.ElementCategory(r.Context(), eid, acl.View); err != nil {
		return 0, apperr.NotFound("element")
	}
	return eid, nil
}

// element: how often one page was read per day.
func (s *site) element(w http.ResponseWriter, r *http.Request) (any, error) {
	if err := s.host.RequirePerm(r, id+".view"); err != nil {
		return nil, err
	}
	eid, err := s.elementID(r)
	if err != nil {
		return nil, err
	}
	n, from := days(r)
	perDay, err := s.daySums(r.Context(), from, "element", eid)
	return map[string]any{"id": eid, "days": n, "per_day": perDay}, err
}

// Reader is a person who read the page, with the days.
type Reader struct {
	UserID int64    `json:"user_id"`
	Name   string   `json:"name"`
	Days   []string `json:"days"`
}

// readers: who read one page in the span, only people who agreed (the
// rows of others are deleted when they withdraw).
func (s *site) readers(w http.ResponseWriter, r *http.Request) (any, error) {
	if err := s.host.RequirePerm(r, id+".readers"); err != nil {
		return nil, err
	}
	eid, err := s.elementID(r)
	if err != nil {
		return nil, err
	}
	_, from := days(r)
	rows, err := s.host.DB.Query(r.Context(), `SELECT user_id, array_agg(day ORDER BY day) FROM plugin_stats_readers
		WHERE element_id = $1 AND day >= $2 GROUP BY user_id ORDER BY max(day) DESC LIMIT 500`, eid, from)
	if err != nil {
		return nil, err
	}
	var out []Reader
	var ids []int64
	for rows.Next() {
		var rd Reader
		var ds []time.Time
		if err := rows.Scan(&rd.UserID, &ds); err != nil {
			rows.Close()
			return nil, err
		}
		for _, d := range ds {
			rd.Days = append(rd.Days, d.Format(time.DateOnly))
		}
		out = append(out, rd)
		ids = append(ids, rd.UserID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	names, err := s.host.Content.PeopleNames(r.Context(), ids)
	if err != nil {
		return nil, err
	}
	// only people the caller may see by the rules of the people blocks
	list := []Reader{}
	for _, rd := range out {
		if rd.Name = names[rd.UserID]; rd.Name != "" {
			list = append(list, rd)
		}
	}
	return map[string]any{"id": eid, "readers": list}, nil
}

// exportRow is one line of the export: the reads of one page or category
// on one day.
type exportRow struct {
	day           time.Time
	kind          string
	id            int64
	guests, users int64
}

// export: the sums per day and object in the span as CSV, only of pages
// and categories the caller may see, at most site.stats.export_rows
// lines (the last line says when there were more). Titles in the
// language asked for (lang), else English, else any.
func (s *site) export(w http.ResponseWriter, r *http.Request) (any, error) {
	if err := s.host.RequirePerm(r, id+".view"); err != nil {
		return nil, err
	}
	ctx := r.Context()
	n, from := days(r)
	max := s.host.Limit(id + ".export_rows")
	rows, err := s.host.DB.Query(ctx, `SELECT day, object_kind, object_id,
			coalesce(sum(count) FILTER (WHERE audience = 'guest'), 0), coalesce(sum(count) FILTER (WHERE audience = 'user'), 0)
		FROM plugin_stats_daily WHERE day >= $1 GROUP BY 1, 2, 3 ORDER BY 1, 2, 3 LIMIT $2`, from, max+1)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (exportRow, error) {
		var x exportRow
		return x, r.Scan(&x.day, &x.kind, &x.id, &x.guests, &x.users)
	})
	if err != nil {
		return nil, err
	}
	more := int64(len(list)) > max
	if more {
		list = list[:max]
	}
	var els, cats, media []int64
	for _, x := range list {
		switch x.kind {
		case "element", "attachment": // a file element is an element too
			els = append(els, x.id)
		case "medium":
			media = append(media, x.id)
		default:
			cats = append(cats, x.id)
		}
	}
	slices.Sort(media)
	media = slices.Compact(media)
	mediaNames, err := s.host.Media.VisibleNames(ctx, media)
	if err != nil {
		return nil, err
	}
	slices.Sort(els)
	els = slices.Compact(els)
	slices.Sort(cats)
	cats = slices.Compact(cats)
	seenEls, err := s.host.Content.VisibleElements(ctx, els)
	if err != nil {
		return nil, err
	}
	okCats, err := s.host.ACL.Filter(ctx, identity.From(ctx), cats, acl.View)
	if err != nil {
		return nil, err
	}
	okCat := make(map[int64]bool, len(okCats))
	for _, c := range okCats {
		okCat[c] = true
	}
	var shownEls []int64
	for _, e := range els {
		if seenEls[e] {
			shownEls = append(shownEls, e)
		}
	}
	// acl: only elements VisibleElements let through
	elTitles, err := s.titles(ctx, `SELECT id, titles FROM elements WHERE id = ANY($1)`, shownEls)
	if err != nil {
		return nil, err
	}
	catTitles, err := s.titles(ctx, `SELECT id, titles FROM categories WHERE id = ANY($1)`, okCats)
	if err != nil {
		return nil, err
	}
	lang := r.URL.Query().Get("lang")
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="statistics-%d-days.csv"`, n))
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"day", "kind", "id", "title", "guests", "signed_in"})
	for _, x := range list {
		t, ok := elTitles[x.id], seenEls[x.id]
		switch x.kind {
		case "category":
			t, ok = catTitles[x.id], okCat[x.id]
		case "medium":
			var n string
			n, ok = mediaNames[x.id]
			t = map[string]string{"en": n}
		}
		if !ok {
			continue
		}
		_ = cw.Write([]string{x.day.Format(time.DateOnly), x.kind, strconv.FormatInt(x.id, 10), csvsafe.Cell(pickTitle(t, lang)),
			strconv.FormatInt(x.guests, 10), strconv.FormatInt(x.users, 10)})
	}
	if more {
		_ = cw.Write([]string{"", "", "", csvsafe.Cell(fmt.Sprintf("… more than %d lines: choose fewer days", max)), "", ""})
	}
	cw.Flush()
	return httpx.Handled{}, cw.Error()
}

// titles reads the titles per language of the ids (query takes the ids
// as $1).
func (s *site) titles(ctx context.Context, query string, ids []int64) (map[int64]map[string]string, error) {
	out := map[int64]map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.host.DB.Query(ctx, query, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var t map[string]string
		if err := rows.Scan(&id, &t); err != nil {
			return nil, err
		}
		out[id] = t
	}
	return out, rows.Err()
}

// pickTitle is the title in lang, else in English, else the first by
// language (the same every time).
func pickTitle(t map[string]string, lang string) string {
	if v := t[lang]; v != "" {
		return v
	}
	if v := t["en"]; v != "" {
		return v
	}
	keys := slices.Sorted(maps.Keys(t))
	for _, k := range keys {
		if t[k] != "" {
			return t[k]
		}
	}
	return ""
}
