package content

import (
	"context"
	"strconv"
	"strings"
)

// PathsMany is Paths for many targets of one type at once (for example a
// sitemap): a few queries for all of them instead of a few per target. A
// target or category whose path segments were never written (they are
// made when first needed) falls back to Paths, which writes them.
func (s *Service) PathsMany(ctx context.Context, etype string, ids []int64) (map[int64]map[string]string, error) {
	out := make(map[int64]map[string]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	langs := s.Languages()
	table := "elements"
	catCol := "category_id"
	if etype == "category" {
		table, catCol = "categories", "id"
	}
	type target struct {
		cat   int64
		orig  string
		short string
	}
	targets := make(map[int64]target, len(ids))
	// acl: internal – paths of targets; callers list only visible ones
	rows, err := s.pool.Query(ctx, `SELECT id, `+catCol+`, original_lang, CASE WHEN short_only THEN COALESCE(short_url, '') ELSE '' END FROM `+table+` WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	var cats []int64
	for rows.Next() {
		var id int64
		var t target
		if err := rows.Scan(&id, &t.cat, &t.orig, &t.short); err != nil {
			rows.Close()
			return nil, err
		}
		targets[id] = t
		cats = append(cats, t.cat)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	same := func(p string) map[string]string {
		m := make(map[string]string, len(langs))
		for _, l := range langs {
			m[l] = p
		}
		return m
	}
	readable := s.cfg.Get().UI.ReadableURLs
	// the chain of categories above each category of a target (root first)
	type node struct {
		id   int64
		orig string
	}
	chains := map[int64][]node{}
	var all []int64
	if readable {
		// acl: internal – as above
		rows, err = s.pool.Query(ctx, `SELECT t.id, c.id, c.original_lang FROM categories t JOIN categories c ON c.path @> t.path
			WHERE t.id = ANY($1) ORDER BY t.id, nlevel(c.path)`, cats)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var t int64
			var n node
			if err := rows.Scan(&t, &n.id, &n.orig); err != nil {
				rows.Close()
				return nil, err
			}
			chains[t] = append(chains[t], n)
			all = append(all, n.id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	slugs := map[string]map[string]string{} // "type:id" → lang → slug
	key := func(typ string, id int64) string { return typ + ":" + strconv.FormatInt(id, 10) }
	if readable {
		// acl: internal – as above
		rows, err = s.pool.Query(ctx, `SELECT target_type, target_id, lang, slug FROM path_slugs
			WHERE (target_type = 'category' AND target_id = ANY($1)) OR (target_type = $2 AND target_id = ANY($3))`, all, etype, ids)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var typ, l, sl string
			var id int64
			if err := rows.Scan(&typ, &id, &l, &sl); err != nil {
				rows.Close()
				return nil, err
			}
			k := key(typ, id)
			if slugs[k] == nil {
				slugs[k] = map[string]string{}
			}
			slugs[k][l] = sl
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	for id, t := range targets {
		switch {
		case t.short != "":
			out[id] = same("/" + t.short)
			continue
		case !readable:
			out[id] = map[string]string{}
			continue
		case etype == "category" && id == SiteCategory:
			out[id] = same("/")
			continue
		}
		var segs []map[string]string
		var origs []string
		missing := false
		for _, n := range chains[t.cat] {
			if n.id == SiteCategory {
				continue // the root: no segment
			}
			m := slugs[key("category", n.id)]
			missing = missing || len(m) == 0
			segs, origs = append(segs, m), append(origs, n.orig)
		}
		if etype == "element" {
			m := slugs[key("element", id)]
			missing = missing || len(m) == 0
			segs, origs = append(segs, m), append(origs, t.orig)
		}
		if missing {
			out[id] = s.Paths(ctx, etype, id) // writes the missing segments (rare)
			continue
		}
		m := map[string]string{}
		for _, l := range langs {
			parts := make([]string, 0, len(segs))
			for i, seg := range segs {
				sl := seg[l]
				if sl == "" {
					sl = seg[origs[i]]
				}
				if sl == "" {
					for _, v := range seg { // any language
						sl = v
						break
					}
				}
				parts = append(parts, sl)
			}
			if len(parts) > 0 {
				m[l] = "/" + strings.Join(parts, "/")
			}
		}
		out[id] = m
	}
	return out, nil
}
