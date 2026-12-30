package content

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// The categories of the category pickers (load test of large wikis,
// 24.12.2026, point D). A small wiki gets its whole tree at once, as
// before. A large one gets only what a picker needs to start with: the
// upper two levels and the way to the chosen category with the siblings on
// it; further categories are found by a search in their titles, which
// brings each match with the categories above it. So a wiki of 100 000
// categories never sends them all, and no category is out of reach.
//
// The tree of the pickers reads the wiki level by level instead: each
// level (Parent) and each search page by page, so a level is complete
// however large it is (decision of the project owner of 26.12.2026: no
// list may end while there are further categories).

// PickerTreeMax is the most categories a picker gets in one answer.
const PickerTreeMax = 5000

// pickerMatches is the most matches one page of a search brings.
const pickerMatches = 200

// pickerTopLevels are the levels a large wiki sends from the top.
const pickerTopLevels = 2

// PickerPage is the most categories one page of a level or of the matches
// of a search brings; the next page continues after the last one, so a
// level of any size is complete when it is read page by page.
const PickerPage = 200

// PickerOptions select the categories of a picker.
type PickerOptions struct {
	Limit  int    // the whole tree when there are at most this many categories (default 2000, at most PickerTreeMax)
	Around int64  // the chosen category: the way to it and its siblings
	Q      string // a search in the titles (at least 2 characters), page by page
	// Parent asks for one level of the tree, page by page: the children of
	// the category (0: the top level) the caller may see.
	Parent *int64
	// After continues a level or a search after this category (the Next of
	// the page before).
	After int64
	// Path asks for the way to one category: it and the categories above.
	Path int64
}

// PickerNode is a category in a picker.
type PickerNode struct {
	TreeNode
	HasChildren bool `json:"has_children"`
}

// PickerTree is the answer for a picker: Complete when Nodes holds every
// category the caller may see.
type PickerTree struct {
	Nodes    []PickerNode `json:"nodes"`
	Complete bool         `json:"complete"`
	// More: a level or a search has further categories after this page;
	// Next is where the next page continues (After).
	More bool  `json:"more,omitempty"`
	Next int64 `json:"next,omitempty"`
	// Matches are the matches of a search among Nodes (the others are the
	// categories above them), in the order of the search.
	Matches []int64 `json:"matches,omitempty"`
}

