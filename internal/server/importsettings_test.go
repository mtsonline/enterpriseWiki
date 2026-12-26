package server_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/importfile"
)

// TestImportSettingsAndLanguages (import sections 32 and 36): versions and
// drafts without a language get the language of the target; elements
// whose content is settings (a blog, a form) are written with what the
// file names and the defaults of the type, the blog shows the category of
// the file and the import creates no category of its own for it; settings
// the wiki would change are refused with the reason, settings naming a
// category the run does not have are skipped, settings without a category
// are refused; the test run writes nothing
// and the written run is undone as a whole.
func TestImportSettingsAndLanguages(t *testing.T) {
	ctx := context.Background()
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	path := filepath.Join(t.TempDir(), "settings.ewikiimport")
	w, err := importfile.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	md := func(s string) *importfile.Body { return &importfile.Body{Format: importfile.FormatMarkdown, Source: s} }
	cfg := func(s string) *importfile.Body { return &importfile.Body{Format: importfile.FormatConfig, Source: s} }
	const at = "2025-01-02T03:04:05Z"
	const blogCat = importfile.RefPrefix + "ref/c-2"
	form := `{"fields":[{"id":"name","type":"text","label":"Name","required":true},{"id":"mail","type":"email","label":"E-mail"}],` +
		`"targets":{"store":true,"email":[{"to":"office@example.com","subject":"New entry","body":"{{all}}"}]}}`
	for _, l := range []importfile.Line{
		{Kind: "category", Ref: "c-1", Title: "Settings space"},
		{Kind: "category", Ref: "c-2", Parent: "c-1", Title: "Blog"},
		{Kind: "element", Ref: "e-1", Category: "c-1", Type: "core.html", CreatedAt: at},
		{Kind: "element", Ref: "e-2", Category: "c-1", Type: "core.html", CreatedAt: at, State: "draft"},
		{Kind: "element", Ref: "e-3", Category: "c-1", Type: "content.blog", CreatedAt: at},
		{Kind: "element", Ref: "e-4", Category: "c-1", Type: "content.forms", CreatedAt: at},
		{Kind: "element", Ref: "e-5", Category: "c-1", Type: "content.blog", CreatedAt: at},
		{Kind: "element", Ref: "e-6", Category: "c-1", Type: "content.blog", CreatedAt: at},
		{Kind: "element", Ref: "e-7", Category: "c-2", Type: "core.html", CreatedAt: at},
		{Kind: "element", Ref: "e-8", Category: "c-1", Type: "content.blog", CreatedAt: at},
		{Kind: "revision", Element: "e-1", Number: 1, Title: "History", Body: md("one\n"), At: at},
		{Kind: "revision", Element: "e-1", Number: 2, Title: "History", Body: md("two\n"), At: "2025-01-03T03:04:05Z"},
		{Kind: "revision", Element: "e-1", Number: 3, Title: "History", Body: md("three\n"), At: "2025-01-04T03:04:05Z"},
		{Kind: "revision", Element: "e-2", Number: 1, Title: "Draft", Body: md("not yet\n"), At: at},
		{Kind: "revision", Element: "e-3", Number: 1, Title: "News", Body: cfg(`{"category":"` + blogCat + `","per_page":5}`), At: at},
		{Kind: "revision", Element: "e-4", Number: 1, Title: "Contact", Body: cfg(form), At: at},
		{Kind: "revision", Element: "e-5", Number: 1, Title: "Elsewhere", Body: cfg(`{"category":"` + importfile.RefPrefix + `ref/c-9"}`), At: at},
		{Kind: "revision", Element: "e-6", Number: 1, Title: "Changed", Body: cfg(`{"category":"` + blogCat + `","per_page":500}`), At: at},
		{Kind: "revision", Element: "e-7", Number: 1, Title: "A post", Body: md("posted\n"), At: at},
		{Kind: "revision", Element: "e-8", Number: 1, Title: "No category", Body: cfg(`{"per_page":3}`), At: at},
	} {
		if err := w.Add(&l); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(&importfile.Manifest{Tool: importfile.Tool{Name: "test", Version: "1"},
		Needs: []string{"type:core.html", "type:content.blog", "type:content.forms"}}, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- a file of the test
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(raw)
	run := uploadImport(t, e, admin, path, hex.EncodeToString(h[:]))
	if run.State != "checked" {
		t.Fatalf("dry run: %s %s", run.State, run.Report)
	}
	top := int64(0)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/imports/%d/answers", run.ID), map[string]any{"target": top, "drafts": true}, &run, 200)
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := e.app.DB.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	categories, elements := count(`SELECT count(*) FROM categories`), count(`SELECT count(*) FROM elements`)

	check := func(res app.ImportResult, what string) {
		t.Helper()
		// e-5: the category of its settings is not in the run
		if len(res.Skipped) != 1 || res.Skipped[0].Ref != "e-5" || res.Skipped[0].Code != "parent" {
			t.Fatalf("%s: skipped %+v", what, res.Skipped)
		}
		// e-6: the blog would show 10 posts a page, not 500; the reason is
		// named. e-8: settings without a category (the import creates none)
		if len(res.Refused) != 2 || res.Refused[0].Ref != "e-6" || res.Refused[0].Code != "changed" ||
			!strings.Contains(res.Refused[0].Detail, "changes the content") || res.Refused[1].Ref != "e-8" || res.Refused[1].Code != "invalid" {
			t.Fatalf("%s: refused %+v", what, res.Refused)
		}
		if res.Counts["revision"] != 7 {
			t.Fatalf("%s: counts %+v", what, res.Counts)
		}
	}
	_, res := runImport(t, e, admin, run.ID, "test")
	check(res, "test run")
	if count(`SELECT count(*) FROM categories`) != categories || count(`SELECT count(*) FROM elements`) != elements {
		t.Fatal("the test run wrote")
	}
	run, res = runImport(t, e, admin, run.ID, "write")
	if run.State != "written" {
		t.Fatalf("writing: %s %s", run.State, run.Error)
	}
	check(res, "writing")
	ref := func(r string) int64 {
		t.Helper()
		var id int64
		if err := e.app.DB.QueryRow(ctx, `SELECT target_id FROM import_refs WHERE run_id = $1 AND ref = $2`, run.ID, r).Scan(&id); err != nil {
			t.Fatalf("%s: %v", r, err)
		}
		return id
	}
	space, blogID := ref("c-1"), ref("c-2")
	var lang string
	if err := e.app.DB.QueryRow(ctx, `SELECT lang FROM element_revisions WHERE element_id = $1 AND rev = 1`, ref("e-1")).Scan(&lang); err != nil || lang == "" {
		t.Fatalf("language of the first version: %q %v", lang, err)
	}
	if n := count(`SELECT count(*) FROM element_revisions WHERE element_id = $1 AND lang = $2`, ref("e-1"), lang); n != 3 {
		t.Fatalf("versions without a language: %d", n)
	}
	if n := count(`SELECT count(*) FROM element_drafts WHERE id = $1`, ref("e-2")); n != 1 {
		t.Fatalf("draft without a language: %d", n)
	}
	// the blog shows the category of the file, with the defaults of the type
	var body []byte
	if err := e.app.DB.QueryRow(ctx, `SELECT body FROM element_revisions WHERE element_id = $1`, ref("e-3")).Scan(&body); err != nil {
		t.Fatal(err)
	}
	var blog struct {
		CategoryID int64  `json:"category_id"`
		PerPage    int    `json:"per_page"`
		Layout     string `json:"layout"`
	}
	if err := json.Unmarshal(body, &blog); err != nil || blog.CategoryID != blogID || blog.PerPage != 5 || blog.Layout != "list" {
		t.Fatalf("blog settings: %s %v", body, err)
	}
	// the form with its fields and the e-mail target
	if err := e.app.DB.QueryRow(ctx, `SELECT body FROM element_revisions WHERE element_id = $1`, ref("e-4")).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"office@example.com"`) || !strings.Contains(string(body), `"mail"`) {
		t.Fatalf("form settings: %s", body)
	}
	// no category besides those of the file (the blog created none)
	if n := count(`SELECT count(*) FROM categories WHERE path <@ (SELECT path FROM categories WHERE id = $1)`, space); n != 2 {
		t.Fatalf("categories of the space: %d", n)
	}
	// nobody edited anything: the run is undone as a whole
	var plan app.ImportUndoPlan
	admin.must("GET", fmt.Sprintf("/api/v1/admin/imports/%d/undo", run.ID), nil, &plan, 200)
	if len(plan.Changed) != 0 {
		t.Fatalf("changes after the writing: %+v", plan.Changed)
	}
	admin.must("POST", fmt.Sprintf("/api/v1/admin/imports/%d/undo", run.ID), nil, nil, 200)
}
