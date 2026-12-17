package content

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// Page views are counted per element and day only (no people, no
// addresses): counted in memory and written once a minute.
//
// A plugin can count them instead (the statistics, site.stats): it
// registers as the ViewSource. While it is active, the core counts
// nothing, and the evaluation adds the plugin's numbers to the core's of
// each day. Only one of them counts at any time, so nothing is counted
// twice, and switching the plugin on or off loses nothing: the core's
// days stay in element_views, the plugin's in its own tables.

// ViewSource is a plugin that counts views instead of the core.
type ViewSource interface {
	// Covers reports whether the plugin counts the views of the element
	// (the statistics count only where an instance applies); the core
	// counts the others.
	Covers(ctx context.Context, elementID int64) bool
	// ViewsPerDay sums the views of the elements per day ("YYYY-MM-DD")
	// over the last days days (as the core: day > today - days).
	ViewsPerDay(ctx context.Context, ids []int64, days int) (map[string]int, error)
	// ViewsPerElement sums the views per element over the same days.
	ViewsPerElement(ctx context.Context, ids []int64, days int) (map[int64]int, error)
	// Downloads sums the downloads of the files among the elements (file
	// elements) over the same days.
	Downloads(ctx context.Context, ids []int64, days int) (map[int64]int, error)
}

// SetViewSource registers the counter of a plugin; active returns it
// while the plugin is enabled on this site, nil otherwise.
func (s *Service) SetViewSource(active func() ViewSource) {
	s.viewSource.Store(&active)
}

// activeViewSource returns the counter of an enabled plugin, or nil.
func (s *Service) activeViewSource() ViewSource {
	if f := s.viewSource.Load(); f != nil {
		return (*f)()
	}
	return nil
}

type viewCounter struct {
	mu     sync.Mutex
	counts map[int64]int
}

const maxPendingViews = 50000

// CountView counts a view of an element the caller may see. It counts
// nothing for a reader who is not counted (count false: a program, or a
// browser that asks not to be tracked) and nothing where a plugin counts
// the views (the plugin counts it, by its own rules). The permission is
// checked in every case, so that the answer is the same.
func (s *Service) CountView(ctx context.Context, id int64, count bool) error {
	if _, err := s.ElementCategory(ctx, id, acl.View); err != nil {
		return err
	}
	if !count {
		return nil
	}
	if src := s.activeViewSource(); src != nil && src.Covers(ctx, id) {
		return nil
	}
	s.views.mu.Lock()
	defer s.views.mu.Unlock()
	if s.views.counts == nil {
		s.views.counts = map[int64]int{}
	}
	if len(s.views.counts) < maxPendingViews {
		s.views.counts[id]++
	}
	return nil
}

