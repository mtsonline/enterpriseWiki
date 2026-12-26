package server_test

import (
	"fmt"
	"net/url"
	"slices"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/content"
)

// TestCategoryPicker: the categories of a picker. A small wiki gets its
// whole tree (complete); a large one (here: limit below the number of
// categories) the upper two levels and the way to the chosen category with
// its siblings, and a search in the titles finds deeper ones with the
// categories above them. Categories the caller may not see never come, and
// they never crowd the visible ones out of a search.
func TestCategoryPicker(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var rita struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "rita", "password": "Picker-Pw-1234567", "display_name": "Rita"}, &rita, 201)
	mk := func(parent int64, title string) int64 {
		var c struct {
			ID int64 `json:"id"`
		}
		in := map[string]any{"titles": map[string]string{"en": title}}
		if parent != 0 {
			in["parent_id"] = parent
		}
		admin.must("POST", "/api/v1/categories", in, &c, 201)
		return c.ID
	}
	top := mk(0, "Top")
	a := mk(top, "Level two A")
	b := mk(top, "Level two B")
	a3 := mk(a, "Level three")
	deep := mk(a3, "Deep needle")
	b3 := mk(b, "Other three")
	closed := mk(0, "Closed")
	hidden := mk(closed, "Hidden needle")
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", top), map[string]any{"subject_type": "user", "subject_id": rita.ID, "permissions": 1}, nil, 201)
	r := e.client()
	r.login("rita", "Picker-Pw-1234567")
	type tree struct {
		Nodes []struct {
			ID          int64 `json:"id"`
			Depth       int   `json:"depth"`
			HasChildren bool  `json:"has_children"`
		} `json:"nodes"`
		Complete bool `json:"complete"`
	}
	get := func(c *client, query string) (ids []int64, complete bool, children map[int64]bool) {
		t.Helper()
		var tr tree
		c.must("GET", "/api/v1/categories/picker?"+query, nil, &tr, 200)
		children = map[int64]bool{}
		for _, n := range tr.Nodes {
			ids = append(ids, n.ID)
			children[n.ID] = n.HasChildren
		}
		return ids, tr.Complete, children
	}
	has := func(ids []int64, want ...int64) bool {
		for _, w := range want {
			if !slices.Contains(ids, w) {
				return false
			}
		}
		return true
	}
	// small: everything Rita may see, in tree order, complete
	ids, complete, children := get(r, "")
	if !complete || fmt.Sprint(ids) != fmt.Sprint([]int64{top, a, a3, deep, b, b3}) || !children[a] || children[deep] {
		t.Fatalf("whole tree: %v complete=%v children=%v", ids, complete, children)
	}
	// large: the upper two levels only
	ids, complete, _ = get(r, "limit=3")
	if complete || fmt.Sprint(ids) != fmt.Sprint([]int64{top, a, b}) {
		t.Fatalf("upper levels: %v complete=%v", ids, complete)
	}
	// around the deep category: the way down with the siblings on it
	ids, _, _ = get(r, fmt.Sprintf("limit=3&around=%d", deep))
	if !has(ids, top, a, b, a3, deep) || slices.Contains(ids, b3) {
		t.Fatalf("around the deep category: %v", ids)
	}
	// a search: the match with the categories above it, never a hidden one
	ids, complete, _ = get(r, "q="+url.QueryEscape("needle"))
	if complete || fmt.Sprint(ids) != fmt.Sprint([]int64{top, a, a3, deep}) {
		t.Fatalf("search: %v", ids)
	}
	ids, _, _ = get(admin, "q="+url.QueryEscape("needle"))
	if !has(ids, deep, hidden, closed) {
		t.Fatalf("search as administrator: %v", ids)
	}
	// a short search finds nothing yet; wildcards are taken as text
	if ids, _, _ = get(r, "q=n"); len(ids) != 0 {
		t.Fatalf("one character: %v", ids)
	}
	if ids, _, _ = get(r, "q="+url.QueryEscape("%_")); len(ids) != 0 {
		t.Fatalf("wildcards: %v", ids)
	}
	// many hidden matches do not crowd out the visible one
	for i := range 210 {
		mk(closed, fmt.Sprintf("Hidden needle %d", i))
	}
	if ids, _, _ = get(r, "q=needle"); !has(ids, deep) {
		t.Fatalf("search behind hidden matches: %v", ids)
	}
	_ = hidden
}

