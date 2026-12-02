package content

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// The inventory behind Administration → Content (decision of the project
// owner, 29./30.11.2026): every element type, kind of instances (menus,
// carousels …) and block that is used anywhere is one entry; its uses are
// the elements and instances of the type and every placement of it, each
// with its name and place. Everybody sees only the uses they may see in the
// wiki; the others are only counted ("… and 3 more").
//
// Placements of a default element of a category (core.category.element/ID)
// and of a block element (core.blocks/ID) are uses of the element's type.

// InventoryType is one entry of the inventory.
type InventoryType struct {
	ID string `json:"id"`
	// Kind: "element" (an element type) or "block" (a block, with or
	// without instances of its own)
	Kind   string `json:"kind"`
	Uses   int    `json:"uses"`   // the uses the caller may see
	Hidden int    `json:"hidden"` // the others, only counted
}

// InventoryUse is one use of a type: an element, an instance of a plugin
// or a placement.
type InventoryUse struct {
	// Kind: "element", "instance" or "placement"
	Kind string `json:"kind"`
	// Name of the element or instance (empty for a block without instances)
	Name string `json:"name"`
	// ElementID and the category with its path: the element (of an
	// element row or of a placed element)
	ElementID    int64    `json:"element_id,omitempty"`
	CategoryID   int64    `json:"category_id,omitempty"`
	CategoryPath []string `json:"category_path,omitempty"`
	// Instance of a plugin (its key, the page that manages it, its own
	// place, e.g. the location of a menu)
	Instance      string `json:"instance,omitempty"`
	Href          string `json:"href,omitempty"`
	InstancePlace string `json:"instance_place,omitempty"`
	// Placement: the block, its level and target, the template and position
	// (empty: hidden at this level)
	Block    string `json:"block,omitempty"`
	Level    string `json:"level,omitempty"`
	Target   string `json:"target,omitempty"`
	Template string `json:"template"`
	Position string `json:"position"`
	// TargetPath: the category of a placement on a category (its path),
	// TargetName the element of a placement on one element page
	TargetPath []string `json:"target_path,omitempty"`
	TargetName string   `json:"target_name,omitempty"`
}

// InventoryOptions filters the uses of one type.
type InventoryOptions struct {
	// Template: only placements of this template (uses without a template,
	// such as elements, are always listed); empty = all
	Template string
	Q        string // part of the name or of the place
	Sort     string // name (default) | place | template | position
	Lang     string
	Limit    int // default 50, max 500
	Offset   int
}

// InventoryPage is a page of the uses of one type.
type InventoryPage struct {
	Type  string         `json:"type"`
	Kind  string         `json:"kind"`
	Items []InventoryUse `json:"items"`
	// Total: the uses the caller may see (with the filters); Hidden: the
	// others of the type and template, only counted
	Total  int `json:"total"`
	Hidden int `json:"hidden"`
}

// KindInstance is an instance of a kind (a menu, a carousel) for the
// inventory: Visible says whether the caller may see it; the inventory
// lists the others without name, only counted.
type KindInstance struct {
	Key     string
	Name    string
	Href    string // the page that manages it
	Place   string // its own place, e.g. the location of a menu
	Visible bool
}

// elementBlockRe is the SQL pattern that takes the element out of the block
// of a placed element (the prefixes of RegisterElementBlock, which are
// checked to be plain block ids).
func elementBlockRe() string {
	alts := make([]string, 0, 4)
	for _, p := range ElementBlockPrefixes() {
		alts = append(alts, regexp.QuoteMeta(strings.TrimSuffix(p, "/")))
	}
	return `'^(?:` + strings.Join(alts, "|") + `)/([0-9]+)$'`
}

// invVis is the SQL condition under which the caller may see a placement
// (alias p): on a category or one element page only if they may view it,
// personal placements only their own; the levels of the whole site
// (template, site, type) are seen by everyone who may open the inventory.
func invVis(f acl.ElementFilter, uid int64, arg func(any) string) string {
	cats := "TRUE"
	if !f.All {
		ids := make([]string, len(f.Cats))
		for i, c := range f.Cats {
			ids[i] = strconv.FormatInt(c, 10)
		}
		cats = "p.target = ANY(" + arg(ids) + "::text[])"
	}
	// acl: the element page of a placement only with the permission to view it (ElementFilter)
	return `(CASE p.level WHEN 'category' THEN ` + cats + `
		WHEN 'instance' THEN EXISTS (SELECT 1 FROM elements x WHERE x.id::text = p.target AND x.deleted_at IS NULL AND ` + f.SQLWith("x", arg) + `)
		WHEN 'user' THEN p.target = ` + arg(strconv.FormatInt(uid, 10)) + `
		ELSE TRUE END)`
}

