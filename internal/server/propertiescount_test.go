package server_test

import (
	"strconv"
	"testing"
)

// TestPropertiesCountAhead: the query of properties and the list of
// elements count only up to core.request.count_ahead beyond the page; with
// more they say "more" (counting all rows of a large wiki costs more than
// finding the page).
func TestPropertiesCountAhead(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var c struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Many"}}, &c, 201)
	if _, err := e.app.DB.Exec(t.Context(), `INSERT INTO elements (category_id, type, position, original_lang, titles, created_by, updated_by)
		SELECT $1, 'core.html', g, 'en', jsonb_build_object('en', 'Page ' || lpad(g::text, 3, '0')), u.id, u.id
		FROM generate_series(1, 130) g, (SELECT id FROM users WHERE username = 'admin') u`, c.ID); err != nil {
		t.Fatal(err)
	}
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.request.count_ahead": 100}}, nil, 200)
	query := func(offset int) (total int, more bool, rows int) {
		t.Helper()
		var r struct {
			Rows  []struct{ ID int64 } `json:"rows"`
			Total int                  `json:"total"`
			More  bool                 `json:"more"`
		}
		admin.must("POST", "/api/v1/x/core.properties/query", map[string]any{"sources": []map[string]any{{"kind": "category", "id": c.ID}},
			"limit": 20, "offset": offset}, &r, 200)
		return r.Total, r.More, len(r.Rows)
	}
	if total, more, rows := query(0); total != 100 || !more || rows != 20 {
		t.Fatalf("first page: total %d, more %v, %d rows; want 100, more, 20", total, more, rows)
	}
	// further on, the count reaches the end: exact again
	if total, more, rows := query(40); total != 130 || more || rows != 20 {
		t.Fatalf("from 40: total %d, more %v, %d rows; want 130, not more, 20", total, more, rows)
	}
	var list struct {
		Items []struct{ ID int64 } `json:"items"`
		Total int                  `json:"total"`
		More  bool                 `json:"more"`
	}
	admin.must("GET", "/api/v1/elements?category="+strconv.FormatInt(c.ID, 10)+"&limit=20", nil, &list, 200)
	if list.Total != 100 || !list.More || len(list.Items) != 20 {
		t.Fatalf("list of elements: total %d, more %v, %d items; want 100, more, 20", list.Total, list.More, len(list.Items))
	}
	admin.must("GET", "/api/v1/elements?category="+strconv.FormatInt(c.ID, 10)+"&limit=20&offset=100", nil, &list, 200)
	if list.Total != 130 || list.More || len(list.Items) != 20 {
		t.Fatalf("list of elements from 100: total %d, more %v, %d items", list.Total, list.More, len(list.Items))
	}
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.request.count_ahead": 1000}}, nil, 200)
	if total, more, _ := query(0); total != 130 || more {
		t.Fatalf("with more counted ahead: total %d, more %v", total, more)
	}
}
