package site_stats

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/csvsafe"
	"github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// Limits of a question about properties.
const (
	maxFilters = 5   // properties a question narrows to
	maxValues  = 200 // values of one answer
)

// PropRow is one value of a property and how often it was seen.
type PropRow struct {
	Value string `json:"value"`
	Count int64  `json:"count"`
}

// PropAnswer answers how often each value of a property was seen on the
// pages of a scope, narrowed to other properties. Values seen fewer times
// than MinCount are left out (Hidden counts them), because rare values can
// point to a person.
type PropAnswer struct {
	Dim      string    `json:"dim"`
	Source   string    `json:"source"` // visits (combinable) or sums (one property)
	From     string    `json:"from"`
	MinCount int       `json:"min_count"`
	Rows     []PropRow `json:"rows"`
	Hidden   int       `json:"hidden"`
}

// propQuery is a checked question.
type propQuery struct {
	dim     string
	from    time.Time
	scope   string // site, category, element
	id      int64
	filters map[string]string
}

// readPropQuery checks the question: a known property, the days, the
// scope (the whole site, a category with what is below it, or one page)
// and up to maxFilters properties with a value (filter=dim:value).
func readPropQuery(r *http.Request) (propQuery, error) {
	q := r.URL.Query()
	pq := propQuery{dim: q.Get("dim"), scope: q.Get("scope"), filters: map[string]string{}}
	if !slices.Contains(Dims, pq.dim) {
		return pq, apperr.BadRequest("dim: one of %s", strings.Join(Dims, ", "))
	}
	_, pq.from = days(r)
	switch pq.scope {
	case "", "site":
		pq.scope = "site"
	case "category", "element":
		id := httpx.QueryInt(r, "id", 0)
		if id <= 0 {
			return pq, apperr.BadRequest("id: the category or page")
		}
		pq.id = int64(id)
	default:
		return pq, apperr.BadRequest("scope is site, category or element")
	}
	list := q["filter"]
	if len(list) > maxFilters {
		return pq, apperr.BadRequest("at most %d filters", maxFilters)
	}
	for _, f := range list {
		dim, value, ok := strings.Cut(f, ":")
		if !ok || !slices.Contains(Dims, dim) || dim == pq.dim || value == "" || len(value) > 253 {
			return pq, apperr.BadRequest("filter: property:value, a property other than the one asked")
		}
		pq.filters[dim] = value
	}
	return pq, nil
}