// FlushViews writes the counted views (worker); views older than 400 days are dropped.
func (s *Service) FlushViews(ctx context.Context) error {
	s.views.mu.Lock()
	counts := s.views.counts
	s.views.counts = nil
	s.views.mu.Unlock()
	if len(counts) > 0 {
		ids := make([]int64, 0, len(counts))
		ns := make([]int32, 0, len(counts))
		for id, n := range counts {
			ids, ns = append(ids, id), append(ns, int32(min(n, 1<<30))) // #nosec G115 -- capped
		}
		// acl: internal – view counts (counted after ElementCategory)
		if _, err := s.pool.Exec(ctx, `INSERT INTO element_views(element_id, day, views)
			SELECT v.id, current_date, v.n FROM unnest($1::bigint[], $2::int[]) AS v(id, n) JOIN elements e ON e.id = v.id
			ON CONFLICT (element_id, day) DO UPDATE SET views = element_views.views + EXCLUDED.views`, ids, ns); err != nil {
			return err
		}
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM element_views WHERE day < current_date - 400`)
	return err
}

// InsightRow is a page in an evaluation.
type InsightRow struct {
	ID        int64     `json:"id"`
	Title     string    `json:"title"`
	Views     int       `json:"views,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Contributor is a person with the number of saved versions.
type Contributor struct {
	Name     string `json:"name"`
	Versions int    `json:"versions"`
}

// Insights is the evaluation of a category with everything below it.
type Insights struct {
	Days     int `json:"days"`
	Pages    int `json:"pages"`
	NewPages int `json:"new_pages"`
	Views    int `json:"views"`
	// Counted: "core" (the core's counter) or "plugin" (a plugin counts
	// views now; its numbers are added to the core's of earlier days)
	Counted     string       `json:"counted"`
	ViewsPerDay []DayViews   `json:"views_per_day"`
	Popular     []InsightRow `json:"popular"`
	// Downloads of files in the category, and the files downloaded most
	// (only while a plugin counts them)
	Downloads    int           `json:"downloads"`
	TopDownloads []InsightRow  `json:"top_downloads"`
	Stale        []InsightRow  `json:"stale"`
	Contributors []Contributor `json:"contributors"`
}

// DayViews are the views of one day.
type DayViews struct {
	Day   string `json:"day"`
	Views int    `json:"views"`
}

// Insights evaluates a category and the categories below it the caller may
// view (Manage on the category): views, popular and outdated pages,
// contributors.
func (s *Service) Insights(ctx context.Context, id int64, days int, lang string) (*Insights, error) {
	if err := s.requirePart(ctx, id, "core.insights.view"); err != nil {
		return nil, err
	}
	if days <= 0 || days > 365 {
		days = 30
	}
	if lang == "" || !s.validLang(lang) {
		lang = s.DefaultLanguage()
	}
	rows, err := s.pool.Query(ctx, `SELECT c.id FROM categories c WHERE c.path <@ (SELECT path FROM categories WHERE id=$1) AND c.deleted_at IS NULL`, id)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, err
	}
	// pages the caller may see (their own rights apply)
	f, err := s.acl.ElementFilter(ctx, identity.From(ctx), acl.View)
	if err != nil {
		return nil, err
	}
	// cond restricts e to the subtree and the visible pages; args are the
	// other arguments of the query ($2 …)
	cond := func(args ...any) (string, []any) {
		a := append([]any{all}, args...)
		return "e.category_id = ANY($1) AND " + f.SQL("e", &a), a
	}
	out := &Insights{Days: days, ViewsPerDay: []DayViews{}, Popular: []InsightRow{}, TopDownloads: []InsightRow{}, Stale: []InsightRow{}, Contributors: []Contributor{}}
	w, a := cond(days)
	// acl: filtered (ElementFilter)
	if err := s.pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE created_at > now() - make_interval(days => $2))
		FROM elements e WHERE `+w+` AND deleted_at IS NULL`, a...).Scan(&out.Pages, &out.NewPages); err != nil {
		return nil, err
	}
	title := `COALESCE(e.titles->>$3, e.titles->>e.original_lang, '')`
	// a plugin that counts views: its numbers for the visible pages of
	// the subtree, added to the core's
	src := s.activeViewSource()
	out.Counted = "core"
	var ids []int64
	if src != nil {
		out.Counted = "plugin"
		w, a := cond()
		// acl: filtered (ElementFilter)
		rows, err := s.pool.Query(ctx, `SELECT e.id FROM elements e WHERE `+w+` AND e.deleted_at IS NULL`, a...)
		if err != nil {
			return nil, err
		}
		if ids, err = pgx.CollectRows(rows, pgx.RowTo[int64]); err != nil {
			return nil, err
		}
	}
	w, a = cond(days)
	// acl: filtered (ElementFilter)
	rows, err = s.pool.Query(ctx, `SELECT to_char(v.day, 'YYYY-MM-DD'), sum(v.views)::int FROM element_views v JOIN elements e ON e.id = v.element_id
		WHERE `+w+` AND e.deleted_at IS NULL AND v.day > current_date - $2::int GROUP BY v.day ORDER BY v.day`, a...)
	if err != nil {
		return nil, err
	}
	if out.ViewsPerDay, err = pgx.CollectRows(rows, pgx.RowToStructByPos[DayViews]); err != nil {
		return nil, err
	}
	if src != nil {
		extra, err := src.ViewsPerDay(ctx, ids, days)
		if err != nil {
			return nil, err
		}
		out.ViewsPerDay = addDays(out.ViewsPerDay, extra)
	}
	for _, d := range out.ViewsPerDay {
		out.Views += d.Views
	}
	if src == nil {
		w, a = cond(days, lang)
		// acl: filtered (ElementFilter)
		rows, err = s.pool.Query(ctx, `SELECT e.id, `+title+`, sum(v.views)::int, e.updated_at FROM element_views v JOIN elements e ON e.id = v.element_id
			WHERE `+w+` AND e.deleted_at IS NULL AND v.day > current_date - $2::int
			GROUP BY e.id ORDER BY 3 DESC, e.id LIMIT 10`, a...)
		if err != nil {
			return nil, err
		}
		if out.Popular, err = pgx.CollectRows(rows, pgx.RowToStructByPos[InsightRow]); err != nil {
			return nil, err
		}
	} else {
		// the views per page of both counters, then the ten most read
		w, a = cond(days)
		// acl: filtered (ElementFilter)
		rows, err = s.pool.Query(ctx, `SELECT e.id, sum(v.views)::int FROM element_views v JOIN elements e ON e.id = v.element_id
			WHERE `+w+` AND e.deleted_at IS NULL AND v.day > current_date - $2::int GROUP BY e.id`, a...)
		if err != nil {
			return nil, err
		}
		var id int64
		var n int
		counts := map[int64]int{}
		if _, err := pgx.ForEachRow(rows, []any{&id, &n}, func() error { counts[id] += n; return nil }); err != nil {
			return nil, err
		}
		extra, err := src.ViewsPerElement(ctx, ids, days)
		if err != nil {
			return nil, err
		}
		for id, n := range extra {
			counts[id] += n
		}
		if out.Popular, err = s.topRows(ctx, cond, lang, counts); err != nil {
			return nil, err
		}
		downloads, err := src.Downloads(ctx, ids, days)
		if err != nil {
			return nil, err
		}
		for _, n := range downloads {
			out.Downloads += n
		}
		if out.TopDownloads, err = s.topRows(ctx, cond, lang, downloads); err != nil {
			return nil, err
		}
	}
	w, a = cond(days, lang)
	// acl: filtered (ElementFilter)
	rows, err = s.pool.Query(ctx, `SELECT e.id, `+title+`, 0, e.updated_at FROM elements e
		WHERE `+w+` AND e.deleted_at IS NULL AND e.updated_at < now() - interval '180 days' AND $2::int > 0
		ORDER BY e.updated_at, e.id LIMIT 10`, a...)
	if err != nil {
		return nil, err
	}
	if out.Stale, err = pgx.CollectRows(rows, pgx.RowToStructByPos[InsightRow]); err != nil {
		return nil, err
	}
	w, a = cond(days)
	// acl: filtered (ElementFilter)
	rows, err = s.pool.Query(ctx, `SELECT u.display_name, count(*)::int FROM element_revisions r
		JOIN elements e ON e.id = r.element_id JOIN users u ON u.id = r.created_by
		WHERE `+w+` AND e.deleted_at IS NULL AND r.created_at > now() - make_interval(days => $2)
		GROUP BY u.id, 1 ORDER BY 2 DESC, 1 LIMIT 10`, a...)
	if err != nil {
		return nil, err
	}
	if out.Contributors, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Contributor]); err != nil {
		return nil, err
	}
	return out, nil
}

// addDays adds the views per day of a plugin to the core's, in the order
// of the days.
func addDays(core []DayViews, extra map[string]int) []DayViews {
	sum := map[string]int{}
	for _, d := range core {
		sum[d.Day] += d.Views
	}
	for day, n := range extra {
		sum[day] += n
	}
	out := make([]DayViews, 0, len(sum))
	for day, n := range sum {
		out = append(out, DayViews{Day: day, Views: n})
	}
	slices.SortFunc(out, func(a, b DayViews) int { return strings.Compare(a.Day, b.Day) })
	return out
}

// topRows returns the ten pages with the highest counts (ties by id),
// with their titles, among the pages of cond (the visible pages of the
// subtree).
func (s *Service) topRows(ctx context.Context, cond func(args ...any) (string, []any), lang string, counts map[int64]int) ([]InsightRow, error) {
	top := make([]int64, 0, len(counts))
	for id, n := range counts {
		if n > 0 {
			top = append(top, id)
		}
	}
	slices.SortFunc(top, func(a, b int64) int {
		if c := cmp.Compare(counts[b], counts[a]); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})
	top = top[:min(len(top), 10)]
	out := []InsightRow{}
	if len(top) == 0 {
		return out, nil
	}
	w, a := cond(top, lang)
	// acl: filtered (ElementFilter)
	rows, err := s.pool.Query(ctx, `SELECT e.id, COALESCE(e.titles->>$3, e.titles->>e.original_lang, ''), 0, e.updated_at FROM elements e
		WHERE `+w+` AND e.deleted_at IS NULL AND e.id = ANY($2)`, a...)
	if err != nil {
		return nil, err
	}
	found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[InsightRow])
	if err != nil {
		return nil, err
	}
	for i := range found {
		found[i].Views = counts[found[i].ID]
	}
	slices.SortFunc(found, func(x, y InsightRow) int {
		if c := cmp.Compare(y.Views, x.Views); c != 0 {
			return c
		}
		return cmp.Compare(x.ID, y.ID)
	})
	return found, nil
}
