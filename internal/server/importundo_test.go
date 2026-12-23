package server_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/importfile"
)

// writeUndoFile writes an import file with a space, a page below it, a
// file, a comment, a group, a template, a redirect and an old identifier;
// name keeps the files of a test apart.
func writeUndoFile(t *testing.T, name string) (string, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), name+".ewikiimport")
	w, err := importfile.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	sum, size, err := w.AddFile(strings.NewReader("a file of " + name + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	md := func(s string) *importfile.Body { return &importfile.Body{Format: importfile.FormatMarkdown, Source: s} }
	for _, l := range []importfile.Line{
		{Kind: "group", Ref: "g-1", Name: "Team " + name},
		{Kind: "category", Ref: "c-1", Title: "Space " + name},
		{Kind: "category", Ref: "c-2", Parent: "c-1", Title: "Below " + name},
		{Kind: "element", Ref: "e-1", Category: "c-2", Type: "core.html", CreatedAt: "2025-01-02T03:04:05Z"},
		{Kind: "revision", Element: "e-1", Number: 1, Lang: "en", Title: "Page " + name, Body: md("text\n"), At: "2025-01-02T03:04:05Z"},
		{Kind: "file", Ref: "f-1", Element: "e-1", Name: "notes.txt", MediaType: "text/plain", Versions: []importfile.FileVersion{
			{Number: 1, SHA256: sum, Bytes: size, At: "2025-01-03T00:00:00Z"}}},
		{Kind: "comment", Ref: "k-1", Element: "e-1", AuthorName: "Visitor", At: "2025-01-05T00:00:00Z", Body: md("A question\n")},
		{Kind: "permission", Category: "c-1", Subject: "g-1", Rights: []string{"view"}},
		{Kind: "template", Ref: "t-1", Category: "c-1", Name: "Notes " + name, Body: md("Hello\n")},
		{Kind: "redirect", To: "e-1", Source: &importfile.Source{Kind: "post", Path: "/old/" + name}},
		{Kind: "redirect", To: "e-1", Source: &importfile.Source{Kind: "page", ID: "7-" + name}},
	} {
		if err := w.Add(&l); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(&importfile.Manifest{Tool: importfile.Tool{Name: "test", Version: "1"}, Needs: []string{"type:core.html"},
		Source: map[string]string{"system": "undotest"}}, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- a file of the test
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(raw)
	return path, hex.EncodeToString(h[:])
}

// TestImportUndo: a written run is undone as a whole – its categories in
// the trash, its template, redirect, old identifier and group deleted,
// each in the audit log – and can be written again; a reaction does not
// count as an edit. A run whose page got a new version is not undone, and
// the preview names the change. Only who may import undoes.
func TestImportUndo(t *testing.T) {
	ctx := context.Background()
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	write := func(name string) app.ImportRun {
		t.Helper()
		path, sum := writeUndoFile(t, name)
		run := uploadImport(t, e, admin, path, sum)
		if run.State != "checked" {
			t.Fatalf("dry run %s: %s %s", name, run.State, run.Report)
		}
		admin.must("PUT", fmt.Sprintf("/api/v1/admin/imports/%d/answers", run.ID), map[string]any{"target": 0, "permissions": "source"}, nil, 200)
		runImport(t, e, admin, run.ID, "test")
		run, res := runImport(t, e, admin, run.ID, "write")
		if run.State != "written" || res.Counts["group"] != 1 || res.Counts["template"] != 1 || res.Counts["redirect"] != 1 || res.Counts["old_id"] != 1 {
			t.Fatalf("writing %s: %s %+v", name, run.State, res)
		}
		return run
	}
	ref := func(run int64, ref string) int64 {
		t.Helper()
		var id int64
		if err := e.app.DB.QueryRow(ctx, `SELECT target_id FROM import_refs WHERE run_id = $1 AND ref = $2`, run, ref).Scan(&id); err != nil {
			t.Fatalf("ref %s: %v", ref, err)
		}
		return id
	}

	// an edited run is not undone
	edited := write("edited")
	page := ref(edited.ID, "e-1")
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", page), map[string]any{"lang": "en", "title": "Page edited",
		"body": map[string]any{"format": "markdown", "source": "changed\n"}}, nil, 200)
	var plan app.ImportUndoPlan
	admin.must("GET", fmt.Sprintf("/api/v1/admin/imports/%d/undo", edited.ID), nil, &plan, 200)
	found := false
	for _, c := range plan.Changed {
		if c.Kind == "element" && c.ID == page && c.What == "version" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the new version is not named: %+v", plan.Changed)
	}
	admin.must("POST", fmt.Sprintf("/api/v1/admin/imports/%d/undo", edited.ID), nil, nil, 409)
	var editedState string
	if err := e.app.DB.QueryRow(ctx, `SELECT state FROM import_runs WHERE id = $1`, edited.ID).Scan(&editedState); err != nil || editedState != "written" {
		t.Fatalf("a refused undo changed the state: %q %v", editedState, err)
	}
	var deleted *string
	if err := e.app.DB.QueryRow(ctx, `SELECT deleted_at::text FROM categories WHERE id = $1`, ref(edited.ID, "c-1")).Scan(&deleted); err != nil || deleted != nil {
		t.Fatalf("an edited run went to the trash: %v %v", deleted, err)
	}

	// an untouched run (a reaction does not count) is undone
	run := write("clean")
	space, below, el, tpl, grp := ref(run.ID, "c-1"), ref(run.ID, "c-2"), ref(run.ID, "e-1"), ref(run.ID, "t-1"), ref(run.ID, "g-1")
	admin.must("POST", fmt.Sprintf("/api/v1/x/core.reactions/element/%d", el), map[string]any{"emoji": "👍", "on": true}, nil, 200)
	admin.must("GET", fmt.Sprintf("/api/v1/admin/imports/%d/undo", run.ID), nil, &plan, 200)
	if len(plan.Changed) != 0 || len(plan.Categories) != 1 || plan.Categories[0].ID != space || plan.Elements != 1 || plan.Files != 1 || plan.Comments != 1 ||
		len(plan.Templates) != 1 || plan.Redirects != 1 || len(plan.Groups) != 1 || plan.Groups[0].ID != grp || plan.OldIDs != 1 {
		t.Fatalf("preview: %+v", plan)
	}
	// who may not import sees nothing of it
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "ute", "password": "Passw0rd!Passw0rd", "display_name": "Ute", "email": "ute@example.com"}, nil, 201)
	ute := e.client()
	ute.login("ute", "Passw0rd!Passw0rd")
	ute.must("GET", fmt.Sprintf("/api/v1/admin/imports/%d/undo", run.ID), nil, nil, 403)
	ute.must("POST", fmt.Sprintf("/api/v1/admin/imports/%d/undo", run.ID), nil, nil, 403)

	admin.must("POST", fmt.Sprintf("/api/v1/admin/imports/%d/undo", run.ID), nil, nil, 200)
	var state string
	var refs int
	if err := e.app.DB.QueryRow(ctx, `SELECT state, (SELECT count(*) FROM import_refs WHERE run_id = $1) FROM import_runs WHERE id = $1`, run.ID).Scan(&state, &refs); err != nil || state != "undone" || refs != 0 {
		t.Fatalf("after undoing: %s %d %v", state, refs, err)
	}
	var inTrash, root bool
	if err := e.app.DB.QueryRow(ctx, `SELECT deleted_at IS NOT NULL, trash_root FROM categories WHERE id = $1`, space).Scan(&inTrash, &root); err != nil || !inTrash || !root {
		t.Fatalf("the space is not the root in the trash: %v %v %v", inTrash, root, err)
	}
	if err := e.app.DB.QueryRow(ctx, `SELECT (SELECT deleted_at IS NOT NULL FROM categories WHERE id = $1) AND (SELECT deleted_at IS NOT NULL FROM elements WHERE id = $2)`, below, el).Scan(&inTrash); err != nil || !inTrash {
		t.Fatalf("below and the page are not in the trash: %v", err)
	}
	var left int
	if err := e.app.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM element_templates WHERE id = $1) + (SELECT count(*) FROM groups WHERE id = $2)
		+ (SELECT count(*) FROM plugin_seo_redirects WHERE from_path = '/old/clean') + (SELECT count(*) FROM import_old_ids WHERE old_id = '7-clean')`, tpl, grp).Scan(&left); err != nil || left != 0 {
		t.Fatalf("left after undoing: %d %v", left, err)
	}
	for _, action := range []string{"import.undo", "import.undone", "import.undo.template", "import.undo.group", "import.undo.old_ids", "redirect.import_undo", "category.trash"} {
		var n int
		if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = $1`, action).Scan(&n); err != nil || n == 0 {
			t.Errorf("no audit entry %s (%v)", action, err)
		}
	}
	// what the group was stays in the audit log
	var before string
	if err := e.app.DB.QueryRow(ctx, `SELECT before::text FROM audit_log WHERE action = 'import.undo.group' AND entity_id = $1`, grp).Scan(&before); err != nil ||
		!strings.Contains(before, "Team clean") || !strings.Contains(before, fmt.Sprintf(`"category": %d`, space)) {
		t.Fatalf("the group in the audit log: %s %v", before, err)
	}
	// undone once: not again; written again: new categories
	admin.must("POST", fmt.Sprintf("/api/v1/admin/imports/%d/undo", run.ID), nil, nil, 409)
	runImport(t, e, admin, run.ID, "test")
	again, res := runImport(t, e, admin, run.ID, "write")
	if again.State != "written" || res.Counts["category"] != 2 || ref(run.ID, "c-1") == space {
		t.Fatalf("written again: %s %+v", again.State, res)
	}
}
