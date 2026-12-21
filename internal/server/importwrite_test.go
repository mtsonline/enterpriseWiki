package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/content"
)

// uploadImport uploads an import file and runs its dry run.
func uploadImport(t *testing.T, e *env, c *client, path, sum string) app.ImportRun {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- a file of the test
	if err != nil {
		t.Fatal(err)
	}
	var run app.ImportRun
	c.must("POST", "/api/v1/admin/imports", map[string]any{"name": filepath.Base(path), "bytes": len(data), "sha256": sum}, &run, 201)
	if code, body := c.putPart(run.ID, 0, data); code != 200 {
		t.Fatalf("upload: %d %s", code, body)
	}
	if err := e.app.Workers.RunOnce(context.Background(), app.JobImportCheck); err != nil {
		t.Fatal(err)
	}
	c.must("GET", fmt.Sprintf("/api/v1/admin/imports/%d", run.ID), nil, &run, 200)
	return run
}

// runImport starts a test run or a writing and runs the job.
func runImport(t *testing.T, e *env, c *client, id int64, step string) (app.ImportRun, app.ImportResult) {
	t.Helper()
	c.must("POST", fmt.Sprintf("/api/v1/admin/imports/%d/%s", id, step), nil, nil, 200)
	if err := e.app.Workers.RunOnce(context.Background(), app.JobImportWrite); err != nil {
		t.Fatal(err)
	}
	var run app.ImportRun
	c.must("GET", fmt.Sprintf("/api/v1/admin/imports/%d", id), nil, &run, 200)
	var res app.ImportResult
	if len(run.Result) > 0 {
		if err := json.Unmarshal(run.Result, &res); err != nil {
			t.Fatal(err)
		}
	}
	return run, res
}