// CategoryPicker returns the categories of a picker, in tree order, with
// the caller's permissions: the categories the caller may see (view or
// manage on the category and every category above it), as in Tree.
func (s *Service) CategoryPicker(ctx context.Context, o PickerOptions) (*PickerTree, error) {
	if o.Limit <= 0 {
		o.Limit = 2000
	}
	o.Limit = min(o.Limit, PickerTreeMax)
	switch {
	case o.Parent != nil:
		return s.pickerLevel(ctx, *o.Parent, o.After)
	case o.Path > 0:
		return s.pickerPath(ctx, o.Path)
	}
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM categories WHERE deleted_at IS NULL AND NOT site`).Scan(&total); err != nil {
		return nil, err
	}
	q := strings.TrimSpace(o.Q)
	if total <= o.Limit && q == "" {
		nodes, err := s.Tree(ctx, o.Limit)
		if err != nil {
			return nil, err
		}
		out := &PickerTree{Nodes: make([]PickerNode, 0, len(nodes)), Complete: true}
		parents := map[int64]bool{}
		for _, n := range nodes {
			if n.ParentID != nil {
				parents[*n.ParentID] = true
			}
		}
		for _, n := range nodes {
			out.Nodes = append(out.Nodes, PickerNode{TreeNode: n, HasChildren: parents[n.ID]})
		}
		return out, nil
	}
	// a part of the tree: the upper levels, the way to the chosen category
	// with its siblings, the matches of a search with the categories above
	// them (each through an index: path, parent, the titles at most once)
	var ids []int64
	if q == "" {
		rows, err := s.pool.Query(ctx, `SELECT id FROM categories WHERE deleted_at IS NULL AND NOT site AND nlevel(path) <= $1
			ORDER BY nlevel(path), position, id LIMIT $2`, pickerTopLevels, PickerTreeMax)
		if err != nil {
			return nil, err
		}
		if ids, err = pgx.CollectRows(rows, pgx.RowTo[int64]); err != nil {
			return nil, err
		}
		if o.Around > 0 {
			// the categories above and the chosen one, and the children of
			// each of them (the siblings on the way down)
			rows, err := s.pool.Query(ctx, `SELECT c.id FROM categories a JOIN categories c ON c.path @> a.path
				WHERE a.id = $1 AND a.deleted_at IS NULL AND c.deleted_at IS NULL
				UNION SELECT c.id FROM categories a JOIN categories c ON c.parent_id = ANY(string_to_array(a.path::text, '.')::bigint[])
				WHERE a.id = $1 AND a.deleted_at IS NULL AND c.deleted_at IS NULL AND NOT c.site
				LIMIT $2`, o.Around, PickerTreeMax)
			if err != nil {
				return nil, err
			}
			more, err := pgx.CollectRows(rows, pgx.RowTo[int64])
			if err != nil {
				return nil, err
			}
			ids = append(ids, more...)
		}
	} else {
		if len([]rune(q)) < 2 {
			return &PickerTree{Nodes: []PickerNode{}}, nil
		}
		like := "%" + strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(q, `\`, `\\`), "%", `\%`), "_", `\_`) + "%"
		// only categories the caller may see count as matches, so that
		// others never crowd them out of the result
		seen, all, err := s.acl.WithAny(ctx, identity.From(ctx), acl.View|acl.Manage)
		if err != nil {
			return nil, err
		}
		if seen == nil {
			seen = []int64{}
		}
		// one page of matches (one more tells whether there are further
		// ones), in a fixed order: level, position, id; the next page
		// continues after the last match
		args := []any{like, pickerMatches + 1, all, seen, o.After}
		rows, err := s.pool.Query(ctx, `SELECT id FROM categories WHERE deleted_at IS NULL AND NOT site
				AND ($3 OR `+acl.InList("id", "$4", "bigint")+`)
				AND EXISTS (SELECT 1 FROM jsonb_each_text(titles) t WHERE t.value ILIKE $1)
				AND ($5 = 0 OR (nlevel(path), position, id) > (SELECT nlevel(path), position, id FROM categories WHERE id = $5))
			ORDER BY nlevel(path), position, id LIMIT $2`, acl.Planned(args)...)
		if err != nil {
			return nil, err
		}
		matches, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return nil, err
		}
		out := &PickerTree{}
		if len(matches) > pickerMatches {
			matches = matches[:pickerMatches]
			out.More, out.Next = true, matches[len(matches)-1]
		}
		// the matches with the categories above them (the way to each)
		rows, err = s.pool.Query(ctx, `SELECT a.id FROM categories m JOIN categories a ON a.path @> m.path
			WHERE m.id = ANY($1) AND a.deleted_at IS NULL`, matches)
		if err != nil {
			return nil, err
		}
		if ids, err = pgx.CollectRows(rows, pgx.RowTo[int64]); err != nil {
			return nil, err
		}
		if out.Nodes, err = s.pickerNodes(ctx, ids); err != nil {
			return nil, err
		}
		shown := map[int64]bool{}
		for _, n := range out.Nodes {
			shown[n.ID] = true
		}
		for _, id := range matches {
			if shown[id] {
				out.Matches = append(out.Matches, id)
			}
		}
		return out, nil
	}
	nodes, err := s.pickerNodes(ctx, ids)
	if err != nil {
		return nil, err
	}
	return &PickerTree{Nodes: nodes}, nil
}

// pickerLevel returns one page of a level of the tree: the children of
// parent (0: the top level) the caller may see, in the order of the tree,
// after the category after. Only categories the caller may see fill the
// page, so no page is cut short by others; a level the caller may not see
// (parent or a category above it hidden from them) is empty.
func (s *Service) pickerLevel(ctx context.Context, parent, after int64) (*PickerTree, error) {
	out := &PickerTree{Nodes: []PickerNode{}}
	var above []int64
	if parent > 0 {
		var p string
		err := s.pool.QueryRow(ctx, `SELECT path::text FROM categories WHERE id = $1 AND deleted_at IS NULL AND NOT site`, parent).Scan(&p)
		if errors.Is(err, pgx.ErrNoRows) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		above = parsePath(p) // the parent and the categories above it
	}
	seen, all, err := s.acl.WithAny(ctx, identity.From(ctx), acl.View|acl.Manage)
	if err != nil {
		return nil, err
	}
	if seen == nil {
		seen = []int64{}
	}
	args := []any{parent, PickerPage + 1, all, seen, after}
	rows, err := s.pool.Query(ctx, `SELECT id FROM categories WHERE deleted_at IS NULL AND NOT site
			AND (($1 = 0 AND parent_id IS NULL) OR parent_id = $1)
			AND ($3 OR `+acl.InList("id", "$4", "bigint")+`)
			AND ($5 = 0 OR (personal_root, position, id) > (SELECT personal_root, position, id FROM categories WHERE id = $5))
		ORDER BY personal_root, position, id LIMIT $2`, acl.Planned(args)...)
	if err != nil {
		return nil, err
	}
	children, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, err
	}
	if len(children) > PickerPage {
		children = children[:PickerPage]
		out.More, out.Next = true, children[len(children)-1]
	}
	if len(children) == 0 {
		out.More, out.Next = false, 0
		return out, nil
	}
	// pickerNodes checks every category above as well; only the children
	// are answered
	nodes, err := s.pickerNodes(ctx, append(slices.Clone(above), children...))
	if err != nil {
		return nil, err
	}
	want := map[int64]bool{}
	for _, id := range children {
		want[id] = true
	}
	for _, n := range nodes {
		if want[n.ID] {
			out.Nodes = append(out.Nodes, n)
		}
	}
	if len(out.Nodes) == 0 {
		out.More, out.Next = false, 0 // the level is not visible to the caller
	}
	return out, nil
}

// pickerPath returns the way to one category: it and the categories above
// it, if the caller may see all of them (else nothing).
func (s *Service) pickerPath(ctx context.Context, id int64) (*PickerTree, error) {
	var p string
	err := s.pool.QueryRow(ctx, `SELECT path::text FROM categories WHERE id = $1 AND deleted_at IS NULL AND NOT site`, id).Scan(&p)
	if errors.Is(err, pgx.ErrNoRows) {
		return &PickerTree{Nodes: []PickerNode{}}, nil
	}
	if err != nil {
		return nil, err
	}
	nodes, err := s.pickerNodes(ctx, parsePath(p))
	if err != nil {
		return nil, err
	}
	if len(nodes) == 0 || nodes[len(nodes)-1].ID != id {
		return &PickerTree{Nodes: []PickerNode{}}, nil
	}
	return &PickerTree{Nodes: nodes}, nil
}

// pickerNodes loads the categories ids (each once) with the categories
// above them, leaves out those the caller may not see and sorts them in
// tree order.
func (s *Service) pickerNodes(ctx context.Context, ids []int64) ([]PickerNode, error) {
	slices.Sort(ids)
	ids = slices.Compact(ids)
	rows, err := s.pool.Query(ctx, `SELECT c.id, c.parent_id, nlevel(c.path), c.titles, c.path::text, c.hidden, c.personal_root, c.position,
			EXISTS (SELECT 1 FROM categories ch WHERE ch.parent_id = c.id AND ch.deleted_at IS NULL)
		FROM categories c WHERE c.id = ANY($1) AND c.deleted_at IS NULL AND NOT c.site`, ids)
	if err != nil {
		return nil, err
	}
	type row struct {
		n        PickerNode
		path     []int64
		personal bool
		position int
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		var p string
		err := r.Scan(&x.n.ID, &x.n.ParentID, &x.n.Depth, &x.n.Titles, &p, &x.n.Hidden, &x.personal, &x.position, &x.n.HasChildren)
		x.path = parsePath(p)
		return x, err
	})
	if err != nil {
		return nil, err
	}
	byID := map[int64]*row{}
	for i := range all {
		byID[all[i].n.ID] = &all[i]
	}
	perms, err := s.acl.PermsMap(ctx, identity.From(ctx), ids)
	if err != nil {
		return nil, err
	}
	var out []*row
	for i := range all {
		x := &all[i]
		visible := true
		for _, a := range x.path {
			// every category above must be there (the queries bring them)
			// and visible, as in Tree
			if byID[a] == nil || perms[a]&(acl.View|acl.Manage) == 0 {
				visible = false
				break
			}
		}
		if visible {
			x.n.Perms = perms[x.n.ID].Strings()
			out = append(out, x)
		}
	}
	// tree order: the siblings' order (personal root last, position, id)
	// along the path
	cmpAt := func(a, b int64) int {
		x, y := byID[a], byID[b]
		return cmp.Or(cmpBool(x.personal, y.personal), cmp.Compare(x.position, y.position), cmp.Compare(a, b))
	}
	slices.SortFunc(out, func(a, b *row) int {
		for i := 0; i < len(a.path) && i < len(b.path); i++ {
			if a.path[i] != b.path[i] {
				return cmpAt(a.path[i], b.path[i])
			}
		}
		return cmp.Compare(len(a.path), len(b.path))
	})
	nodes := make([]PickerNode, len(out))
	for i, x := range out {
		nodes[i] = x.n
	}
	return nodes, nil
}

func cmpBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case !a:
		return -1
	}
	return 1
}
