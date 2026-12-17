package site_stats

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/content"
)

// scopeTTL is how long the instances and paths read are used before they
// are read again; a change of an instance (or of a category) clears them
// at once on this node, other nodes follow within this time.
const scopeTTL = 30 * time.Second

// maxPaths bounds the cache of category paths; when full it is cleared.
const maxPaths = 20000

// instance is one statistics instance with its settings.
type instance struct {
	id       int64
	category int64
	settings instSettings
}

// scope finds the instance that counts a category: the instance of the
// nearest category above it (itself included), else the instance of the
// category Website (0). In a category with two instances (one moved
// there) the one created first applies.
type scope struct {
	db interface {
		Query(context.Context, string, ...any) (pgx.Rows, error)
		QueryRow(context.Context, string, ...any) pgx.Row
	}
	mu      sync.Mutex
	loaded  time.Time
	byCat   map[int64]instance // category -> its instance
	paths   map[int64][]int64  // category -> ancestors incl. itself, the top first
	pathsAt time.Time
}

// clear forgets what was read (a change of an instance or a category).
func (sc *scope) clear() {
	sc.mu.Lock()
	sc.byCat, sc.paths = nil, nil
	sc.mu.Unlock()
}

// instances returns the instances by category, read again after scopeTTL.
func (sc *scope) instances(ctx context.Context) (map[int64]instance, error) {
	sc.mu.Lock()
	if sc.byCat != nil && time.Since(sc.loaded) < scopeTTL {
		m := sc.byCat
		sc.mu.Unlock()
		return m, nil
	}
	sc.mu.Unlock()
	// the body of the latest revision in the original language; the
	// instances not in the trash; the one created first per category
	// acl: internal – the settings of the counting, never shown from here
	rows, err := sc.db.Query(ctx, `SELECT DISTINCT ON (e.category_id) e.id, e.category_id, r.body
		FROM elements e JOIN LATERAL (SELECT body FROM element_revisions WHERE element_id = e.id AND lang = e.original_lang ORDER BY rev DESC LIMIT 1) r ON true
		WHERE e.type = $1 AND e.deleted_at IS NULL ORDER BY e.category_id, e.id`, TypeID)
	if err != nil {
		return nil, err
	}
	m := map[int64]instance{}
	var id, cat int64
	var body json.RawMessage
	if _, err := pgx.ForEachRow(rows, []any{&id, &cat, &body}, func() error {
		s, err := decodeInstance(body)
		if err != nil {
			return nil // a body that no longer fits counts nothing rather than wrongly
		}
		m[cat] = instance{id, cat, s}
		return nil
	}); err != nil {
		return nil, err
	}
	sc.mu.Lock()
	sc.byCat, sc.loaded = m, time.Now()
	sc.mu.Unlock()
	return m, nil
}

// path returns the ancestors of a category (incl. itself), the top first.
func (sc *scope) path(ctx context.Context, category int64) ([]int64, error) {
	if category == content.SiteCategory {
		return []int64{content.SiteCategory}, nil
	}
	sc.mu.Lock()
	if sc.paths == nil || time.Since(sc.pathsAt) >= scopeTTL || len(sc.paths) >= maxPaths {
		sc.paths, sc.pathsAt = map[int64][]int64{}, time.Now()
	}
	if p, ok := sc.paths[category]; ok {
		sc.mu.Unlock()
		return p, nil
	}
	sc.mu.Unlock()
	var raw string
	// acl: internal – the position of a category the caller may see (checked before)
	if err := sc.db.QueryRow(ctx, `SELECT path::text FROM categories WHERE id = $1`, category).Scan(&raw); err != nil {
		return nil, err
	}
	var p []int64
	for _, part := range strings.Split(raw, ".") {
		if id, err := strconv.ParseInt(part, 10, 64); err == nil {
			p = append(p, id)
		}
	}
	sc.mu.Lock()
	if sc.paths != nil {
		sc.paths[category] = p
	}
	sc.mu.Unlock()
	return p, nil
}

// forCategory returns the instance that counts a category, if any.
func (sc *scope) forCategory(ctx context.Context, category int64) (instance, bool, error) {
	m, err := sc.instances(ctx)
	if err != nil || len(m) == 0 {
		return instance{}, false, err
	}
	p, err := sc.path(ctx, category)
	if err != nil {
		return instance{}, false, err
	}
	for i := len(p) - 1; i >= 0; i-- {
		if in, ok := m[p[i]]; ok {
			return in, true, nil
		}
	}
	in, ok := m[content.SiteCategory]
	return in, ok, nil
}

// forSite returns the instance of the whole site (category Website), which
// alone counts what belongs to no category.
func (sc *scope) forSite(ctx context.Context) (instance, bool, error) {
	m, err := sc.instances(ctx)
	if err != nil {
		return instance{}, false, err
	}
	in, ok := m[content.SiteCategory]
	return in, ok, nil
}

// activeIn returns the id of the instance that applies in the category
// itself (not one above), or 0; fresh reads the newest state (before a
// creation).
func (sc *scope) activeIn(ctx context.Context, category int64, fresh bool) (int64, error) {
	if fresh {
		sc.clear()
	}
	m, err := sc.instances(ctx)
	if err != nil {
		return 0, err
	}
	return m[category].id, nil
}