// props answers a question about one property (GET /props), as JSON or
// with format=csv as a CSV file. It needs site.stats.view; only pages the
// caller may see count, and the scope must be visible to the caller.
func (s *site) props(w http.ResponseWriter, r *http.Request) (any, error) {
	if err := s.host.RequirePerm(r, id+".view"); err != nil {
		return nil, err
	}
	pq, err := readPropQuery(r)
	if err != nil {
		return nil, err
	}
	ans, err := s.answer(r.Context(), pq)
	if err != nil {
		return nil, err
	}
	if r.URL.Query().Get("format") != "csv" {
		return ans, nil
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="statistics-`+pq.dim+`.csv"`)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{pq.dim, "count"})
	for _, row := range ans.Rows {
		_ = cw.Write([]string{csvsafe.Cell(row.Value), fmt.Sprint(row.Count)})
	}
	cw.Flush()
	return httpx.Handled{}, cw.Error()
}

// answer runs a question: from the single visits where it narrows to
// other properties (any combination), otherwise from the sums per page
// and day (kept longer).
func (s *site) answer(ctx context.Context, pq propQuery) (*PropAnswer, error) {
	pages, args, err := s.scopePages(ctx, pq)
	if err != nil {
		return nil, err
	}
	minCount, err := s.minCount(ctx, pq)
	if err != nil {
		return nil, err
	}
	ans := &PropAnswer{Dim: pq.dim, From: pq.from.Format(time.DateOnly), MinCount: minCount, Rows: []PropRow{}}
	var rows pgx.Rows
	if len(pq.filters) > 0 {
		ans.Source = "visits"
		filter, err := json.Marshal(pq.filters)
		if err != nil {
			return nil, err
		}
		args = append(args, pq.from, string(filter), pq.dim, maxValues+1)
		n := len(args)
		// acl: filtered (ElementFilter in scopePages)
		rows, err = s.host.DB.Query(ctx, fmt.Sprintf(`SELECT v.props->>$%d, count(*) FROM plugin_stats_visits v
			WHERE v.object_kind = 'element' AND v.object_id IN (%s) AND v.at >= $%d AND v.props @> $%d::jsonb AND v.props ? $%d
			GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT $%d`, n-1, pages, n-3, n-2, n-1, n), args...)
		if err != nil {
			return nil, err
		}
	} else {
		ans.Source = "sums"
		args = append(args, pq.from, pq.dim, maxValues+1)
		n := len(args)
		// acl: filtered (ElementFilter in scopePages)
		rows, err = s.host.DB.Query(ctx, fmt.Sprintf(`SELECT d.value, sum(d.count)::bigint FROM plugin_stats_page_dims d
			WHERE d.object_kind = 'element' AND d.object_id IN (%s) AND d.day >= $%d AND d.dim = $%d
			GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT $%d`, pages, n-2, n-1, n), args...)
		if err != nil {
			return nil, err
		}
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[PropRow])
	if err != nil {
		return nil, err
	}
	for _, row := range list[:min(len(list), maxValues)] {
		if row.Count < int64(minCount) {
			ans.Hidden++
			continue
		}
		ans.Rows = append(ans.Rows, row)
	}
	return ans, nil
}

// scopePages is the SQL of the ids of the pages of the scope that the
// caller may see, with its arguments ($1 …); the scope itself must be
// visible (a category or page one may not see answers like one that does
// not exist).
func (s *site) scopePages(ctx context.Context, pq propQuery) (string, []any, error) {
	p := identity.From(ctx)
	f, err := s.host.ACL.ElementFilter(ctx, p, acl.View)
	if err != nil {
		return "", nil, err
	}
	var args []any
	where := "e.deleted_at IS NULL AND " + f.SQL("e", &args)
	switch pq.scope {
	case "category":
		if !s.host.ACL.Can(ctx, p, pq.id, acl.View) {
			return "", nil, apperr.NotFound("category")
		}
		args = append(args, pq.id)
		where += fmt.Sprintf(" AND e.category_id IN (SELECT c.id FROM categories c WHERE c.path <@ (SELECT path FROM categories WHERE id = $%d) AND c.deleted_at IS NULL)", len(args))
	case "element":
		if _, err := s.host.Content.ElementCategory(ctx, pq.id, acl.View); err != nil {
			return "", nil, apperr.NotFound("element")
		}
		args = append(args, pq.id)
		where += fmt.Sprintf(" AND e.id = $%d", len(args))
	}
	// acl: filtered (ElementFilter of the caller, f.SQL above)
	return "SELECT e.id FROM elements e WHERE " + where, args, nil
}

// minCount is the threshold of the statistics that count the scope
// (default 3 where none do).
func (s *site) minCount(ctx context.Context, pq propQuery) (int, error) {
	var in instance
	var ok bool
	var err error
	switch pq.scope {
	case "category":
		in, ok, err = s.scope.forCategory(ctx, pq.id)
	case "element":
		category, visible := s.categoryOf(ctx, "element", pq.id)
		if !visible {
			return 0, apperr.NotFound("element")
		}
		in, ok, err = s.scope.forCategory(ctx, category)
	default:
		in, ok, err = s.scope.forSite(ctx)
	}
	if err != nil {
		return 0, err
	}
	if !ok {
		return defaultSettings().MinCount, nil
	}
	return in.settings.MinCount, nil
}