// TestCategoryPickerLevels: the tree of the pickers reads one level page
// by page and every category of a level comes exactly once, in the order
// of the tree, however large the level is; a level of a category the
// caller may not see is empty; the way to one category comes with the
// categories above it; a search with more matches than one page goes on
// page by page until all matches came (decision of the project owner of
// 26.12.2026: no list ends while there are further categories).
func TestCategoryPickerLevels(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var rita struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "rita", "password": "Picker-Pw-1234567", "display_name": "Rita"}, &rita, 201)
	mk := func(parent int64, title string) int64 {
		var c struct {
			ID int64 `json:"id"`
		}
		in := map[string]any{"titles": map[string]string{"en": title}}
		if parent != 0 {
			in["parent_id"] = parent
		}
		admin.must("POST", "/api/v1/categories", in, &c, 201)
		return c.ID
	}
	top := mk(0, "Wide top")
	var wide []int64
	for i := range content.PickerPage*2 + 5 {
		wide = append(wide, mk(top, fmt.Sprintf("Wide needle %03d", i)))
	}
	deep := mk(wide[3], "Deep below")
	closed := mk(0, "Closed wide")
	mk(closed, "Behind closed")
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", top), map[string]any{"subject_type": "user", "subject_id": rita.ID, "permissions": 1}, nil, 201)
	r := e.client()
	r.login("rita", "Picker-Pw-1234567")
	type page struct {
		Nodes []struct {
			ID          int64  `json:"id"`
			ParentID    *int64 `json:"parent_id"`
			HasChildren bool   `json:"has_children"`
		} `json:"nodes"`
		More    bool    `json:"more"`
		Next    int64   `json:"next"`
		Matches []int64 `json:"matches"`
	}
	// the whole level, page by page
	var got []int64
	pages := 0
	for after := int64(0); ; pages++ {
		var p page
		r.must("GET", fmt.Sprintf("/api/v1/categories/picker?parent=%d&after=%d", top, after), nil, &p, 200)
		for _, n := range p.Nodes {
			if n.ParentID == nil || *n.ParentID != top {
				t.Fatalf("not a child of the level: %+v", n)
			}
			if n.HasChildren != (n.ID == wide[3]) {
				t.Fatalf("has_children of %d: %v", n.ID, n.HasChildren)
			}
			got = append(got, n.ID)
		}
		if !p.More {
			break
		}
		if len(p.Nodes) != content.PickerPage || p.Next != p.Nodes[len(p.Nodes)-1].ID {
			t.Fatalf("page %d: %d nodes, next %d", pages, len(p.Nodes), p.Next)
		}
		after = p.Next
	}
	if fmt.Sprint(got) != fmt.Sprint(wide) || pages != 2 {
		t.Fatalf("the level page by page (%d pages): %d of %d categories", pages+1, len(got), len(wide))
	}
	// the top level: only what Rita may see
	var p page
	r.must("GET", "/api/v1/categories/picker?parent=0", nil, &p, 200)
	if len(p.Nodes) != 1 || p.Nodes[0].ID != top || p.More {
		t.Fatalf("top level: %+v", p)
	}
	// a level below a category Rita may not see: empty
	p = page{}
	r.must("GET", fmt.Sprintf("/api/v1/categories/picker?parent=%d", closed), nil, &p, 200)
	if len(p.Nodes) != 0 || p.More {
		t.Fatalf("level of a closed category: %+v", p)
	}
	r.must("GET", "/api/v1/categories/picker?parent=x", nil, nil, 400)
	// the way to one category
	p = page{}
	r.must("GET", fmt.Sprintf("/api/v1/categories/picker?path=%d", deep), nil, &p, 200)
	if len(p.Nodes) != 3 || p.Nodes[0].ID != top || p.Nodes[1].ID != wide[3] || p.Nodes[2].ID != deep {
		t.Fatalf("way to the deep category: %+v", p.Nodes)
	}
	p = page{}
	r.must("GET", fmt.Sprintf("/api/v1/categories/picker?path=%d", closed), nil, &p, 200)
	if len(p.Nodes) != 0 {
		t.Fatalf("way to a closed category: %+v", p.Nodes)
	}
	// a search with more matches than one page: every match once
	seen := map[int64]bool{}
	for after := int64(0); ; {
		p = page{} // more and next are left out on the last page
		r.must("GET", "/api/v1/categories/picker?q=needle&after="+fmt.Sprint(after), nil, &p, 200)
		for _, id := range p.Matches {
			if seen[id] || id == top {
				t.Fatalf("match %d twice or not a match", id)
			}
			seen[id] = true
		}
		if !p.More {
			break
		}
		after = p.Next
	}
	if len(seen) != len(wide) {
		t.Fatalf("matches page by page: %d of %d", len(seen), len(wide))
	}
}
