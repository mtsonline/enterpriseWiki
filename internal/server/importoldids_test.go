package server_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/importfile"
)

// TestImportOldIDs: the old identifiers, titles and space keys of the
// redirect lines are kept; an old address of a form of the manifest leads
// to the imported page or category (the readable path only for whom may
// view it), an ambiguous title and an unknown number lead nowhere; the
// administrator lists them and deletes them by source system, and written
// again the run keeps them once more.
func TestImportOldIDs(t *testing.T) {
	ctx := context.Background()
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	path := filepath.Join(t.TempDir(), "oldids.ewikiimport")
	w, err := importfile.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	md := func(s string) *importfile.Body { return &importfile.Body{Format: importfile.FormatMarkdown, Source: s} }
	for _, l := range []importfile.Line{
		{Kind: "category", Ref: "c-1", Title: "Team space"},
		{Kind: "element", Ref: "e-1", Category: "c-1", Type: "core.html", CreatedAt: "2025-01-02T03:04:05Z"},
		{Kind: "element", Ref: "e-2", Category: "c-1", Type: "core.html", CreatedAt: "2025-01-02T03:04:05Z"},
		{Kind: "element", Ref: "e-3", Category: "c-1", Type: "core.html", CreatedAt: "2025-01-02T03:04:05Z"},
		{Kind: "revision", Element: "e-1", Number: 1, Lang: "en", Title: "Travel Plan", Body: md("text\n"), At: "2025-01-02T03:04:05Z"},
		{Kind: "revision", Element: "e-2", Number: 1, Lang: "en", Title: "Same", Body: md("text\n"), At: "2025-01-02T03:04:05Z"},
		{Kind: "revision", Element: "e-3", Number: 1, Lang: "en", Title: "Same", Body: md("text\n"), At: "2025-01-02T03:04:05Z"},
		{Kind: "redirect", To: "e-1", Source: &importfile.Source{Kind: "page", ID: "123", Title: "Travel Plan", Space: "TEAM"}},
		{Kind: "redirect", To: "e-2", Source: &importfile.Source{Kind: "page", ID: "124", Title: "Same", Space: "TEAM"}},
		{Kind: "redirect", To: "e-3", Source: &importfile.Source{Kind: "page", ID: "125", Title: "Same", Space: "TEAM"}},
		{Kind: "redirect", To: "c-1", Source: &importfile.Source{Kind: "space", ID: "98", Space: "TEAM", Title: "Team space"}},
	} {
		if err := w.Add(&l); err != nil {
			t.Fatal(err)
		}
	}
	m := &importfile.Manifest{Tool: importfile.Tool{Name: "test", Version: "1"}, Needs: []string{"type:core.html"},
		Source: map[string]string{"system": "testwiki"},
		Addresses: []importfile.Address{
			{Pattern: "/pages/viewpage.action?pageId={id}", Kind: "element"},
			{Pattern: "/display/{space}/{title}", Kind: "element"},
			{Pattern: "/spaces/viewspace.action?key={space}&id={id}", Kind: "category"},
		}}
	if err := w.Close(m, []byte(`{}`)); err != nil {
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
	if res.Counts["old_id"] != 4 || res.Later["redirect"] != 0 {
		t.Fatalf("test run: %+v", res)
	}
	var kept int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM import_old_ids`).Scan(&kept); err != nil || kept != 0 {
		t.Fatalf("the test run kept %d (%v)", kept, err)
	}
	run, res = runImport(t, e, admin, run.ID, "write")
	if run.State != "written" || res.Counts["old_id"] != 4 {
		t.Fatalf("writing: %s %+v", run.State, res)
	}
	var page, cat int64
	if err := e.app.DB.QueryRow(ctx, `SELECT e.id, e.category_id FROM import_refs r JOIN elements e ON e.id = r.target_id WHERE r.run_id = $1 AND r.ref = 'e-1'`, run.ID).Scan(&page, &cat); err != nil {
		t.Fatal(err)
	}
	stop := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	visit := func(c *http.Client, p string) (int, string) {
		t.Helper()
		res, err := c.Get(e.srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode, res.Header.Get("Location")
	}
	guest := &http.Client{CheckRedirect: stop}
	signedIn := &http.Client{Jar: admin.http.Jar, CheckRedirect: stop}
	lasting := fmt.Sprintf("/e/%d", page)
	readable := e.app.Content.Path(ctx, "element", page, e.app.Content.DefaultLanguage())
	if readable == "" || readable == lasting {
		t.Fatalf("no readable path: %q", readable)
	}
	for _, c := range []struct {
		who  *http.Client
		path string
		code int
		loc  string
	}{
		// the guest may not view the page: its lasting link, never its title
		{guest, "/pages/viewpage.action?pageId=123", 301, lasting},
		{signedIn, "/pages/viewpage.action?pageId=123&focusedCommentId=7", 301, readable},
		{guest, "/display/TEAM/Travel+Plan", 301, lasting},
		{guest, "/display/TEAM/travel%20plan", 301, lasting},
		{guest, "/spaces/viewspace.action?key=TEAM&id=98", 301, fmt.Sprintf("/c/%d", cat)},
		// two pages had this title; another space; an unknown number; a
		// parameter twice; a form for categories does not lead to a page
		{guest, "/display/TEAM/Same", 0, ""},
		{guest, "/display/OTHER/Travel+Plan", 0, ""},
		{guest, "/pages/viewpage.action?pageId=999", 0, ""},
		{guest, "/pages/viewpage.action?pageId=123&pageId=124", 0, ""},
		{guest, "/spaces/viewspace.action?key=TEAM&id=123", 0, ""},
	} {
		code, loc := visit(c.who, c.path)
		if c.code == 0 {
			if code == 301 || code == 302 {
				t.Errorf("%s: %d %q, want no redirect", c.path, code, loc)
			}
			continue
		}
		if code != c.code || loc != c.loc {
			t.Errorf("%s: %d %q, want %d %q", c.path, code, loc, c.code, c.loc)
		}
	}

	var list struct {
		Systems []app.OldIDSystem `json:"systems"`
	}
	admin.must("GET", "/api/v1/admin/imports/old-ids", nil, &list, 200)
	if len(list.Systems) != 1 || list.Systems[0].System != "testwiki" || list.Systems[0].Elements != 3 || list.Systems[0].Categories != 1 || len(list.Systems[0].Addresses) != 3 {
		t.Fatalf("list: %+v", list)
	}
	// written again: nothing twice
	_, again := runImport(t, e, admin, run.ID, "write")
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM import_old_ids`).Scan(&kept); err != nil || kept != 4 || again.Counts["old_id"] != 4 {
		t.Fatalf("written again: %d %+v", kept, again)
	}
	var deleted struct {
		Deleted int64 `json:"deleted"`
	}
	admin.must("DELETE", "/api/v1/admin/imports/old-ids/"+url.PathEscape("testwiki"), nil, &deleted, 200)
	if deleted.Deleted != 4 {
		t.Fatalf("deleted %d", deleted.Deleted)
	}
	var audited int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'import.old_ids.delete'`).Scan(&audited); err != nil || audited != 1 {
		t.Fatalf("audit: %d %v", audited, err)
	}
	if code, loc := visit(guest, "/pages/viewpage.action?pageId=123"); code == 301 {
		t.Fatalf("deleted, still a redirect to %q", loc)
	}
	admin.must("DELETE", "/api/v1/admin/imports/old-ids/testwiki", nil, nil, 404)
	// the run forgot them as well: written again, they are kept once more
	if _, again = runImport(t, e, admin, run.ID, "write"); again.Counts["old_id"] != 4 {
		t.Fatalf("after deleting, written again: %+v", again)
	}
	if code, loc := visit(guest, "/pages/viewpage.action?pageId=123"); code != 301 || loc != lasting {
		t.Fatalf("kept again: %d %q", code, loc)
	}
	// a person without the right sees nothing of them
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "ole", "password": "Passw0rd!Passw0rd", "display_name": "Ole", "email": "ole@example.com"}, nil, 201)
	user := e.client()
	user.login("ole", "Passw0rd!Passw0rd")
	user.must("GET", "/api/v1/admin/imports/old-ids", nil, nil, 403)
	user.must("DELETE", "/api/v1/admin/imports/old-ids/testwiki", nil, nil, 403)
}