// TestImportWrite: the writing of an import file needs where it goes and
// a test run with the same answers. The test run names what would be
// written and writes nothing; the writing creates the space with its page
// and the whole history, keeps the time and the name of the source for a
// person without an account, matches a person with one, sets the start
// page, and written again creates nothing twice. A body the cleaning
// changes is refused by the test run and written once accepted.
func TestImportWrite(t *testing.T) {
	ctx := context.Background()
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	dir := t.TempDir()
	good := filepath.Join(dir, "good.ewikiimport")
	sum := writeImport(t, good, "## Second\n\nmore\n", []byte("notes\n"))
	run := uploadImport(t, e, admin, good, sum)
	if run.State != "checked" {
		t.Fatalf("dry run: %s %s", run.State, run.Report)
	}
	path := fmt.Sprintf("/api/v1/admin/imports/%d", run.ID)

	// without an answer where it goes, and without a test run: refused
	admin.must("POST", path+"/test", nil, nil, 400)
	top := int64(0)
	admin.must("PUT", path+"/answers", map[string]any{"target": top}, &run, 200)
	admin.must("POST", path+"/write", nil, nil, 409)

	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := e.app.DB.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count(`SELECT count(*) FROM categories`)
	elements := count(`SELECT count(*) FROM elements`)

	run, res := runImport(t, e, admin, run.ID, "test")
	if run.State != "tested" || !res.Test || res.Counts["category"] != 1 || res.Counts["element"] != 1 || res.Counts["revision"] != 2 ||
		len(res.Refused) != 0 || res.Later["file"] != 1 || res.Later["comment"] != 1 || len(res.People.Unmatched) != 1 {
		t.Fatalf("test run: %s %s %+v", run.State, run.Error, res)
	}
	if count(`SELECT count(*) FROM categories`) != before || count(`SELECT count(*) FROM elements`) != elements {
		t.Fatal("the test run wrote")
	}
	// a changed answer asks for a new test run
	admin.must("PUT", path+"/answers", map[string]any{"target": top, "drafts": true}, &run, 200)
	if run.State != "checked" {
		t.Fatalf("answers after the test run: %s", run.State)
	}
	admin.must("POST", path+"/write", nil, nil, 409)
	runImport(t, e, admin, run.ID, "test")

	run, res = runImport(t, e, admin, run.ID, "write")
	if run.State != "written" || res.Test || res.Counts["element"] != 1 || res.Counts["revision"] != 2 {
		t.Fatalf("writing: %s %s %+v", run.State, run.Error, res)
	}
	var cat, el int64
	if err := e.app.DB.QueryRow(ctx, `SELECT c.id, e.id FROM categories c JOIN elements e ON e.category_id = c.id
		JOIN import_refs r ON r.target_id = e.id AND r.run_id = $1 AND r.ref = 'e-1' WHERE c.titles->>'en' = 'Space'`, run.ID).Scan(&cat, &el); err != nil {
		t.Fatal(err)
	}
	var revs []struct {
		Rev      int    `json:"rev"`
		Author   string `json:"author"`
		Imported bool   `json:"imported"`
		Created  string `json:"created_at"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/elements/%d/revisions", el), nil, &revs, 200)
	if len(revs) != 2 {
		t.Fatalf("history: %+v", revs)
	}
	for _, r := range revs {
		if r.Author != "Anna" || !r.Imported || !strings.HasPrefix(r.Created, "2025-01-0") {
			t.Fatalf("version of a person without an account: %+v", r)
		}
	}
	// Anna has no account: her versions stand with who imported
	admin.must("GET", fmt.Sprintf("/api/v1/categories/%d", cat), nil, nil, 200)
	if n := count(`SELECT count(*) FROM element_revisions WHERE element_id = $1 AND imported_author = 'Anna' AND import_run = $2 AND imported_at IS NOT NULL`, el, run.ID); n != 2 {
		t.Fatalf("imported versions: %d", n)
	}
	if n := count(`SELECT count(*) FROM placements WHERE level = 'category' AND target = $1 AND block = $2`, fmt.Sprint(cat), fmt.Sprintf("%s%d", content.FeaturedBlockPrefix, el)); n != 1 {
		t.Fatal("the start page was not set")
	}
	// the import sent nothing out
	if n := count(`SELECT count(*) FROM notifications WHERE created_at > now() - interval '1 hour'`); n != 0 {
		t.Fatalf("notifications of an import: %d", n)
	}

	// written again: nothing twice
	runImport(t, e, admin, run.ID, "test")
	run, _ = runImport(t, e, admin, run.ID, "write")
	if run.State != "written" || count(`SELECT count(*) FROM categories WHERE titles->>'en' = 'Space'`) != 1 || count(`SELECT count(*) FROM elements WHERE category_id = $1`, cat) != 1 {
		t.Fatalf("written twice: %s", run.State)
	}
	if n := count(`SELECT count(*) FROM placements WHERE level = 'category' AND target = $1 AND starts_with(block, $2)`, fmt.Sprint(cat), content.FeaturedBlockPrefix); n != 1 {
		t.Fatalf("start page placed %d times", n)
	}

	// a person with an account (matched by the user name) keeps her
	// versions
	const pw = "Passw0rd!Passw0rd"
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "anna", "password": pw, "display_name": "Anna B.", "email": "anna@example.com", "roles": []int64{}}, nil, 201)
	second := uploadImport(t, e, admin, good, sum)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/imports/%d/answers", second.ID), map[string]any{"target": cat}, nil, 200)
	_, res = runImport(t, e, admin, second.ID, "test")
	if res.People.Matched != 1 || len(res.People.Unmatched) != 0 {
		t.Fatalf("matching: %+v", res.People)
	}
	runImport(t, e, admin, second.ID, "write")
	if n := count(`SELECT count(*) FROM element_revisions r JOIN users u ON u.id = r.created_by
		WHERE r.import_run = $1 AND u.username = 'anna' AND r.imported_author IS NULL`, second.ID); n != 2 {
		t.Fatalf("versions of a matched person: %d", n)
	}

	// a body the cleaning changes: refused by the test run, written once
	// accepted
	changed := filepath.Join(dir, "changed.ewikiimport")
	csum := writeImport(t, changed, "second <span onclick=\"x()\">here</span>\n", []byte("notes\n"))
	third := uploadImport(t, e, admin, changed, csum)
	tp := fmt.Sprintf("/api/v1/admin/imports/%d", third.ID)
	admin.must("PUT", tp+"/answers", map[string]any{"target": top}, nil, 200)
	_, res = runImport(t, e, admin, third.ID, "test")
	if len(res.Refused) != 1 || res.Refused[0].Code != "changed" || res.Refused[0].Ref != "e-1" {
		t.Fatalf("refusal: %+v", res.Refused)
	}
	admin.must("PUT", tp+"/answers", map[string]any{"target": top, "accept": map[string]any{"e-1": map[string]any{"change": true}}}, nil, 200)
	_, res = runImport(t, e, admin, third.ID, "test")
	if len(res.Refused) != 0 {
		t.Fatalf("accepted: %+v", res.Refused)
	}
	_, res = runImport(t, e, admin, third.ID, "write")
	if res.Counts["element"] != 1 {
		t.Fatalf("accepted writing: %+v", res)
	}

	// a run being written is not deleted; a node that stopped in it: the
	// next run of the job goes on
	if _, err := e.app.DB.Exec(ctx, `UPDATE import_runs SET state = 'writing' WHERE id = $1`, third.ID); err != nil {
		t.Fatal(err)
	}
	admin.must("DELETE", tp, nil, nil, 409)
	if err := e.app.Workers.RunOnce(ctx, app.JobImportWrite); err != nil {
		t.Fatal(err)
	}
	admin.must("GET", tp, nil, &third, 200)
	if third.State != "written" || count(`SELECT count(*) FROM import_refs WHERE run_id = $1`, third.ID) != 2 {
		t.Fatalf("writing left by a stopped node: %s", third.State)
	}
}
