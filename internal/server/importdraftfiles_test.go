package server_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/importfile"
)

// TestImportDraftFiles: the files of a page that arrives as a draft go into
// the draft itself (decision of the project owner of 26.12.2026): a picture
// and a link get the address of the file in the wiki, a file the text does
// not name comes as the block "file" at the end; earlier versions are
// named. Nothing goes into the media library, and only who may see the
// draft sees its files; they are no change that stops undoing the run.
func TestImportDraftFiles(t *testing.T) {
	ctx := context.Background()
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	path := filepath.Join(t.TempDir(), "draftfiles.ewikiimport")
	w, err := importfile.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	add := func(data []byte) (string, int64) {
		t.Helper()
		sum, size, err := w.AddFile(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return sum, size
	}
	pic1, picSize1 := add(testPNG(5, 5))
	pic2, picSize2 := add(testPNG(6, 6))
	doc, docSize := add(MinimalPDF("draft report"))
	note, noteSize := add([]byte("a note nobody links\n"))
	md := func(s string) *importfile.Body { return &importfile.Body{Format: importfile.FormatMarkdown, Source: s} }
	for _, l := range []importfile.Line{
		{Kind: "category", Ref: "c-1", Title: "Drafts with files"},
		{Kind: "element", Ref: "e-1", Category: "c-1", Type: "core.html", State: "draft", CreatedAt: "2025-01-02T03:04:05Z"},
		{Kind: "revision", Element: "e-1", Number: 1, Lang: "en", Title: "Unpublished",
			Body: md("![Picture](/.ewiki-import/file/f-1)\n\nSee [the report](/.ewiki-import/file/f-2).\n"), At: "2025-01-02T03:04:05Z"},
		{Kind: "file", Ref: "f-1", Element: "e-1", Name: "picture.png", MediaType: "image/png", Versions: []importfile.FileVersion{
			{Number: 1, SHA256: pic1, Bytes: picSize1, At: "2025-01-02T00:00:00Z"}, {Number: 2, SHA256: pic2, Bytes: picSize2, At: "2025-01-03T00:00:00Z"}}},
		{Kind: "file", Ref: "f-2", Element: "e-1", Name: "report.pdf", MediaType: "application/pdf", Versions: []importfile.FileVersion{
			{Number: 1, SHA256: doc, Bytes: docSize, At: "2025-01-02T00:00:00Z"}}},
		{Kind: "file", Ref: "f-3", Element: "e-1", Name: "note.txt", MediaType: "text/plain", Versions: []importfile.FileVersion{
			{Number: 1, SHA256: note, Bytes: noteSize, At: "2025-01-02T00:00:00Z"}}},
	} {
		if err := w.Add(&l); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(&importfile.Manifest{Tool: importfile.Tool{Name: "test", Version: "1"}, Needs: []string{"type:core.html"},
		Source: map[string]string{"system": "draftfilestest"}}, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- a file of the test
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(raw)
	run := uploadImport(t, e, admin, path, hex.EncodeToString(h[:]))
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/imports/%d/answers", run.ID), map[string]any{"target": 0, "drafts": true}, nil, 200)
	_, res := runImport(t, e, admin, run.ID, "test")
	if res.Counts["file"] != 3 || len(res.Refused) != 0 {
		t.Fatalf("test run: %+v", res)
	}
	run, res = runImport(t, e, admin, run.ID, "write")
	if run.State != "written" || res.Counts["file"] != 3 || len(res.Refused) != 0 {
		t.Fatalf("writing: %s %+v", run.State, res)
	}
	versions := false
	for _, it := range res.Review {
		if it.Code == "draft_file_versions" && it.Ref == "f-1" && it.Detail == "1" {
			versions = true
		}
	}
	if !versions {
		t.Fatalf("the earlier version is not named: %+v", res.Review)
	}
	var draft int64
	var body string
	if err := e.app.DB.QueryRow(ctx, `SELECT d.id, d.body::text FROM import_refs r JOIN element_drafts d ON d.id = r.target_id
		WHERE r.run_id = $1 AND r.ref = 'e-1' AND r.kind = 'draft'`, run.ID).Scan(&draft, &body); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(body, importfile.RefPrefix) || !strings.Contains(body, "/api/v1/files/"+pic2) || strings.Contains(body, pic1) ||
		!strings.Contains(body, "/api/v1/files/"+doc+"/download") || !strings.Contains(body, "::file{file="+note+" name=note.txt}") {
		t.Fatalf("the draft: %s", body)
	}
	var media int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM media_versions WHERE hash = ANY($1)`, []string{pic2, doc, note}).Scan(&media); err != nil || media != 0 {
		t.Fatalf("files of a draft went into the media library: %d %v", media, err)
	}
	// who may see the draft sees its files; a reader of the category does not
	var reader, cat struct {
		ID int64 `json:"id"`
	}
	if err := e.app.DB.QueryRow(ctx, `SELECT target_id FROM import_refs WHERE run_id = $1 AND ref = 'c-1'`, run.ID).Scan(&cat.ID); err != nil {
		t.Fatal(err)
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "rita", "password": "Rita-Passw0rd!x", "display_name": "Rita"}, &reader, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", cat.ID), map[string]any{"subject_type": "user", "subject_id": reader.ID, "permissions": 1}, nil, 201)
	rita := e.client()
	rita.login("rita", "Rita-Passw0rd!x")
	for _, p := range []string{"/api/v1/files/" + pic2, "/api/v1/files/" + doc + "/download", "/api/v1/files/" + note + "/download"} {
		if code, _, _ := admin.fetch(t, p); code != 200 {
			t.Fatalf("admin %s: %d", p, code)
		}
		if code, _, _ := rita.fetch(t, p); code != 404 {
			t.Fatalf("a reader gets a file of a draft %s: %d", p, code)
		}
	}
	// the files are no change that stops undoing: only the rule given to
	// the reader above is named
	var plan struct {
		Changed []struct {
			Kind string `json:"kind"`
		} `json:"changed"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/admin/imports/%d/undo", run.ID), nil, &plan, 200)
	if len(plan.Changed) != 1 || plan.Changed[0].Kind != "rules" {
		t.Fatalf("changes named: %+v", plan.Changed)
	}
}
