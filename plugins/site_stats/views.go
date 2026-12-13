package site_stats

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// viewSource gives the core the plugin's numbers of page views and
// downloads (content.ViewSource): where an instance counts, the core does
// not count views itself, and the insights of a category show these
// numbers, counted by the plugin's rules (consent, GPC, programs,
// excluded groups). The days are those of the core: day > today - days.
type viewSource struct{ s *site }

// Covers reports whether an instance counts the element.
func (v viewSource) Covers(ctx context.Context, elementID int64) bool {
	category, visible := v.s.categoryOf(ctx, "element", elementID)
	if !visible {
		return false
	}
	_, ok, err := v.s.scope.forCategory(ctx, category)
	return err == nil && ok
}

// ViewsPerDay sums the views of the elements per day.
func (v viewSource) ViewsPerDay(ctx context.Context, ids []int64, days int) (map[string]int, error) {
	rows, err := v.s.host.DB.Query(ctx, `SELECT to_char(day, 'YYYY-MM-DD'), sum(count)::bigint FROM plugin_stats_daily
		WHERE object_kind = 'element' AND object_id = ANY($1) AND day > current_date - $2::int GROUP BY day`, ids, days)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	var day string
	var n int64
	_, err = pgx.ForEachRow(rows, []any{&day, &n}, func() error { out[day] += clampInt(n); return nil })
	return out, err
}

// ViewsPerElement sums the views per element.
func (v viewSource) ViewsPerElement(ctx context.Context, ids []int64, days int) (map[int64]int, error) {
	return v.perObject(ctx, "element", ids, days)
}

// Downloads sums the downloads of the file elements.
func (v viewSource) Downloads(ctx context.Context, ids []int64, days int) (map[int64]int, error) {
	return v.perObject(ctx, "attachment", ids, days)
}

func (v viewSource) perObject(ctx context.Context, kind string, ids []int64, days int) (map[int64]int, error) {
	rows, err := v.s.host.DB.Query(ctx, `SELECT object_id, sum(count)::bigint FROM plugin_stats_daily
		WHERE object_kind = $1 AND object_id = ANY($2) AND day > current_date - $3::int GROUP BY object_id`, kind, ids, days)
	if err != nil {
		return nil, err
	}
	out := map[int64]int{}
	var id, n int64
	_, err = pgx.ForEachRow(rows, []any{&id, &n}, func() error { out[id] += clampInt(n); return nil })
	return out, err
}

// clampInt keeps a sum within an int of 32 bits (the counts of the
// insights).
func clampInt(n int64) int {
	return int(min(max(n, 0), 1<<31-1))
}
