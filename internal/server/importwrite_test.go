package server_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/importfile"
	"github.com/mtsonline/enterprisewiki/internal/markdown"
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
		len(res.Refused) != 0 || res.Counts["file"] != 1 || res.Counts["comment"] != 1 || len(res.People.Unmatched) != 1 {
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
	// the file: attached to the page with its version, author and time from the source
	var file struct {
		ID        int64
		Versions  int
		CreatedAt time.Time
	}
	if err := e.app.DB.QueryRow(ctx, `SELECT m.id, (SELECT count(*) FROM media_versions v WHERE v.media_id = m.id), m.created_at FROM media m WHERE m.element_id = $1`, el).
		Scan(&file.ID, &file.Versions, &file.CreatedAt); err != nil || file.Versions != 1 {
		t.Fatalf("imported file: %+v %v", file, err)
	}
	var listed []struct {
		ID int64 `json:"id"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/media?used_by=%d", el), nil, &listed, 200)
	if len(listed) != 1 || listed[0].ID != file.ID {
		t.Fatalf("files of the imported page: %+v", listed)
	}
	// the comment: the name from the source, its time, no notification
	var author string
	var at time.Time
	if err := e.app.DB.QueryRow(ctx, `SELECT author, created_at FROM plugin_comments WHERE element_id = $1`, el).Scan(&author, &at); err != nil || author != "Anna" || at.Year() != 2025 {
		t.Fatalf("imported comment: %q %v %v", author, at, err)
	}
	// the import sent nothing out, only the notice to the person who
	// started the writing that it ended
	if n := count(`SELECT count(*) FROM notifications WHERE created_at > now() - interval '1 hour' AND kind <> 'import_done'`); n != 0 {
		t.Fatalf("notifications of an import: %d", n)
	}
	if n := count(`SELECT count(*) FROM notifications WHERE kind = 'import_done'`); n != 1 {
		t.Fatalf("notices that the writing ended: %d", n)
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
	// the page and the comment that repeats its text
	if len(res.Refused) != 2 || res.Refused[0].Code != "changed" || res.Refused[0].Ref != "e-1" || res.Refused[1].Code != "changed" || res.Refused[1].Ref != "k-1" {
		t.Fatalf("refusal: %+v", res.Refused)
	}
	admin.must("PUT", tp+"/answers", map[string]any{"target": top, "accept": map[string]any{"e-1": map[string]any{"change": true}, "k-1": map[string]any{"change": true}}}, nil, 200)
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
	if third.State != "written" || count(`SELECT count(*) FROM import_refs WHERE run_id = $1`, third.ID) != 6 { // space, page, file, comment, the links of the page and of the comment
		t.Fatalf("writing left by a stopped node: %s", third.State)
	}
}

// TestImportRights: with the answer "permissions: source" a space gets
// exactly the rules of the source (the test run checks them first), a page
// restricted for viewing only its viewers, a page restricted for editing
// keeps its readers and edits only who the source named; a person without
// an account gets nothing. With the default answer the rules of the target
// apply and the lines are named as left out.
func TestImportRights(t *testing.T) {
	ctx := context.Background()
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	const pw = "Passw0rd!Passw0rd"
	var anna struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "anna", "password": pw, "display_name": "Anna", "email": "anna@example.com"}, &anna, 201)
	// a group of the site with the name of a group of the file: used, not changed
	var readers struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/groups", map[string]any{"name": "Readers"}, &readers, 201)

	path := filepath.Join(t.TempDir(), "rights.ewikiimport")
	w, err := importfile.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	body := &importfile.Body{Format: importfile.FormatMarkdown, Source: "text\n"}
	for _, l := range []importfile.Line{
		{Kind: "user", Ref: "u-1", Username: "anna", DisplayName: "Anna"},
		{Kind: "user", Ref: "u-2", Username: "bob", DisplayName: "Bob"},
		{Kind: "group", Ref: "g-1", Name: "Editors", Members: []string{"u-1", "u-2"}},
		{Kind: "group", Ref: "g-2", Name: "Readers"},
		{Kind: "category", Ref: "c-1", Title: "Rights space"},
		{Kind: "element", Ref: "e-1", Category: "c-1", Type: "core.html", CreatedBy: "u-1", CreatedAt: "2025-01-02T03:04:05Z"},
		{Kind: "element", Ref: "e-2", Category: "c-1", Type: "core.html", CreatedBy: "u-1", CreatedAt: "2025-01-02T03:04:05Z"},
		{Kind: "revision", Element: "e-1", Number: 1, Lang: "en", Title: "Secret", Body: body, Author: "u-1", At: "2025-01-02T03:04:05Z"},
		{Kind: "revision", Element: "e-2", Number: 1, Lang: "en", Title: "Locked", Body: body, Author: "u-1", At: "2025-01-02T03:04:05Z"},
		{Kind: "permission", Category: "c-1", Subject: "u-1", Rights: []string{"edit", "view", "core.comments.write"}},
		{Kind: "permission", Category: "c-1", Subject: "authenticated", Rights: []string{"view", "core.comments.read"}},
		{Kind: "permission", Category: "c-1", Subject: "u-2", Rights: []string{"view"}},
		{Kind: "permission", Category: "c-1", Subject: "g-1", Rights: []string{"edit", "view"}},
		{Kind: "permission", Category: "c-1", Subject: "g-2", Rights: []string{"view"}},
		{Kind: "permission", Element: "e-1", Subject: "u-1", Rights: []string{"view"}, Restrict: true},
		{Kind: "permission", Element: "e-2", Subject: "u-1", Rights: []string{"edit"}, Restrict: true},
	} {
		if err := w.Add(&l); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(&importfile.Manifest{Tool: importfile.Tool{Name: "test", Version: "1"}, Needs: []string{"type:core.html", "right:view", "right:edit", "right:core.comments.read", "right:core.comments.write"},
		Questions: []string{"permissions"}}, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- a file of the test
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(raw)
	sum := hex.EncodeToString(h[:])
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := e.app.DB.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// the default: the rules of the target, the lines named as left out
	run := uploadImport(t, e, admin, path, sum)
	if run.State != "checked" {
		t.Fatalf("dry run: %s %s", run.State, run.Report)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/imports/%d/answers", run.ID), map[string]any{"target": 0}, nil, 200)
	tested, res := runImport(t, e, admin, run.ID, "test")
	if tested.State != "tested" {
		t.Fatalf("test run: %s %s", tested.State, tested.Error)
	}
	left := 0
	for _, it := range res.Skipped {
		if it.Code == "answer_permissions" {
			left++
		}
	}
	if left != 7 || res.Counts["rules"] != 0 || res.Counts["group"] != 1 || res.Counts["group_existing"] != 1 {
		t.Fatalf("rights of the target: %d left out, %+v", left, res)
	}
	runImport(t, e, admin, run.ID, "write")
	// the new group of the site, with the member who has an account
	var editors int64
	if err := e.app.DB.QueryRow(ctx, `SELECT id FROM groups WHERE name = 'Editors' AND category_id IS NULL`).Scan(&editors); err != nil {
		t.Fatalf("group created: %v", err)
	}
	if n := count(`SELECT count(*) FROM user_groups WHERE group_id = $1`, editors); n != 1 || count(`SELECT count(*) FROM user_groups WHERE group_id = $1 AND user_id = $2`, editors, anna.ID) != 1 {
		t.Fatalf("members of the new group: %d", n)
	}
	if n := count(`SELECT count(*) FROM user_groups WHERE group_id = $1`, readers.ID); n != 0 {
		t.Fatal("an existing group was changed")
	}
	if n := count(`SELECT count(*) FROM acl_rules r JOIN import_refs i ON i.target_id = r.category_id AND i.kind = 'category' WHERE i.run_id = $1
		AND (r.subject_type = 'authenticated' OR r.subject_id = $2)`, run.ID, anna.ID); n != 0 {
		t.Fatalf("rules of the source with the default answer: %d", n)
	}

	// the rights of the source
	run = uploadImport(t, e, admin, path, sum)
	p := fmt.Sprintf("/api/v1/admin/imports/%d", run.ID)
	admin.must("PUT", p+"/answers", map[string]any{"target": 0, "permissions": "source"}, nil, 200)
	_, res = runImport(t, e, admin, run.ID, "test")
	if res.Counts["rules"] != 3 || len(res.Refused) != 0 {
		t.Fatalf("test run of the rights: %+v", res)
	}
	subjectLeft := false
	for _, it := range res.Skipped {
		subjectLeft = subjectLeft || it.Code == "subject" && it.Title == "u-2"
	}
	if !subjectLeft {
		t.Fatalf("a person without an account is named: %+v", res.Skipped)
	}
	if n := count(`SELECT count(*) FROM acl_rules WHERE created_at > now() - interval '1 minute' AND subject_type = 'authenticated'`); n != 0 {
		t.Fatal("the test run wrote rules")
	}
	run, res = runImport(t, e, admin, run.ID, "write")
	if run.State != "written" || res.Counts["rules"] != 3 {
		t.Fatalf("writing the rights: %s %s %+v", run.State, run.Error, res)
	}
	ref := func(r string) int64 {
		t.Helper()
		var id int64
		if err := e.app.DB.QueryRow(ctx, `SELECT target_id FROM import_refs WHERE run_id = $1 AND ref = $2`, run.ID, r).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	cat, secret, locked := ref("c-1"), ref("e-1"), ref("e-2")
	rule := func(table, col string, id int64, typ string, uid *int64) int {
		t.Helper()
		var perms int
		q := `SELECT permissions FROM ` + table + ` WHERE ` + col + ` = $1 AND subject_type = $2 AND subject_id IS NOT DISTINCT FROM $3`
		if err := e.app.DB.QueryRow(ctx, q, id, typ, uid).Scan(&perms); err != nil {
			return -1
		}
		return perms
	}
	const view, edit = 1, 2
	// on the top level the importing person also keeps the rule of the creator
	if n := count(`SELECT count(*) FROM acl_rules WHERE category_id = $1 AND created_by IS NOT NULL`, cat); n != 4 ||
		rule("acl_rules", "category_id", cat, "group", &editors) != view|edit || rule("acl_rules", "category_id", cat, "group", &readers.ID) != view ||
		rule("acl_rules", "category_id", cat, "user", &anna.ID) != view|edit || rule("acl_rules", "category_id", cat, "authenticated", nil) != view {
		t.Fatalf("rules of the space: %d", n)
	}
	// named permissions of the source come with the rules (they were left
	// out before: readers of an imported space saw no comments)
	actions := func(table, col string, id int64, typ string, uid *int64) []string {
		t.Helper()
		var a []string
		q := `SELECT actions FROM ` + table + ` WHERE ` + col + ` = $1 AND subject_type = $2 AND subject_id IS NOT DISTINCT FROM $3`
		if err := e.app.DB.QueryRow(ctx, q, id, typ, uid).Scan(&a); err != nil {
			t.Fatal(err)
		}
		slices.Sort(a)
		return a
	}
	if a := actions("acl_rules", "category_id", cat, "authenticated", nil); !slices.Equal(a, []string{"core.comments.read"}) {
		t.Fatalf("named permissions of everybody signed in: %v", a)
	}
	if a := actions("acl_rules", "category_id", cat, "user", &anna.ID); !slices.Equal(a, []string{"core.comments.write"}) {
		t.Fatalf("named permissions of Anna: %v", a)
	}
	// on the restricted page Anna keeps what she had on the space, her own
	// and that of everybody signed in
	if a := actions("element_rules", "element_id", secret, "user", &anna.ID); !slices.Equal(a, []string{"core.comments.read", "core.comments.write"}) {
		t.Fatalf("named permissions on the restricted page: %v", a)
	}
	if a := actions("element_rules", "element_id", locked, "authenticated", nil); !slices.Equal(a, []string{"core.comments.read"}) {
		t.Fatalf("named permissions on the page restricted for editing: %v", a)
	}
	// restricted for viewing: only Anna, with editing from her rule on the space
	if n := count(`SELECT count(*) FROM element_rules WHERE element_id = $1`, secret); n != 1 || rule("element_rules", "element_id", secret, "user", &anna.ID) != view|edit {
		t.Fatalf("rules of the restricted page: %d", n)
	}
	// restricted for editing: everybody signed in still reads, Anna edits
	if rule("element_rules", "element_id", locked, "authenticated", nil) != view || rule("element_rules", "element_id", locked, "user", &anna.ID) != view|edit {
		t.Fatal("rules of the page restricted for editing")
	}
	// written again: nothing twice
	runImport(t, e, admin, run.ID, "test")
	if again, _ := runImport(t, e, admin, run.ID, "write"); again.State != "written" {
		t.Fatalf("written again: %s %s", again.State, again.Error)
	}
	if n := count(`SELECT count(*) FROM acl_rules WHERE category_id = $1 AND created_by IS NOT NULL`, cat); n != 4 {
		t.Fatalf("rules written twice: %d", n)
	}
	admin.must("PUT", p+"/answers", map[string]any{"target": 0, "permissions": "everything"}, nil, 400)

	// into a category: a new group is a group of that category, valid below it
	admin.must("DELETE", fmt.Sprintf("/api/v1/admin/groups/%d", editors), nil, nil, 204)
	third := uploadImport(t, e, admin, path, sum)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/imports/%d/answers", third.ID), map[string]any{"target": cat}, nil, 200)
	runImport(t, e, admin, third.ID, "test")
	if done, _ := runImport(t, e, admin, third.ID, "write"); done.State != "written" {
		t.Fatalf("import into a category: %s %s", done.State, done.Error)
	}
	if n := count(`SELECT count(*) FROM groups g JOIN user_groups ug ON ug.group_id = g.id WHERE g.name = 'Editors' AND g.category_id = $1
		AND g.scope = 'subtree' AND ug.user_id = $2`, cat, anna.ID); n != 1 {
		t.Fatalf("group of the category: %d", n)
	}
}

// TestImportFilesComments: a file with two versions is attached to its
// page and counts for the person it belongs to in the source; comments keep
// their thread; a comment on a piece of text gets its text as a quote, a
// closed one is taken only with the answer to take them, then marked.
func TestImportFilesComments(t *testing.T) {
	ctx := context.Background()
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var anna struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "anna", "password": "Passw0rd!Passw0rd", "display_name": "Anna", "email": "anna@example.com"}, &anna, 201)

	path := filepath.Join(t.TempDir(), "files.ewikiimport")
	w, err := importfile.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	put := func(s string) (string, int64) {
		sum, size, err := w.AddFile(strings.NewReader(s))
		if err != nil {
			t.Fatal(err)
		}
		return sum, size
	}
	s1, n1 := put("first version\n")
	s2, n2 := put("second version\n")
	md := func(s string) *importfile.Body { return &importfile.Body{Format: importfile.FormatMarkdown, Source: s} }
	for _, l := range []importfile.Line{
		{Kind: "user", Ref: "u-1", Username: "anna", DisplayName: "Anna"},
		{Kind: "category", Ref: "c-1", Title: "Files space"},
		{Kind: "element", Ref: "e-1", Category: "c-1", Type: "core.html", CreatedBy: "u-1", CreatedAt: "2025-01-02T03:04:05Z"},
		{Kind: "revision", Element: "e-1", Number: 1, Lang: "en", Title: "Notes", Body: md("Some text.\n"), Author: "u-1", At: "2025-01-02T03:04:05Z"},
		{Kind: "file", Ref: "f-1", Element: "e-1", Name: "notes.txt", MediaType: "text/plain", Versions: []importfile.FileVersion{
			{Number: 1, SHA256: s1, Bytes: n1, Author: "u-1", At: "2025-01-03T00:00:00Z"},
			{Number: 2, SHA256: s2, Bytes: n2, Author: "u-1", At: "2025-01-04T00:00:00Z", Comment: "updated"}}},
		{Kind: "comment", Ref: "k-1", Element: "e-1", Author: "u-1", At: "2025-01-05T00:00:00Z", Body: md("A question\n")},
		{Kind: "comment", Ref: "k-2", Element: "e-1", Parent: "k-1", AuthorName: "Visitor", At: "2025-01-06T00:00:00Z", Body: md("An answer\n")},
		{Kind: "comment", Ref: "k-3", Element: "e-1", Author: "u-1", At: "2025-01-07T00:00:00Z", Body: md("Check this\n"), Anchor: "a-1", Quote: "Some text."},
		{Kind: "comment", Ref: "k-4", Element: "e-1", Author: "u-1", At: "2025-01-08T00:00:00Z", Body: md("Done\n"), Anchor: "a-2", Quote: "Some text.", Resolved: true},
	} {
		if err := w.Add(&l); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(&importfile.Manifest{Tool: importfile.Tool{Name: "test", Version: "1"}, Needs: []string{"type:core.html"}, Questions: []string{"inline_comments"}}, []byte(`{}`)); err != nil {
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
	p := fmt.Sprintf("/api/v1/admin/imports/%d", run.ID)
	admin.must("PUT", p+"/answers", map[string]any{"target": 0}, nil, 200)
	_, res := runImport(t, e, admin, run.ID, "test")
	if res.Counts["file"] != 1 || res.Counts["file_version"] != 2 || res.Counts["comment"] != 3 || len(res.Refused) != 0 {
		t.Fatalf("test run: %+v", res)
	}
	// closed comments on a piece of text too
	admin.must("PUT", p+"/answers", map[string]any{"target": 0, "inline_resolved": true}, nil, 200)
	runImport(t, e, admin, run.ID, "test")
	run, res = runImport(t, e, admin, run.ID, "write")
	if run.State != "written" || res.Counts["comment"] != 4 {
		t.Fatalf("writing: %s %s %+v", run.State, run.Error, res)
	}
	var page int64
	if err := e.app.DB.QueryRow(ctx, `SELECT target_id FROM import_refs WHERE run_id = $1 AND ref = 'e-1'`, run.ID).Scan(&page); err != nil {
		t.Fatal(err)
	}
	// the file: two versions, attached, counting for Anna
	var versions int
	var note string
	var owner *int64
	if err := e.app.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM media_versions v WHERE v.media_id = m.id),
		(SELECT note FROM media_versions v WHERE v.media_id = m.id AND v.version = 2),
		(SELECT f.created_by FROM media_versions v JOIN files f ON f.hash = v.hash WHERE v.media_id = m.id AND v.version = 2)
		FROM media m WHERE m.element_id = $1`, page).Scan(&versions, &note, &owner); err != nil {
		t.Fatal(err)
	}
	if versions != 2 || note != "updated" || owner == nil || *owner != anna.ID {
		t.Fatalf("file: %d versions, note %q, counts for %v", versions, note, owner)
	}
	// the thread, the quote, the closed one marked
	rows, err := e.app.DB.Query(ctx, `SELECT author, body, parent_id IS NOT NULL FROM plugin_comments WHERE element_id = $1 ORDER BY created_at`, page)
	if err != nil {
		t.Fatal(err)
	}
	type c struct {
		author, body string
		reply        bool
	}
	var got []c
	for rows.Next() {
		var x c
		if err := rows.Scan(&x.author, &x.body, &x.reply); err != nil {
			t.Fatal(err)
		}
		got = append(got, x)
	}
	rows.Close()
	if len(got) != 4 || got[0].author != "Anna" || got[1].author != "Visitor" || !got[1].reply ||
		!strings.HasPrefix(got[2].body, "> Some text.") || !strings.Contains(got[3].body, "*Resolved in the source.*") && !strings.Contains(got[3].body, "*In der Quelle erledigt.*") {
		t.Fatalf("comments: %+v", got)
	}
	var notified int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE created_at > now() - interval '1 hour' AND kind <> 'import_done'`).Scan(&notified); err != nil || notified != 0 {
		t.Fatalf("notifications of the import: %d %v", notified, err)
	}
}

// TestImportMarks: watches, favorites and likes of the people with an
// account, as those people (only what they may see), without
// notifications; the rest counted with its reason.
func TestImportMarks(t *testing.T) {
	ctx := context.Background()
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	ids := map[string]int64{}
	for _, n := range []string{"anna", "carl"} {
		var u struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": "Passw0rd!Passw0rd", "display_name": n, "email": n + "@example.com"}, &u, 201)
		ids[n] = u.ID
	}
	// the import goes into a category only Anna reads (Carl sees nothing of it)
	var target cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Imports"}}, &target, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", target.ID), map[string]any{"subject_type": "user", "subject_id": ids["anna"], "preset": "reader"}, nil, 201)

	path := filepath.Join(t.TempDir(), "marks.ewikiimport")
	w, err := importfile.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	md := func(s string) *importfile.Body { return &importfile.Body{Format: importfile.FormatMarkdown, Source: s} }
	for _, l := range []importfile.Line{
		{Kind: "user", Ref: "u-1", Username: "anna", DisplayName: "Anna"},
		{Kind: "user", Ref: "u-2", Username: "bob", DisplayName: "Bob"},
		{Kind: "user", Ref: "u-3", Username: "carl", DisplayName: "Carl"},
		{Kind: "category", Ref: "c-1", Title: "Marks space"},
		{Kind: "element", Ref: "e-1", Category: "c-1", Type: "core.html", CreatedBy: "u-2", CreatedAt: "2025-01-02T03:04:05Z"},
		{Kind: "revision", Element: "e-1", Number: 1, Lang: "en", Title: "Open", Body: md("text\n"), Author: "u-2", At: "2025-01-02T03:04:05Z"},
		{Kind: "comment", Ref: "k-1", Element: "e-1", Author: "u-2", At: "2025-01-05T00:00:00Z", Body: md("A question\n")},
		{Kind: "watch", Author: "u-1", Element: "e-1", At: "2025-02-01T00:00:00Z"},
		{Kind: "watch", Author: "u-1", Category: "c-1", At: "2025-02-01T00:00:00Z"},
		{Kind: "watch", Author: "u-2", Element: "e-1", At: "2025-02-01T00:00:00Z"},
		{Kind: "favorite", Author: "u-1", Element: "e-1", At: "2025-02-02T00:00:00Z"},
		{Kind: "favorite", Author: "u-1", Category: "c-1", At: "2025-02-02T00:00:00Z"},
		{Kind: "like", Author: "u-1", Element: "e-1", At: "2025-02-03T00:00:00Z"},
		{Kind: "like", Author: "u-1", OnComment: "k-1", At: "2025-02-03T00:00:00Z"},
		{Kind: "like", Author: "u-3", Element: "e-1", At: "2025-02-03T00:00:00Z"},
	} {
		if err := w.Add(&l); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(&importfile.Manifest{Tool: importfile.Tool{Name: "test", Version: "1"}, Needs: []string{"type:core.html"}}, []byte(`{}`)); err != nil {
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
	p := fmt.Sprintf("/api/v1/admin/imports/%d", run.ID)
	// left out by the answer: all of them counted
	admin.must("PUT", p+"/answers", map[string]any{"target": target.ID, "skip_marks": true}, nil, 200)
	_, res := runImport(t, e, admin, run.ID, "test")
	if res.Left["watch.answer"] != 3 || res.Left["favorite.answer"] != 2 || res.Left["like.answer"] != 3 || res.Counts["watch"] != 0 {
		t.Fatalf("test run without marks: %+v", res)
	}
	admin.must("PUT", p+"/answers", map[string]any{"target": target.ID}, nil, 200)
	_, res = runImport(t, e, admin, run.ID, "test")
	if res.Counts["watch"] != 2 || res.Counts["favorite"] != 2 || res.Counts["like"] != 3 || res.Left["watch.no_account"] != 1 {
		t.Fatalf("test run: %+v", res)
	}
	run, res = runImport(t, e, admin, run.ID, "write")
	if run.State != "written" || res.Counts["watch"] != 2 || res.Counts["favorite"] != 2 || res.Counts["like"] != 2 ||
		res.Left["watch.no_account"] != 1 || res.Left["like.no_view"] != 1 {
		t.Fatalf("writing: %s %s %+v", run.State, run.Error, res)
	}
	ref := func(r string) int64 {
		var id int64
		if err := e.app.DB.QueryRow(ctx, `SELECT target_id FROM import_refs WHERE run_id = $1 AND ref = $2`, run.ID, r).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := e.app.DB.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(`SELECT count(*) FROM watches WHERE user_id = $1 AND ((target_type = 'element' AND target_id = $2) OR (target_type = 'category' AND target_id = $3))
		AND created_at = '2025-02-01T00:00:00Z'`, ids["anna"], ref("e-1"), ref("c-1")); n != 2 {
		t.Fatalf("watches of Anna: %d", n)
	}
	if n := count(`SELECT count(*) FROM plugin_favorites WHERE user_id = $1`, ids["anna"]); n != 2 {
		t.Fatalf("favorites of Anna: %d", n)
	}
	if n := count(`SELECT count(*) FROM plugin_reactions WHERE user_id = $1 AND emoji = '👍' AND
		((target_type = 'element' AND target_id = $2) OR (target_type = 'comment' AND target_id = $3))`, ids["anna"], ref("e-1"), ref("k-1")); n != 2 {
		t.Fatalf("likes of Anna: %d", n)
	}
	// Carl may not see the page: no like of his
	if n := count(`SELECT count(*) FROM plugin_reactions WHERE user_id = $1`, ids["carl"]); n != 0 {
		t.Fatalf("like of Carl on a page he may not see: %d", n)
	}
	if n := count(`SELECT count(*) FROM notifications WHERE created_at > now() - interval '1 hour' AND kind <> 'import_done'`); n != 0 {
		t.Fatalf("notifications of the import: %d", n)
	}
	// written again (as when it goes on): nothing twice
	_, res = runImport(t, e, admin, run.ID, "write")
	if n := count(`SELECT count(*) FROM plugin_favorites WHERE user_id = $1`, ids["anna"]); n != 2 || res.Counts["favorite"] != 2 {
		t.Fatalf("favorites after writing again: %d %+v", n, res)
	}
}

// TestImportLinks: after all lines the addresses of the import file become
// those of the wiki in every version the run wrote: links to pages and
// categories, files, people (a mention with an account, the name without),
// the parameters of blocks and their sources part by part. What was not
// imported keeps its address and is named for review; a list left without
// anything to show becomes a placeholder.
func TestImportLinks(t *testing.T) {
	ctx := context.Background()
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var anna struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "anna", "password": "Passw0rd!Passw0rd", "display_name": "Anna", "email": "anna@example.com"}, &anna, 201)
	path := filepath.Join(t.TempDir(), "links.ewikiimport")
	w, err := importfile.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	sum, size, err := w.AddFile(strings.NewReader("a file\n"))
	if err != nil {
		t.Fatal(err)
	}
	md := func(s string) *importfile.Body { return &importfile.Body{Format: importfile.FormatMarkdown, Source: s} }
	const r = importfile.RefPrefix
	first := "See [the other](" + r + "ref/e-2#part), [the space](" + r + "ref/c-1), [a file](" + r + "file/f-1), " +
		"[@Anna](" + r + "user/u-1), [@Bob](" + r + "user/u-2) and [gone](" + r + "ref/e-9). `" + r + "ref/e-2`\n"
	second := "::pageproperties{page=" + r + "ref/e-1}\n\n" +
		"::properties{source=\"category:" + r + "ref/c-1+sub; -elements:" + r + "ref/e-9\" conditions=\"created_by has " + r + "user/u-1," + r + "user/u-2\"}\n\n" +
		"::properties{source=\"category:" + r + "ref/c-9+sub\" _import_query=\"{&quot;complete&quot;:false}\"}\n"
	for _, l := range []importfile.Line{
		{Kind: "user", Ref: "u-1", Username: "anna", DisplayName: "Anna"},
		{Kind: "user", Ref: "u-2", Username: "bob", DisplayName: "Bob"},
		{Kind: "category", Ref: "c-1", Title: "Links space"},
		{Kind: "element", Ref: "e-1", Category: "c-1", Type: "core.html", CreatedBy: "u-1", CreatedAt: "2025-01-02T03:04:05Z"},
		{Kind: "element", Ref: "e-2", Category: "c-1", Type: "core.html", CreatedBy: "u-1", CreatedAt: "2025-01-02T03:04:05Z"},
		{Kind: "revision", Element: "e-1", Number: 1, Lang: "en", Title: "First", Body: md("Old [link](" + r + "ref/e-2).\n"), Author: "u-1", At: "2025-01-02T03:04:05Z"},
		{Kind: "revision", Element: "e-1", Number: 2, Lang: "en", Title: "First", Body: md(first), Author: "u-1", At: "2025-01-03T03:04:05Z"},
		{Kind: "revision", Element: "e-2", Number: 1, Lang: "en", Title: "Second", Body: md(second), Author: "u-1", At: "2025-01-02T03:04:05Z"},
		{Kind: "file", Ref: "f-1", Element: "e-1", Name: "a.txt", MediaType: "text/plain", Versions: []importfile.FileVersion{
			{Number: 1, SHA256: sum, Bytes: size, Author: "u-1", At: "2025-01-03T00:00:00Z"}}},
		{Kind: "comment", Ref: "k-1", Element: "e-2", Author: "u-1", At: "2025-01-05T00:00:00Z", Body: md("See [first](" + r + "ref/e-1) and [@Anna](" + r + "user/u-1)\n")},
	} {
		if err := w.Add(&l); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(&importfile.Manifest{Tool: importfile.Tool{Name: "test", Version: "1"}, Needs: []string{"type:core.html"}}, []byte(`{}`)); err != nil {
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
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/imports/%d/answers", run.ID), map[string]any{"target": 0}, nil, 200)
	runImport(t, e, admin, run.ID, "test")
	run, res := runImport(t, e, admin, run.ID, "write")
	if run.State != "written" {
		t.Fatalf("writing: %s %s %+v", run.State, run.Error, res)
	}
	ref := func(r string) int64 {
		var id int64
		if err := e.app.DB.QueryRow(ctx, `SELECT target_id FROM import_refs WHERE run_id = $1 AND ref = $2`, run.ID, r).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	body := func(id int64, rev int) string {
		var s string
		if err := e.app.DB.QueryRow(ctx, `SELECT body->>'source' FROM element_revisions WHERE element_id = $1 AND rev = $2`, id, rev).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	e1, e2, c1, f1 := ref("e-1"), ref("e-2"), ref("c-1"), ref("f-1")
	want := fmt.Sprintf("See [the other](/e/%d#part), [the space](/c/%d), [a file](/api/v1/media/%d/view), @anna, Bob and [gone](%sref/e-9). `%sref/e-2`\n", e2, c1, f1, r, r)
	if got := body(e1, 2); got != want {
		t.Fatalf("links:\n got %q\nwant %q", got, want)
	}
	if got := body(e1, 1); got != fmt.Sprintf("Old [link](/e/%d).\n", e2) {
		t.Fatalf("older version: %q", got)
	}
	got := body(e2, 1)
	if !strings.Contains(got, fmt.Sprintf("::pageproperties{page=%d}", e1)) ||
		!strings.Contains(got, fmt.Sprintf(`conditions="created_by has %d" source=category:%d+sub`, anna.ID, c1)) ||
		!strings.Contains(got, `::import-missing{_import_query=`) || !strings.Contains(got, "source=properties") ||
		!strings.Contains(got, `_import_sources=category:`+r+`ref/c-9+sub`) {
		t.Fatalf("blocks:\n%s", got)
	}
	codes := map[string]int{}
	for _, it := range res.Review {
		codes[it.Code]++
	}
	if codes["link_missing"] < 2 || codes["query_incomplete"] != 1 || codes["placeholder"] != 1 || res.Counts["link"] < 7 {
		t.Fatalf("result: %+v", res)
	}
	var comment string
	if err := e.app.DB.QueryRow(ctx, `SELECT body FROM plugin_comments WHERE id = $1`, ref("k-1")).Scan(&comment); err != nil ||
		comment != fmt.Sprintf("See [first](/e/%d) and @anna", e1) {
		t.Fatalf("comment: %q %v", comment, err)
	}
	// the use of the file is known again
	var used int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM media_usage WHERE media_id = $1 AND element_id = $2`, f1, e1).Scan(&used); err != nil || used != 1 {
		t.Fatalf("use of the file: %d %v", used, err)
	}
	// no address of a page that was imported is left
	var text string
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*)::text FROM element_revisions WHERE body::text LIKE '%' || $1 || 'ref/e-2)%'`, r).Scan(&text); err != nil || text != "0" {
		t.Fatalf("an address left: %s %v", text, err)
	}
	// written again: nothing twice, nothing changed
	_, again := runImport(t, e, admin, run.ID, "write")
	if body(e1, 2) != want || again.Counts["link"] != 0 {
		t.Fatalf("written again: %+v", again)
	}
}

// TestImportProperties: the properties of the file become properties of
// the elements with the keys of the file and a type found from the value
// (person, date, element, else formatted text; one type per key in a
// category); fields the source did not show stay for the editors, unless
// the answer shows them; a box of page properties shows its keys.
func TestImportProperties(t *testing.T) {
	ctx := context.Background()
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	var anna struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "anna", "password": "Passw0rd!Passw0rd", "display_name": "Anna", "email": "anna@example.com"}, &anna, 201)
	path := filepath.Join(t.TempDir(), "props.ewikiimport")
	w, err := importfile.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	const r = importfile.RefPrefix
	box := func(imp string) string {
		return "::pageproperties" + markdown.FormatAttrs(map[string]string{"_import": imp, "show": "all"}) + "\n\n"
	}
	md := func(s string) *importfile.Body { return &importfile.Body{Format: importfile.FormatMarkdown, Source: s} }
	for _, l := range []importfile.Line{
		{Kind: "user", Ref: "u-1", Username: "anna", DisplayName: "Anna"},
		{Kind: "category", Ref: "c-1", Title: "Props space"},
		{Kind: "element", Ref: "e-1", Category: "c-1", Type: "core.html", CreatedBy: "u-1", CreatedAt: "2025-01-02T03:04:05Z", Properties: []importfile.Property{
			{Name: "Owner", Key: "owner", Value: `<p><a href="` + r + `user/u-1">@Anna</a></p>`},
			{Name: "Due", Key: "due", Value: `<p><time datetime="2026-03-01">1 March 2026</time></p>`},
			{Name: "Notes", Key: "notes", Value: `<p>See <strong>the plan</strong> on <a href="` + r + `ref/e-2">two</a></p>`},
			{Name: "Related", Key: "related", Value: `<a href="` + r + `ref/e-2">two</a>`},
			{Name: "Secret", Key: "secret", Value: `<p>internal note</p>`, Hidden: true},
			{Name: "Shown field", Key: "shown_field", Value: `<p>public</p>`, Hidden: true},
			{Name: "State", Key: "state", Value: `<p><span data-macro="status" data-params='{"color":"green"}'>DONE</span></p>`},
		}},
		{Kind: "element", Ref: "e-2", Category: "c-1", Type: "core.html", CreatedBy: "u-1", CreatedAt: "2025-01-02T03:04:05Z", Properties: []importfile.Property{
			{Name: "Owner", Key: "owner", Value: `<p>Bob, by phone</p>`},
			{Name: "State", Key: "state", Value: `<p><span data-macro="status" data-params='{"color":"magenta"}'>IN PROGRESS</span></p>`},
			{Name: "Old state", Key: "old_state", Value: `<p><span data-macro="status" data-params='{"color":"red"}'>STOPPED</span></p>`, Hidden: true},
		}},
		{Kind: "revision", Element: "e-1", Number: 1, Lang: "en", Title: "One", Author: "u-1", At: "2025-01-02T03:04:05Z",
			Body: md(box(`{"keys":["owner","due"]}`) + "text\n\n" + box(`{"keys":["notes"]}`))},
		{Kind: "revision", Element: "e-2", Number: 1, Lang: "en", Title: "Two", Body: md("text\n"), Author: "u-1", At: "2025-01-02T03:04:05Z"},
	} {
		if err := w.Add(&l); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(&importfile.Manifest{Tool: importfile.Tool{Name: "test", Version: "1"}, Needs: []string{"type:core.html"}}, []byte(`{}`)); err != nil {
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
	p := fmt.Sprintf("/api/v1/admin/imports/%d", run.ID)
	admin.must("PUT", p+"/answers", map[string]any{"target": 0, "show_fields": []string{"Shown field"}}, nil, 200)
	_, res := runImport(t, e, admin, run.ID, "test")
	want := map[string]string{"owner": "richtext", "due": "date", "notes": "richtext", "related": "element", "secret": "richtext", "shown_field": "richtext", "state": "status", "old_state": "richtext"}
	for k, v := range want {
		if res.PropertyTypes[k] != v {
			t.Fatalf("test run, type of %s: %+v", k, res.PropertyTypes)
		}
	}
	if res.HiddenFields["Secret"] != 1 || res.HiddenFields["Shown field"] != 1 || len(res.Refused) != 0 {
		t.Fatalf("test run: %+v", res)
	}
	run, res = runImport(t, e, admin, run.ID, "write")
	if run.State != "written" || res.Counts["property"] != 8 || res.Counts["property_hidden"] != 2 || len(res.Refused) != 0 {
		t.Fatalf("writing: %s %s %+v", run.State, run.Error, res)
	}
	ref := func(r string) int64 {
		var id int64
		if err := e.app.DB.QueryRow(ctx, `SELECT target_id FROM import_refs WHERE run_id = $1 AND ref = $2`, run.ID, r).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	e1, e2 := ref("e-1"), ref("e-2")
	value := func(id int64, key string) string {
		var v string
		if err := e.app.DB.QueryRow(ctx, `SELECT type || ' ' || raw::text FROM plugin_prop_values WHERE element_id = $1 AND key = $2 AND block = ''`, id, key).Scan(&v); err != nil {
			return "none"
		}
		return v
	}
	if got := value(e1, "due"); got != `date "2026-03-01"` {
		t.Fatalf("due: %s", got)
	}
	if got := value(e1, "related"); got != fmt.Sprintf("element [%d]", e2) {
		t.Fatalf("related: %s", got)
	}
	if got := value(e1, "owner"); got != `richtext "@anna"` {
		t.Fatalf("owner: %s", got)
	}
	if got := value(e1, "notes"); !strings.Contains(got, fmt.Sprintf("(/e/%d)", e2)) || !strings.Contains(got, "**the plan**") {
		t.Fatalf("notes: %s", got)
	}
	// a status: a definition in the category with all values and colours
	// (an unknown colour becomes grey); the values belong to it
	if got := value(e1, "state"); got != `status "DONE"` {
		t.Fatalf("a status: %s", got)
	}
	if got := value(e2, "state"); got != `status "IN PROGRESS"` {
		t.Fatalf("a second status: %s", got)
	}
	var def struct {
		Type    string `json:"type"`
		Options struct {
			Choices []struct {
				Value string `json:"value"`
				Color string `json:"color"`
			} `json:"choices"`
		} `json:"options"`
	}
	var defType string
	var defOpts []byte
	if err := e.app.DB.QueryRow(ctx, `SELECT d.type, d.options FROM plugin_prop_defs d JOIN elements el ON el.category_id = d.category_id WHERE el.id = $1 AND d.key = 'state'`, e1).Scan(&defType, &defOpts); err != nil {
		t.Fatalf("definition of the status: %v", err)
	}
	if err := json.Unmarshal(defOpts, &def.Options); err != nil || defType != "status" || len(def.Options.Choices) != 2 ||
		def.Options.Choices[0].Value != "DONE" || def.Options.Choices[0].Color != "green" || def.Options.Choices[1].Value != "IN PROGRESS" || def.Options.Choices[1].Color != "grey" {
		t.Fatalf("definition of the status: %s %s", defType, defOpts)
	}
	// a hidden status stays formatted text with its block
	var hiddenState string
	if err := e.app.DB.QueryRow(ctx, `SELECT type || ' ' || raw::text FROM plugin_prop_hidden WHERE element_id = $1 AND key = 'old_state'`, e2).Scan(&hiddenState); err != nil || hiddenState != `richtext ":status[STOPPED]{color=red}"` {
		t.Fatalf("hidden status: %q %v", hiddenState, err)
	}
	if got := value(e2, "owner"); got != `richtext "Bob, by phone"` {
		t.Fatalf("owner of two: %s", got)
	}
	if got := value(e1, "shown_field"); got != `richtext "public"` {
		t.Fatalf("a field shown by the answer: %s", got)
	}
	if got := value(e1, "secret"); got != "none" {
		t.Fatalf("a hidden field among the properties: %s", got)
	}
	var hidden string
	if err := e.app.DB.QueryRow(ctx, `SELECT raw::text FROM plugin_prop_hidden WHERE element_id = $1 AND key = 'secret'`, e1).Scan(&hidden); err != nil || hidden != `"internal note"` {
		t.Fatalf("hidden field: %q %v", hidden, err)
	}
	var src string
	if err := e.app.DB.QueryRow(ctx, `SELECT body->>'source' FROM element_revisions WHERE element_id = $1`, e1).Scan(&src); err != nil ||
		!strings.Contains(src, "keys=owner,due") || !strings.Contains(src, "keys=notes") || strings.Contains(src, "show=all") {
		t.Fatalf("box of page properties: %q %v", src, err)
	}
	// written again: nothing twice
	_, again := runImport(t, e, admin, run.ID, "write")
	if len(again.Refused) != 0 {
		t.Fatalf("written again: %+v", again)
	}
}

// TestImportTemplates: templates of a category the run created and of the
// whole site, with the addresses of the wiki and their variables; written
// again, nothing twice.
func TestImportTemplates(t *testing.T) {
	ctx := context.Background()
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	path := filepath.Join(t.TempDir(), "templates.ewikiimport")
	w, err := importfile.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	const r = importfile.RefPrefix
	md := func(s string) *importfile.Body { return &importfile.Body{Format: importfile.FormatMarkdown, Source: s} }
	for _, l := range []importfile.Line{
		{Kind: "category", Ref: "c-1", Title: "Templates space"},
		{Kind: "element", Ref: "e-1", Category: "c-1", Type: "core.html", CreatedAt: "2025-01-02T03:04:05Z"},
		{Kind: "revision", Element: "e-1", Number: 1, Lang: "en", Title: "Guide", Body: md("text\n"), At: "2025-01-02T03:04:05Z"},
		{Kind: "template", Ref: "t-1", Category: "c-1", Name: "Meeting notes", Description: "For meetings", Title: "Meeting",
			Body:      md("See the [guide](" + r + "ref/e-1).\n\n::import-missing{name=date source=\"template variable\"}\n\nKind: :import-missing[kind]{name=kind source=\"template variable\"}\n"),
			Variables: []importfile.Variable{{Name: "date", Type: "text"}, {Name: "kind", Type: "list", Options: []string{"weekly", "monthly"}}}},
		{Kind: "template", Ref: "t-2", Name: "Site wide", Body: md("Hello\n")},
	} {
		if err := w.Add(&l); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(&importfile.Manifest{Tool: importfile.Tool{Name: "test", Version: "1"}, Needs: []string{"type:core.html"}}, []byte(`{}`)); err != nil {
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
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/imports/%d/answers", run.ID), map[string]any{"target": 0}, nil, 200)
	_, res := runImport(t, e, admin, run.ID, "test")
	if res.Counts["template"] != 2 || len(res.Refused) != 0 {
		t.Fatalf("test run: %+v", res)
	}
	var n int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM element_templates`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the test run wrote templates: %d %v", n, err)
	}
	run, res = runImport(t, e, admin, run.ID, "write")
	if run.State != "written" || res.Counts["template"] != 2 || len(res.Refused) != 0 {
		t.Fatalf("writing: %s %+v", run.State, res)
	}
	var page, cat int64
	if err := e.app.DB.QueryRow(ctx, `SELECT e.id, e.category_id FROM import_refs r JOIN elements e ON e.id = r.target_id WHERE r.run_id = $1 AND r.ref = 'e-1'`, run.ID).Scan(&page, &cat); err != nil {
		t.Fatal(err)
	}
	var src, vars string
	var space *int64
	if err := e.app.DB.QueryRow(ctx, `SELECT body->>'source', variables::text, space_id FROM element_templates WHERE name = 'Meeting notes'`).Scan(&src, &vars, &space); err != nil {
		t.Fatal(err)
	}
	// the places of the variables became blocks variable
	if !strings.Contains(src, fmt.Sprintf("(/e/%d)", page)) || space == nil || *space != cat ||
		!strings.Contains(vars, `"options": ["weekly", "monthly"]`) || !strings.Contains(src, "::variable{name=date}") ||
		!strings.Contains(src, "Kind: :variable{name=kind}") || strings.Contains(src, "import-missing") {
		t.Fatalf("template of the category: %q %s %v", src, vars, space)
	}
	var global bool
	if err := e.app.DB.QueryRow(ctx, `SELECT owner_id IS NULL AND space_id IS NULL FROM element_templates WHERE name = 'Site wide'`).Scan(&global); err != nil || !global {
		t.Fatalf("template of the site: %v %v", global, err)
	}
	// offered when a page is created in the category
	var list []map[string]any
	admin.must("GET", fmt.Sprintf("/api/v1/templates?category=%d", cat), nil, &list, 200)
	if len(list) != 2 {
		t.Fatalf("templates offered: %+v", list)
	}
	_, again := runImport(t, e, admin, run.ID, "write")
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM element_templates`).Scan(&n); err != nil || n != 2 || len(again.Refused) != 0 {
		t.Fatalf("written again: %d %+v", n, again)
	}
}

// TestImportRedirects: old paths of the source lead to the imported page
// and category; a draft is no target, an old identifier without a path
// waits for later, the address of a page is refused; written again,
// nothing twice.
func TestImportRedirects(t *testing.T) {
	ctx := context.Background()
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	path := filepath.Join(t.TempDir(), "redirects.ewikiimport")
	w, err := importfile.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	md := func(s string) *importfile.Body { return &importfile.Body{Format: importfile.FormatMarkdown, Source: s} }
	for _, l := range []importfile.Line{
		{Kind: "category", Ref: "c-1", Title: "Moved space"},
		{Kind: "element", Ref: "e-1", Category: "c-1", Type: "core.html", CreatedAt: "2025-01-02T03:04:05Z"},
		{Kind: "element", Ref: "d-1", Category: "c-1", Type: "core.html", State: "draft", CreatedAt: "2025-01-02T03:04:05Z"},
		{Kind: "revision", Element: "e-1", Number: 1, Lang: "en", Title: "Moved page", Body: md("text\n"), At: "2025-01-02T03:04:05Z"},
		{Kind: "revision", Element: "d-1", Number: 1, Lang: "en", Title: "Draft", Body: md("text\n"), At: "2025-01-02T03:04:05Z"},
		{Kind: "redirect", To: "e-1", Source: &importfile.Source{Kind: "post", Path: "/2024/05/moved-page/"}},
		{Kind: "redirect", To: "c-1", Source: &importfile.Source{Kind: "category", Path: "/category/moved"}},
		{Kind: "redirect", To: "d-1", Source: &importfile.Source{Kind: "post", Path: "/2024/06/draft/"}},
		{Kind: "redirect", To: "e-1", Source: &importfile.Source{Kind: "page", ID: "123"}},
		{Kind: "redirect", To: "e-1", Source: &importfile.Source{Kind: "post", Path: "/app/admin"}},
	} {
		if err := w.Add(&l); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(&importfile.Manifest{Tool: importfile.Tool{Name: "test", Version: "1"}, Needs: []string{"type:core.html"}}, []byte(`{}`)); err != nil {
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
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/imports/%d/answers", run.ID), map[string]any{"target": 0, "drafts": true}, nil, 200)
	_, res := runImport(t, e, admin, run.ID, "test")
	if res.Counts["redirect"] != 2 || res.Later["redirect"] != 1 || len(res.Refused) != 1 || res.Refused[0].Title != "/app/admin" {
		t.Fatalf("test run: %+v", res)
	}
	run, res = runImport(t, e, admin, run.ID, "write")
	if run.State != "written" || res.Counts["redirect"] != 2 || len(res.Skipped) != 1 || res.Skipped[0].Code != "no_target" {
		t.Fatalf("writing: %s %+v", run.State, res)
	}
	var page, cat int64
	if err := e.app.DB.QueryRow(ctx, `SELECT e.id, e.category_id FROM import_refs r JOIN elements e ON e.id = r.target_id WHERE r.run_id = $1 AND r.ref = 'e-1'`, run.ID).Scan(&page, &cat); err != nil {
		t.Fatal(err)
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	visit := func(p string) (int, string) {
		t.Helper()
		res, err := noFollow.Get(e.srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode, res.Header.Get("Location")
	}
	if code, loc := visit("/2024/05/moved-page"); code != 301 || loc != fmt.Sprintf("/e/%d", page) {
		t.Fatalf("old address of the page: %d %q", code, loc)
	}
	if code, loc := visit("/category/moved"); code != 301 || loc != fmt.Sprintf("/c/%d", cat) {
		t.Fatalf("old address of the category: %d %q", code, loc)
	}
	_, again := runImport(t, e, admin, run.ID, "write")
	var n int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM plugin_seo_redirects`).Scan(&n); err != nil || n != 2 || len(again.Refused) != 1 {
		t.Fatalf("written again: %d %+v", n, again)
	}
}
