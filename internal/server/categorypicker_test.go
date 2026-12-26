package server_test

import (
	"fmt"
	"net/url"
	"slices"
	"testing"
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
