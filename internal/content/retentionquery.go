package content

import (
	"context"
	"sort"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// The rows the retention run removes, as queries that both the run and the
// preview use: the run deletes them, the preview counts them per category.
// So the preview shows exactly what the run would do.
//
// The rule of each category comes from the nearest category on its path
// with a rule (categories.retention); a legal hold on it or on a category
// above stops everything (see retentioncat.go).

// acl: internal – retention (system); the rule and the hold of each category
const retentionCategories = `rc AS (
	SELECT c.id,
		EXISTS (SELECT 1 FROM categories h WHERE h.legal_hold AND h.path @> c.path) AS held,
		r.rule
	FROM categories c
	LEFT JOIN LATERAL (SELECT a.retention AS rule FROM categories a WHERE a.path @> c.path AND a.retention IS NOT NULL
		ORDER BY nlevel(a.path) DESC LIMIT 1) r ON true)`

// thinParams: per category the ages up to which all versions ($1), one a
// day ($2) and one a week ($3) are kept, the larger of site and category
// (the rule that keeps more), in the order all <= daily <= weekly.
const thinParams = `WITH ` + retentionCategories + `,
	t0 AS (SELECT id, held, rule, GREATEST($1::int, COALESCE((rule->>'all_days')::int, 0)) AS a FROM rc),
	t1 AS (SELECT id, held, rule, a, GREATEST($2::int, COALESCE((rule->>'daily_days')::int, 0), a) AS d FROM t0),
	tp AS (SELECT id, held, a, d, GREATEST($3::int, COALESCE((rule->>'weekly_days')::int, 0), d) AS w FROM t1)`

// thinBucket: the period a version belongs to (NULL: young enough to stay)
const thinBucket = `CASE
	WHEN v.created_at >= now() - make_interval(days => p.a) THEN NULL
	WHEN v.created_at >= now() - make_interval(days => p.d) THEN date_trunc('day', v.created_at)
	WHEN v.created_at >= now() - make_interval(days => p.w) THEN date_trunc('week', v.created_at)
	ELSE date_trunc('month', v.created_at) END`

// thinnedRevisions ($1–$3 see thinParams, $4 keep_min, $5 the days imported
// versions are kept, limits.ImportKeepDays): the versions of
// pages the thinning removes, with their category. Kept: the newest of
// each period, the newest keep_min of each page language, a version a
// translation is based on and one that was restored.
//
// acl: internal – retention (system)
const thinnedRevisions = thinParams + `
SELECT x.id, x.category_id FROM (
	SELECT id, element_id, lang, rev, category_id, n, row_number() OVER (PARTITION BY element_id, lang, b ORDER BY rev DESC) AS nb
	FROM (SELECT v.id, v.element_id, v.lang, v.rev, e.category_id, ` + thinBucket + ` AS b,
			row_number() OVER (PARTITION BY v.element_id, v.lang ORDER BY v.rev DESC) AS n
		FROM element_revisions v JOIN elements e ON e.id = v.element_id JOIN tp p ON p.id = e.category_id
		WHERE NOT p.held) q
	WHERE b IS NOT NULL) x
WHERE x.nb > 1 AND x.n > $4
AND NOT EXISTS (SELECT 1 FROM element_revisions t WHERE t.element_id = x.element_id AND t.lang <> x.lang AND t.source_rev = x.rev)
AND NOT EXISTS (SELECT 1 FROM element_revisions t WHERE t.element_id = x.element_id AND t.lang = x.lang AND t.restored_from = x.rev)
AND NOT EXISTS (SELECT 1 FROM element_revisions i WHERE i.id = x.id AND i.imported_at > now() - make_interval(days => $5::int))`

// thinnedMediaVersions: the same for the versions of media (never the
// current one), with their category.
//
// acl: internal – retention (system)
const thinnedMediaVersions = thinParams + `
SELECT x.media_id, x.version, x.category_id FROM (
	SELECT media_id, version, category_id, n, row_number() OVER (PARTITION BY media_id, b ORDER BY version DESC) AS nb
	FROM (SELECT v.media_id, v.version, m.category_id, ` + thinBucket + ` AS b,
			row_number() OVER (PARTITION BY v.media_id ORDER BY v.version DESC) AS n
		FROM media_versions v JOIN media m ON m.id = v.media_id JOIN tp p ON p.id = m.category_id
		WHERE NOT p.held) q
	WHERE b IS NOT NULL) x
WHERE x.nb > 1 AND x.n > $4
AND NOT EXISTS (SELECT 1 FROM media m WHERE m.id = x.media_id AND m.current = x.version)`

// tooOldRevisions ($1 the site's maximum age, $2 keep_min, $3 the days
// imported versions are kept, limits.ImportKeepDays): the versions
// older than the maximum age of their category (the larger one; 0 in a
// category keeps for ever), beyond the newest keep_min of each page
// language, with their category.
//
// acl: internal – retention (system)
const tooOldRevisions = `WITH ` + retentionCategories + `,
	kp AS (SELECT id, held, CASE WHEN rule ? 'keep_days' THEN
			CASE WHEN (rule->>'keep_days')::int = 0 THEN 0 ELSE GREATEST($1::int, (rule->>'keep_days')::int) END
		ELSE $1::int END AS k FROM rc)
SELECT x.id, x.category_id FROM (
	SELECT v.id, v.created_at, e.category_id, p.k, row_number() OVER (PARTITION BY v.element_id, v.lang ORDER BY v.rev DESC) AS n
	FROM element_revisions v JOIN elements e ON e.id = v.element_id JOIN kp p ON p.id = e.category_id
	WHERE NOT p.held) x
WHERE x.n > $2 AND x.k > 0 AND x.created_at < now() - make_interval(days => x.k)
AND NOT EXISTS (SELECT 1 FROM element_revisions i WHERE i.id = x.id AND i.imported_at > now() - make_interval(days => $3::int))`

// trashDue ($1 days in the trash): what the run purges from the trash, with
// its category. Never under a legal hold: not an element in a held
// category, not a category that is held, lies in one or holds one.
//
// acl: internal – retention (system)
const trashDue = `SELECT 'element' AS kind, e.id, e.category_id FROM elements e
	WHERE e.trash_root AND e.deleted_at < now() - make_interval(days => $1)
	AND NOT EXISTS (SELECT 1 FROM categories c JOIN categories h ON h.legal_hold AND h.path @> c.path WHERE c.id = e.category_id)
UNION ALL SELECT 'category', c.id, c.id FROM categories c
	WHERE c.trash_root AND c.deleted_at < now() - make_interval(days => $1)
	AND NOT EXISTS (SELECT 1 FROM categories h WHERE h.legal_hold AND (h.path @> c.path OR c.path @> h.path))`

// RetentionPreviewCategory is what the run would remove in one category.
type RetentionPreviewCategory struct {
	ID            int64             `json:"id"`
	Titles        map[string]string `json:"titles"`
	Revisions     int64             `json:"revisions"`
	MediaVersions int64             `json:"media_versions"`
	Trash         int64             `json:"trash"`
}

// RetentionPreview is what the next retention run would remove (nothing is
// changed). Categories lists those the caller may see; the totals count all.
type RetentionPreview struct {
	Revisions     int64                      `json:"revisions"`
	MediaVersions int64                      `json:"media_versions"`
	Trash         int64                      `json:"trash"`
	Audit         int64                      `json:"audit"`
	Categories    []RetentionPreviewCategory `json:"categories"`
	// Others: something is removed in categories the caller may not see
	Others bool `json:"others"`
	// Held: the categories with a legal hold the caller may see; nothing is
	// removed in them or below them
	Held []RetentionPreviewCategory `json:"held"`
}

// PreviewRetention counts what the next retention run would remove, per
// category, with the same queries as the run.
func (s *Service) PreviewRetention(ctx context.Context) (*RetentionPreview, error) {
	if err := perm.Require(ctx, RetentionPerm); err != nil {
		return nil, err
	}
	cfg := s.cfg.Get().Retention
	out := &RetentionPreview{Categories: []RetentionPreviewCategory{}, Held: []RetentionPreviewCategory{}}
	per := map[int64]*RetentionPreviewCategory{}
	at := func(id int64) *RetentionPreviewCategory {
		if per[id] == nil {
			per[id] = &RetentionPreviewCategory{ID: id}
		}
		return per[id]
	}
	count := func(sql string, args []any, add func(*RetentionPreviewCategory, int64)) error {
		rows, err := s.pool.Query(ctx, `SELECT category_id, count(*) FROM (`+sql+`) d GROUP BY category_id`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, n int64
			if err := rows.Scan(&id, &n); err != nil {
				return err
			}
			add(at(id), n)
		}
		return rows.Err()
	}
	// the revisions of both rules are counted once (the run deletes the old
	// ones first, then thins what is left)
	revs := map[int64]bool{}
	collect := func(sql string, args ...any) error {
		rows, err := s.pool.Query(ctx, `SELECT id, category_id FROM (`+sql+`) d`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, cat int64
			if err := rows.Scan(&id, &cat); err != nil {
				return err
			}
			if !revs[id] {
				revs[id] = true
				at(cat).Revisions++
			}
		}
		return rows.Err()
	}
	if cfg.RevisionsKeepDays > 0 {
		if err := collect(tooOldRevisions, cfg.RevisionsKeepDays, cfg.RevisionsKeepMin, importKeep(s.cfg.Get())); err != nil {
			return nil, err
		}
	}
	if cfg.RevisionsAllDays > 0 {
		if err := collect(thinnedRevisions, cfg.RevisionsAllDays, cfg.RevisionsDailyDays, cfg.RevisionsWeeklyDays, cfg.RevisionsKeepMin, importKeep(s.cfg.Get())); err != nil {
			return nil, err
		}
		if err := count(thinnedMediaVersions, []any{cfg.RevisionsAllDays, cfg.RevisionsDailyDays, cfg.RevisionsWeeklyDays, cfg.RevisionsKeepMin},
			func(c *RetentionPreviewCategory, n int64) { c.MediaVersions += n }); err != nil {
			return nil, err
		}
	}
	if cfg.TrashDays > 0 {
		if err := count(trashDue, []any{cfg.TrashDays}, func(c *RetentionPreviewCategory, n int64) { c.Trash += n }); err != nil {
			return nil, err
		}
	}
	if cfg.AuditDays > 0 {
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE at < now() - make_interval(days => $1)`, cfg.AuditDays).Scan(&out.Audit); err != nil {
			return nil, err
		}
	}
	// acl: internal – the categories with a legal hold (titles filtered below)
	rows, err := s.pool.Query(ctx, `SELECT id FROM categories WHERE legal_hold AND deleted_at IS NULL`)
	if err != nil {
		return nil, err
	}
	held, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(per)+len(held))
	for id, c := range per {
		out.Revisions += c.Revisions
		out.MediaVersions += c.MediaVersions
		out.Trash += c.Trash
		ids = append(ids, id)
	}
	ids = append(ids, held...)
	// titles only of categories the caller may see: the preview does not
	// reveal others (their numbers are in the totals)
	titles, err := s.visibleCategoryTitles(ctx, ids)
	if err != nil {
		return nil, err
	}
	for id, c := range per {
		t, ok := titles[id]
		if !ok {
			out.Others = true
			continue
		}
		c.Titles = t
		out.Categories = append(out.Categories, *c)
	}
	for _, id := range held {
		if t, ok := titles[id]; ok {
			out.Held = append(out.Held, RetentionPreviewCategory{ID: id, Titles: t})
		}
	}
	sort.Slice(out.Categories, func(i, j int) bool {
		a, b := out.Categories[i], out.Categories[j]
		if a.Revisions+a.MediaVersions+a.Trash != b.Revisions+b.MediaVersions+b.Trash {
			return a.Revisions+a.MediaVersions+a.Trash > b.Revisions+b.MediaVersions+b.Trash
		}
		return a.ID < b.ID
	})
	sort.Slice(out.Held, func(i, j int) bool { return out.Held[i].ID < out.Held[j].ID })
	return out, nil
}

// visibleCategoryTitles returns the titles of those categories the caller
// may view or manage (trashed ones included: the trash is purged).
func (s *Service) visibleCategoryTitles(ctx context.Context, ids []int64) (map[int64]map[string]string, error) {
	out := map[int64]map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	perms, err := s.acl.PermsMap(ctx, identity.From(ctx), ids)
	if err != nil {
		return nil, err
	}
	var visible []int64
	for _, id := range ids {
		if perms[id]&(acl.View|acl.Manage) != 0 {
			visible = append(visible, id)
		}
	}
	if len(visible) == 0 {
		return out, nil
	}
	// acl: filtered above (View or Manage)
	rows, err := s.pool.Query(ctx, `SELECT id, titles FROM categories WHERE id = ANY($1)`, visible)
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
