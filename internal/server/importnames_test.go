package server_test

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/app"
)

// TestImportNameAssign: a name of the source without an account is listed
// with its versions, comments and the import it came from, and accounts of
// the same name as suggestions. Only who may import lists and assigns.
// Assigned, its versions and comments get the account and "changed by"
// shows it; undoing the import still finds nothing edited. Taken back,
// everything shows the name again and stands with whom it stood before.
// A plugin that took part must be on to take it back. The list pages
// through names longer than an index entry, each name once.
func TestImportNameAssign(t *testing.T) {
	ctx := context.Background()
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	dir := t.TempDir()
	file := filepath.Join(dir, "names.ewikiimport")
	run := uploadImport(t, e, admin, file, writeImport(t, file, "## Second\n\nmore\n", []byte("notes\n")))
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/imports/%d/answers", run.ID), map[string]any{"target": 0}, nil, 200)
	runImport(t, e, admin, run.ID, "test")
	if run, _ = runImport(t, e, admin, run.ID, "write"); run.State != "written" {
		t.Fatalf("writing: %s %s", run.State, run.Error)
	}
	var el, standIn int64
	if err := e.app.DB.QueryRow(ctx, `SELECT r.target_id, (SELECT created_by FROM element_revisions WHERE element_id = r.target_id LIMIT 1)
		FROM import_refs r WHERE r.run_id = $1 AND r.ref = 'e-1'`, run.ID).Scan(&el, &standIn); err != nil {
		t.Fatal(err)
	}
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := e.app.DB.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	const pw = "Passw0rd!Passw0rd"
	var bob, namesake struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "bob", "password": pw, "display_name": "Bob Builder", "email": "bob@example.com", "roles": []int64{}}, &bob, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "anna", "password": pw, "display_name": "anna", "email": "anna@example.com", "roles": []int64{}}, &namesake, 201)

	type names struct {
		Names []app.ImportName `json:"names"`
		More  bool             `json:"more"`
	}
	list := func(q string) names {
		t.Helper()
		var res names
		admin.must("GET", "/api/v1/admin/imports/names?"+url.Values{"q": {q}}.Encode(), nil, &res, 200)
		return res
	}
	got := list("ann")
	if len(got.Names) != 1 || got.Names[0].Name != "Anna" || got.Names[0].Counts["revisions"] != 2 || got.Names[0].Counts["comments"] != 1 ||
		len(got.Names[0].Runs) != 1 || got.Names[0].Runs[0].ID != run.ID || len(got.Names[0].Suggestions) != 1 || got.Names[0].Suggestions[0].ID != namesake.ID {
		t.Fatalf("names: %+v", got)
	}
	// suggested only: nothing was assigned
	if n := count(`SELECT count(*) FROM element_revisions WHERE element_id = $1 AND created_by = $2`, el, namesake.ID); n != 0 {
		t.Fatal("a suggestion was assigned on its own")
	}

	// only who may import
	other := e.client()
	other.login("bob", pw)
	other.must("GET", "/api/v1/admin/imports/names", nil, nil, 403)
	other.must("POST", "/api/v1/admin/imports/names/assign", map[string]any{"name": "Anna", "user_id": bob.ID}, nil, 403)
	other.must("GET", "/api/v1/admin/imports/names/assigned", nil, nil, 403)
	admin.must("POST", "/api/v1/admin/imports/names/assign", map[string]any{"name": "Nobody", "user_id": bob.ID}, nil, 404)
	admin.must("POST", "/api/v1/admin/imports/names/assign", map[string]any{"name": "Anna", "user_id": 999999}, nil, 400)
	if n := count(`SELECT count(*) FROM import_name_assignments`); n != 0 {
		t.Fatalf("refused assignments kept: %d", n)
	}

	assign := func() app.ImportNameAssignment {
		t.Helper()
		var a app.ImportNameAssignment
		admin.must("POST", "/api/v1/admin/imports/names/assign", map[string]any{"name": "Anna", "user_id": bob.ID}, &a, 200)
		if a.Counts["revisions"] != 2 || a.Counts["comments"] != 1 || a.User.ID != bob.ID {
			t.Fatalf("assigned: %+v", a)
		}
		return a
	}
	a := assign()
	var revs []struct {
		Author   string `json:"author"`
		Imported bool   `json:"imported"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d/revisions", el), nil, &revs, 200)
	for _, r := range revs {
		if r.Author != "Bob Builder" || r.Imported {
			t.Fatalf("version after the assignment: %+v", r)
		}
	}
	var page struct {
		UpdatedBy string `json:"updated_by"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", el), nil, &page, 200)
	if page.UpdatedBy != "Bob Builder" {
		t.Fatalf("changed by after the assignment: %q", page.UpdatedBy)
	}
	if n := count(`SELECT count(*) FROM plugin_comments WHERE element_id = $1 AND author_id = $2 AND author = 'Bob Builder' AND imported_author IS NULL`, el, bob.ID); n != 1 {
		t.Fatal("the comment did not get the account")
	}
	if n := count(`SELECT count(*) FROM audit_log WHERE action = 'import.author_assign' AND entity_id = $1`, a.ID); n != 1 {
		t.Fatal("no audit entry of the assignment")
	}
	if n := count(`SELECT count(*) FROM notifications WHERE user_id = $1`, bob.ID); n != 0 {
		t.Fatal("the assignment notified")
	}
	if got := list(""); len(got.Names) != 0 {
		t.Fatalf("an assigned name is still listed: %+v", got)
	}
	// nothing left to assign
	admin.must("POST", "/api/v1/admin/imports/names/assign", map[string]any{"name": "Anna", "user_id": namesake.ID}, nil, 404)
	// an assignment is no edit: the import can still be undone
	var plan app.ImportUndoPlan
	admin.must("GET", fmt.Sprintf("/api/v1/admin/imports/%d/undo", run.ID), nil, &plan, 200)
	if len(plan.Changed) != 0 {
		t.Fatalf("the assignment counts as an edit: %+v", plan.Changed)
	}
	var assigned struct {
		Assignments []app.ImportNameAssignment `json:"assignments"`
	}
	admin.must("GET", "/api/v1/admin/imports/names/assigned?q=ANN", nil, &assigned, 200)
	if len(assigned.Assignments) != 1 || assigned.Assignments[0].ID != a.ID || assigned.Assignments[0].Counts["comments"] != 1 {
		t.Fatalf("assigned names: %+v", assigned)
	}

	// taken back: the name again, with whom it stood before
	unassign := func(id int64, want int) {
		t.Helper()
		var res struct {
			Counts map[string]int `json:"counts"`
		}
		admin.must("DELETE", fmt.Sprintf("/api/v1/admin/imports/names/assigned/%d", id), nil, &res, want)
		if want == 200 && (res.Counts["revisions"] != 2 || res.Counts["comments"] != 1) {
			t.Fatalf("taken back: %+v", res)
		}
	}
	unassign(a.ID, 200)
	if n := count(`SELECT count(*) FROM element_revisions WHERE element_id = $1 AND imported_author = 'Anna' AND created_by = $2`, el, standIn); n != 2 {
		t.Fatalf("versions taken back: %d", n)
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d", el), nil, &page, 200)
	if page.UpdatedBy != "Anna" || count(`SELECT count(*) FROM elements WHERE id = $1 AND updated_by = $2`, el, bob.ID) != 0 {
		t.Fatalf("changed by after taking it back: %q", page.UpdatedBy)
	}
	if n := count(`SELECT count(*) FROM plugin_comments WHERE element_id = $1 AND author_id IS NULL AND author = 'Anna' AND imported_author = 'Anna'`, el); n != 1 {
		t.Fatal("the comment was not given back")
	}
	if n := count(`SELECT count(*) FROM audit_log WHERE action = 'import.author_unassign' AND entity_id = $1`, a.ID); n != 1 {
		t.Fatal("no audit entry of taking it back")
	}
	unassign(a.ID, 404)

	// a plugin that took part must be on to take it back
	a = assign()
	admin.must("POST", "/api/v1/admin/plugins/core.comments/disable", nil, nil, 204)
	unassign(a.ID, 409)
	admin.must("POST", "/api/v1/admin/plugins/core.comments/enable", nil, nil, 204)
	unassign(a.ID, 200)

	// many names, some longer than an index entry and alike in their
	// first 500 characters: each listed once, page by page
	long := strings.Repeat("Ö", 1500)
	want := []string{"Anna", long + "1", long + "2"}
	if _, err := e.app.DB.Exec(ctx, `UPDATE element_revisions SET imported_author = $2 WHERE id = (SELECT min(id) FROM element_revisions WHERE element_id = $1)`, el, long+"1"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.DB.Exec(ctx, `INSERT INTO plugin_comments(element_id, author, body, imported_author) VALUES ($1, $2, 'x', $2)`, el, long+"2"); err != nil {
		t.Fatal(err)
	}
	for i := range 60 {
		n := fmt.Sprintf("Person %02d", i)
		want = append(want, n)
		if _, err := e.app.DB.Exec(ctx, `INSERT INTO plugin_comments(element_id, author, body, imported_author) VALUES ($1, $2, 'x', $2)`, el, n); err != nil {
			t.Fatal(err)
		}
	}
	var seen []string
	after := ""
	for range 5 {
		var res names
		admin.must("GET", "/api/v1/admin/imports/names?"+url.Values{"after": {after}}.Encode(), nil, &res, 200)
		for _, n := range res.Names {
			seen = append(seen, n.Name)
		}
		if !res.More {
			break
		}
		after = res.Names[len(res.Names)-1].Name
	}
	slices.Sort(seen)
	slices.Sort(want)
	if !slices.Equal(seen, want) {
		t.Fatalf("names page by page: %d of %d", len(seen), len(want))
	}
	// a long name is assigned and taken back like any other
	var la app.ImportNameAssignment
	admin.must("POST", "/api/v1/admin/imports/names/assign", map[string]any{"name": long + "1", "user_id": bob.ID}, &la, 200)
	if la.Counts["revisions"] != 1 {
		t.Fatalf("long name: %+v", la)
	}
	admin.must("DELETE", fmt.Sprintf("/api/v1/admin/imports/names/assigned/%d", la.ID), nil, nil, 200)
	if n := count(`SELECT count(*) FROM element_revisions WHERE imported_author = $1`, long+"1"); n != 1 {
		t.Fatal("the long name was not given back")
	}

	// a deleted account takes its assignments with it
	admin.must("POST", "/api/v1/admin/imports/names/assign", map[string]any{"name": "Anna", "user_id": bob.ID}, &a, 200)
	admin.must("DELETE", fmt.Sprintf("/api/v1/admin/users/%d", bob.ID), nil, nil, 204)
	if n := count(`SELECT count(*) FROM import_name_assignments WHERE id = $1`, a.ID); n != 0 {
		t.Fatal("the assignment of a deleted account stayed")
	}
}
