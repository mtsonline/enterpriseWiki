package server_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/importfile"
)

// TestImportScheduledDraft: a post the source planned for later comes as a
// draft that is not published by itself, its planned date named for
// review (decision of the project owner of 26.12.2026). Its date in the
// future does not count as an edit: the run is undone. A draft edited
// after the writing still stops the undoing.
func TestImportScheduledDraft(t *testing.T) {
	ctx := context.Background()
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	write := func(name string) (app.ImportRun, app.ImportResult) {
		t.Helper()
		path := filepath.Join(t.TempDir(), name+".ewikiimport")
		w, err := importfile.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		md := func(s string) *importfile.Body { return &importfile.Body{Format: importfile.FormatMarkdown, Source: s} }
		for _, l := range []importfile.Line{
			{Kind: "category", Ref: "c-1", Title: "Blog " + name},
			{Kind: "element", Ref: "e-1", Category: "c-1", Type: "core.html", State: "draft", CreatedAt: "2029-12-30T10:00:00Z"},
			{Kind: "revision", Element: "e-1", Number: 1, Lang: "en", Title: "Scheduled " + name, Body: md("later\n"), At: "2030-01-01T00:00:00Z"},
		} {
			if err := w.Add(&l); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(&importfile.Manifest{Tool: importfile.Tool{Name: "test", Version: "1"}, Needs: []string{"type:core.html"},
			Source: map[string]string{"system": "scheduledtest"}}, []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path) // #nosec G304 -- a file of the test
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.Sum256(raw)
		run := uploadImport(t, e, admin, path, hex.EncodeToString(h[:]))
		admin.must("PUT", fmt.Sprintf("/api/v1/admin/imports/%d/answers", run.ID), map[string]any{"target": 0, "drafts": true}, nil, 200)
		runImport(t, e, admin, run.ID, "test")
		return runImport(t, e, admin, run.ID, "write")
	}
	draftOf := func(run int64) (id int64, publishAt *string) {
		t.Helper()
		if err := e.app.DB.QueryRow(ctx, `SELECT d.id, d.publish_at::text FROM import_refs r JOIN element_drafts d ON d.id = r.target_id
			WHERE r.run_id = $1 AND r.kind = 'draft'`, run).Scan(&id, &publishAt); err != nil {
			t.Fatal(err)
		}
		return id, publishAt
	}

	run, res := write("plain")
	if run.State != "written" || res.Counts["draft"]+res.Counts["element"] == 0 {
		t.Fatalf("writing: %s %+v", run.State, res)
	}
	named := false
	for _, it := range res.Review {
		if it.Code == "scheduled" && it.Detail == "2030-01-01T00:00:00Z" {
			named = true
		}
	}
	if !named {
		t.Fatalf("the planned date is not named: %+v", res.Review)
	}
	if _, publishAt := draftOf(run.ID); publishAt != nil {
		t.Fatalf("the draft is published by itself at %s", *publishAt)
	}
	var plan app.ImportUndoPlan
	admin.must("GET", fmt.Sprintf("/api/v1/admin/imports/%d/undo", run.ID), nil, &plan, 200)
	if len(plan.Changed) != 0 {
		t.Fatalf("the planned date counts as an edit: %+v", plan.Changed)
	}
	admin.must("POST", fmt.Sprintf("/api/v1/admin/imports/%d/undo", run.ID), nil, nil, 200)

	// edited after the writing: not undone
	run, _ = write("edited")
	d, _ := draftOf(run.ID)
	admin.must("PUT", fmt.Sprintf("/api/v1/drafts/%d", d), map[string]any{"title": "Scheduled, edited", "body": map[string]any{"format": "markdown", "source": "changed\n"}}, nil, 200)
	admin.must("POST", fmt.Sprintf("/api/v1/admin/imports/%d/undo", run.ID), nil, nil, 409)
}
