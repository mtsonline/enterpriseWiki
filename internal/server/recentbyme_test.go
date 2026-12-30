package server_test

import (
	"fmt"
	"testing"
)

// TestRecentlyEditedByMe: "my latest pages" counts each page once, at the
// person's newest own revision, newest first, and leaves out pages that are
// deleted or that the person may no longer see, also when the person has
// far more revisions than one batch read (the list is read in batches of
// 1000 through the index of the revisions).
func TestRecentlyEditedByMe(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var rita struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "rita", "password": "Recent-Pw-1234567", "display_name": "Rita"}, &rita, 201)
	type ref struct {
		ID int64 `json:"id"`
	}
	var open, closed ref
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Rita's"}}, &open, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Closed later"}}, &closed, 201)
	var rule ref
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": rita.ID, "permissions": 7}, nil, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", closed.ID), map[string]any{"subject_type": "user", "subject_id": rita.ID, "permissions": 7}, &rule, 201)
	r := e.client()
	r.login("rita", "Recent-Pw-1234567")
	page := func(cat int64, title string) int64 {
		var p ref
		r.must("POST", "/api/v1/elements", map[string]any{"category_id": cat, "type": "core.html", "title": title,
			"body": map[string]any{"format": "markdown", "source": "x"}}, &p, 201)
		return p.ID
	}
	a, b, c, gone, hidden := page(open.ID, "A"), page(open.ID, "B"), page(open.ID, "C"), page(open.ID, "Gone"), page(closed.ID, "Hidden")
	ctx := t.Context()
	// times, oldest first: C, then 2500 revisions of B, then A, then the
	// pages that will be deleted (1500 more revisions) or hidden (the rule
	// on its category is removed); the visible ones lie behind full batches
	at := func(id int64, minutesAgo int) {
		t.Helper()
		if _, err := e.app.DB.Exec(ctx, `UPDATE element_revisions SET created_at = now() - make_interval(mins => $2) WHERE element_id = $1`, id, minutesAgo); err != nil {
			t.Fatal(err)
		}
	}
	at(c, 5000)
	at(b, 4500)
	at(a, 100)
	at(gone, 10)
	at(hidden, 5)
	if _, err := e.app.DB.Exec(ctx, `INSERT INTO element_revisions (element_id, lang, rev, title, body, created_by, created_at)
		SELECT $1, 'en', 1 + g, 'B', '{}', $2, now() - make_interval(mins => 4000) + make_interval(secs => g)
		FROM generate_series(1, 2500) g`, b, rita.ID); err != nil {
		t.Fatal(err)
	}
	// many revisions of the page that will be deleted, newer than A
	if _, err := e.app.DB.Exec(ctx, `INSERT INTO element_revisions (element_id, lang, rev, title, body, created_by, created_at)
		SELECT $1, 'en', 100 + g, 'Gone', '{}', $2, now() - make_interval(mins => 9) - make_interval(secs => g) FROM generate_series(1, 1500) g`, gone, rita.ID); err != nil {
		t.Fatal(err)
	}
	admin.must("DELETE", fmt.Sprintf("/api/v1/elements/%d", gone), nil, nil, 204)
	admin.must("DELETE", fmt.Sprintf("/api/v1/acl/%d", rule.ID), nil, nil, 204)

	var list []struct {
		ID int64 `json:"id"`
	}
	r.must("GET", "/api/v1/recent?by=me&limit=10", nil, &list, 200)
	got := []int64{}
	for _, x := range list {
		got = append(got, x.ID)
	}
	if fmt.Sprint(got) != fmt.Sprint([]int64{a, b, c}) {
		t.Fatalf("my latest pages: %v, want %v (A, B, C)", got, []int64{a, b, c})
	}
	r.must("GET", "/api/v1/recent?by=me&limit=2", nil, &list, 200)
	if len(list) != 2 || list[0].ID != a || list[1].ID != b {
		t.Fatalf("the first two: %+v", list)
	}
}