// kindInstances lists the instances of the kinds with a list (only of
// plugins that are switched on).
func (s *Service) kindInstances(ctx context.Context, kind string) ([]KindInstance, bool, error) {
	k, ok := s.instanceKind(kind)
	if !ok || k.List == nil || !s.knownOwner(k.Plugin) {
		return nil, false, nil
	}
	list, err := k.List(ctx, int(limits.Value(s.cfg.Get(), limits.InventoryInstances)))
	return list, true, err
}

// requireInventory: the inventory is a page of the administration of the
// content (Administration → Elements).
func requireInventory(ctx context.Context) (*identity.Principal, error) {
	p := identity.From(ctx)
	if p == nil {
		return nil, apperr.ErrUnauthorized
	}
	return p, perm.Require(ctx, "core.elements.admin")
}

// InventoryTypes lists every type in use, with the uses the caller may see
// and the number of the others.
func (s *Service) InventoryTypes(ctx context.Context) ([]InventoryType, error) {
	p, err := requireInventory(ctx)
	if err != nil {
		return nil, err
	}
	f, err := s.acl.ElementFilter(ctx, p, acl.View)
	if err != nil {
		return nil, err
	}
	// the instances of the kinds with a list (a menu that is not placed is
	// in use too); the placements of those the caller may not see are
	// hidden as well
	kinds := map[string][]KindInstance{}
	hiddenBlocks := []string{} // never NULL: "x = ANY(NULL)" is NULL
	for _, k := range s.instanceKindIDs() {
		list, ok, err := s.kindInstances(ctx, k)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		kinds[k] = list
		for _, x := range list {
			if !x.Visible {
				hiddenBlocks = append(hiddenBlocks, k+"/"+x.Key)
			}
		}
	}
	var args []any
	arg := func(v any) string { args = append(args, v); return "$" + strconv.Itoa(len(args)) }
	ef := f.SQLWith("e", arg)
	vis := invVis(f, p.UserID, arg)
	// elements by type; placed elements by the type of the element; other
	// placements by their block (without the instance)
	// acl: filtered (ElementFilter, invVis) – only counted
	rows, err := s.pool.Query(ctx, `SELECT typ, kind, count(*) FILTER (WHERE v), count(*) FILTER (WHERE NOT v) FROM (
		SELECT e.type AS typ, 'element' AS kind, `+ef+` AS v FROM elements e WHERE e.deleted_at IS NULL
		UNION ALL
		SELECT e.type, 'element', (`+ef+`) AND `+vis+` FROM placements p
			JOIN elements e ON e.id = substring(p.block from `+elementBlockRe()+`)::bigint AND e.deleted_at IS NULL
		UNION ALL
		SELECT split_part(p.block, '/', 1), 'block', `+vis+` AND NOT (p.block = ANY(`+arg(hiddenBlocks)+`::text[])) FROM placements p WHERE substring(p.block from `+elementBlockRe()+`) IS NULL
	) u GROUP BY typ, kind`, args...)
	if err != nil {
		return nil, err
	}
	byID := map[string]*InventoryType{}
	var out []*InventoryType
	add := func(id, kind string, uses, hidden int) {
		t := byID[id]
		if t == nil {
			t = &InventoryType{ID: id, Kind: kind}
			byID[id] = t
			out = append(out, t)
		}
		if kind == "element" {
			t.Kind = kind // an element type that is also placed as a block
		}
		t.Uses += uses
		t.Hidden += hidden
	}
	for rows.Next() {
		var id, kind string
		var uses, hidden int
		if err := rows.Scan(&id, &kind, &uses, &hidden); err != nil {
			rows.Close()
			return nil, err
		}
		add(id, kind, uses, hidden)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, k := range s.instanceKindIDs() {
		list := kinds[k]
		if len(list) == 0 {
			continue
		}
		uses, hidden := 0, 0
		for _, x := range list {
			if x.Visible {
				uses++
			} else {
				hidden++
			}
		}
		add(k, "block", uses, hidden)
	}
	res := make([]InventoryType, len(out))
	for i, t := range out {
		res[i] = *t
	}
	slices.SortFunc(res, func(a, b InventoryType) int { return strings.Compare(a.ID, b.ID) })
	return res, nil
}

// InventoryUses lists the uses of one type the caller may see, with paging
// and the total; the others are only counted.
func (s *Service) InventoryUses(ctx context.Context, typ string, o InventoryOptions) (*InventoryPage, error) {
	p, err := requireInventory(ctx)
	if err != nil {
		return nil, err
	}
	if !blockRe.MatchString(typ) || strings.Contains(typ, "/") {
		return nil, apperr.BadRequest("invalid type %q", typ)
	}
	if o.Limit <= 0 || o.Limit > 500 {
		o.Limit = 50
	}
	if o.Offset < 0 {
		o.Offset = 0
	}
	if o.Lang == "" || !s.validLang(o.Lang) {
		o.Lang = s.DefaultLanguage()
	}
	if o.Template != "" && !blockRe.MatchString(o.Template) && o.Template != "core.basic" {
		return nil, apperr.BadRequest("invalid template %q", o.Template)
	}
	f, err := s.acl.ElementFilter(ctx, p, acl.View)
	if err != nil {
		return nil, err
	}
	insts, _, err := s.kindInstances(ctx, typ)
	if err != nil {
		return nil, err
	}
	// never NULL arrays: "x = ANY(NULL)" is NULL, not false
	keys, names, hrefs, places, hiddenKeys := []string{}, []string{}, []string{}, []string{}, []string{}
	visible := []bool{}
	for _, x := range insts {
		keys, names, hrefs, places, visible = append(keys, x.Key), append(names, x.Name), append(hrefs, x.Href), append(places, x.Place), append(visible, x.Visible)
		if !x.Visible {
			hiddenKeys = append(hiddenKeys, x.Key)
		}
	}
	var args []any
	arg := func(v any) string { args = append(args, v); return "$" + strconv.Itoa(len(args)) }
	ef := f.SQLWith("e", arg)
	vis := invVis(f, p.UserID, arg)
	T, L, TPL := arg(typ), arg(o.Lang), arg(o.Template)
	title := `COALESCE(NULLIF(e.titles->>` + L + `, ''), e.titles->>e.original_lang, '')`
	// the place of a placement as text (for searching and sorting): the
	// category or element page it is on, else the level
	// acl: the place is only shown for uses the caller may see (invVis)
	place := `COALESCE((SELECT COALESCE(NULLIF(c.titles->>` + L + `, ''), c.titles->>c.original_lang, '') FROM categories c WHERE p.level = 'category' AND c.id::text = p.target),
		(SELECT COALESCE(NULLIF(x.titles->>` + L + `, ''), x.titles->>x.original_lang, '') FROM elements x WHERE p.level = 'instance' AND x.id::text = p.target), p.level)`
	// acl: filtered by row (v: ElementFilter, invVis); only rows with v are listed
	uses := `
		SELECT 'element' AS kind, e.id AS eid, e.category_id AS cid, '' AS inst, '' AS href, '' AS iplace, '' AS block, '' AS level, '' AS target,
			'' AS template, '' AS position, ` + title + ` AS name,
			COALESCE((SELECT COALESCE(NULLIF(c.titles->>` + L + `, ''), c.titles->>c.original_lang, '') FROM categories c WHERE c.id = e.category_id), '') AS place, ` + ef + ` AS v
		FROM elements e WHERE e.deleted_at IS NULL AND e.type = ` + T + `
		UNION ALL
		SELECT 'placement', e.id, e.category_id, '', '', '', p.block, p.level, p.target, p.template, p.position, ` + title + `, ` + place + `, (` + ef + `) AND ` + vis + `
		FROM placements p JOIN elements e ON e.id = substring(p.block from ` + elementBlockRe() + `)::bigint AND e.deleted_at IS NULL
		WHERE e.type = ` + T + `
		UNION ALL
		SELECT 'instance', 0, 0, i.key, i.href, i.place, '', '', '', '', '', i.name, i.place, i.v
		FROM unnest(` + arg(keys) + `::text[], ` + arg(names) + `::text[], ` + arg(hrefs) + `::text[], ` + arg(places) + `::text[], ` + arg(visible) + `::boolean[]) AS i(key, name, href, place, v)
		UNION ALL
		SELECT 'placement', 0, 0, split_part(p.block, '/', 2), '', '', p.block, p.level, p.target, p.template, p.position,
			COALESCE((SELECT n FROM unnest(` + arg(keys) + `::text[], ` + arg(names) + `::text[]) AS k(key, n) WHERE k.key = split_part(p.block, '/', 2)), ''), ` + place + `,
			` + vis + ` AND NOT (split_part(p.block, '/', 2) = ANY(` + arg(hiddenKeys) + `::text[]))
		FROM placements p WHERE split_part(p.block, '/', 1) = ` + T + ` AND substring(p.block from ` + elementBlockRe() + `) IS NULL`
	tplCond := `(` + TPL + ` = '' OR u.template = '' OR u.template = ` + TPL + `)`
	q := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(o.Q), "%", ""), "_", "")
	Q := arg(q)
	qCond := `(` + Q + ` = '' OR u.name ILIKE '%' || ` + Q + ` || '%' OR u.place ILIKE '%' || ` + Q + ` || '%')`
	order := "lower(u.name), lower(u.place), u.template, u.position"
	switch o.Sort {
	case "place":
		order = "lower(u.place), lower(u.name), u.template, u.position"
	case "template":
		order = "u.template, lower(u.name), lower(u.place), u.position"
	case "position":
		order = "u.position, lower(u.name), lower(u.place), u.template"
	}
	page := &InventoryPage{Type: typ, Kind: "block", Items: []InventoryUse{}}
	// acl: filtered (ElementFilter, invVis; the instances by their plugin) – the others only counted
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE u.v AND `+qCond+`), count(*) FILTER (WHERE NOT u.v) FROM (`+uses+`) u WHERE `+tplCond, args...).Scan(&page.Total, &page.Hidden); err != nil {
		return nil, err
	}
	if s.Type(typ) != nil {
		page.Kind = "element"
	}
	// acl: filtered (ElementFilter, invVis; the instances by their plugin)
	rows, err := s.pool.Query(ctx, `SELECT u.kind, u.eid, u.cid, u.inst, u.href, u.iplace, u.block, u.level, u.target, u.template, u.position, u.name
		FROM (`+uses+`) u WHERE u.v AND `+tplCond+` AND `+qCond+` ORDER BY `+order+` LIMIT `+arg(o.Limit)+` OFFSET `+arg(o.Offset), args...)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (InventoryUse, error) {
		var u InventoryUse
		err := r.Scan(&u.Kind, &u.ElementID, &u.CategoryID, &u.Instance, &u.Href, &u.InstancePlace, &u.Block, &u.Level, &u.Target, &u.Template, &u.Position, &u.Name)
		return u, err
	})
	if err != nil {
		return nil, err
	}
	// the paths of the categories and the names of the element pages
	cats := []int64{}
	els := []int64{}
	for _, u := range list {
		if u.CategoryID > 0 {
			cats = append(cats, u.CategoryID)
		}
		if id, err := strconv.ParseInt(u.Target, 10, 64); err == nil && id > 0 {
			switch u.Level {
			case LevelCategory:
				cats = append(cats, id)
			case LevelInstance:
				els = append(els, id)
			}
		}
	}
	paths, err := s.categoryPaths(ctx, cats, o.Lang)
	if err != nil {
		return nil, err
	}
	titles := map[int64]string{}
	if len(els) > 0 {
		// acl: the element pages of placements the caller may see (invVis)
		trows, err := s.pool.Query(ctx, `SELECT e.id, `+strings.ReplaceAll(title, L, "$2")+` FROM elements e WHERE e.id = ANY($1)`, els, o.Lang)
		if err != nil {
			return nil, err
		}
		for trows.Next() {
			var id int64
			var t string
			if err := trows.Scan(&id, &t); err != nil {
				trows.Close()
				return nil, err
			}
			titles[id] = t
		}
		trows.Close()
	}
	for i := range list {
		u := &list[i]
		if u.CategoryID > 0 {
			u.CategoryPath = paths[u.CategoryID]
		}
		if id, err := strconv.ParseInt(u.Target, 10, 64); err == nil {
			switch u.Level {
			case LevelCategory:
				u.TargetPath = paths[id]
			case LevelInstance:
				u.TargetName = titles[id]
			}
		}
	}
	page.Items = list
	return page, nil
}

// categoryPaths returns the titles from the top for each category.
func (s *Service) categoryPaths(ctx context.Context, ids []int64, lang string) (map[int64][]string, error) {
	paths := map[int64][]string{}
	if len(ids) == 0 {
		return paths, nil
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	// acl: the categories of results that were filtered already
	rows, err := s.pool.Query(ctx, `SELECT c.id, ARRAY(SELECT a.titles FROM categories a WHERE a.path @> c.path ORDER BY nlevel(a.path))
		FROM categories c WHERE c.id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var ts []map[string]string
		if err := rows.Scan(&id, &ts); err != nil {
			return nil, err
		}
		for _, t := range ts {
			paths[id] = append(paths[id], firstText(t, lang, s.DefaultLanguage()))
		}
	}
	return paths, rows.Err()
}
