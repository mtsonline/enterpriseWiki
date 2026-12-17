package server_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/importer/importtest"
)

// importLines is a small import file: a person, a space with a page in two
// versions and a file on it.
func importLines(body string, file []byte) []string {
	return []string{
		`{"kind":"user","ref":"u:1","username":"anna","display_name":"Anna","source_key":"k1","active":true}`,
		`{"kind":"category","ref":"s:1","titles":{"en":"Space"},"position":0,"source":{"type":"space","id":"1"},"archived":false}`,
		`{"kind":"element","ref":"p:1","category":"s:1","type":"core.html","start_page":true,"position":0,"created_by":"u:1","created_at":"2025-01-02T03:04:05Z","source":{"type":"page","id":"9"},"state":"current"}`,
		`{"kind":"revision","element":"p:1","number":1,"lang":"en","title":"Home","body":{"format":"html","source":"<p>first</p>"},"author":"u:1","at":"2025-01-02T03:04:05Z","minor":false}`,
		`{"kind":"revision","element":"p:1","number":2,"lang":"en","title":"Home","body":` + body + `,"author":"u:1","at":"2025-01-03T03:04:05Z","minor":true}`,
		`{"kind":"file","ref":"f:1","element":"p:1","name":"notes.txt","media_type":"text/plain","versions":[{"number":1,"sha256":"` + importtest.Sum(file) + `","bytes":` + fmt.Sprint(len(file)) + `,"author":"u:1","at":"2025-01-02T03:04:05Z"}]}`,
	}
}

// putPart sends a part of an import file as the raw body.
func (c *client) putPart(id, offset int64, part []byte) (int, string) {
	c.e.t.Helper()
	req, _ := http.NewRequest("PUT", fmt.Sprintf("%s/api/v1/admin/imports/%d/data?offset=%d", c.e.srv.URL, id, offset), strings.NewReader(string(part)))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Requested-With", "ewiki")
	res, err := c.http.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(data)
}

// TestImportDryRun: an import file is uploaded in parts (a part at the
// wrong place is refused with the position, the upload goes on there),
// checked in the background without writing anything, and the report
// names what the file holds. A file whose content the cleaning would
// change, or that changed on the way, is refused; a person without
// core.import.run sees nothing.
func TestImportDryRun(t *testing.T) {
	ctx := context.Background()
	serverDir := t.TempDir()
	e := setupWith(t, func(c *config.Config) { c.Import.Dir = serverDir })
	admin := e.client()
	admin.login("admin", adminPW)
	file := []byte("plain text notes\n")
	dir := t.TempDir()
	good := filepath.Join(dir, "good.ewikiimport")
	sum, err := importtest.Write(good, importLines(`{"format":"html","source":"<p>second</p>"}`, file), [][]byte{file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(good) // #nosec G304 -- a file of the test
	if err != nil {
		t.Fatal(err)
	}
	var categories int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM categories`).Scan(&categories); err != nil {
		t.Fatal(err)
	}

	var run app.ImportRun
	admin.must("POST", "/api/v1/admin/imports", map[string]any{"name": "good.ewikiimport", "bytes": len(data), "sha256": sum}, &run, 201)
	half := int64(len(data) / 2)
	if code, _ := admin.putPart(run.ID, 0, data[:half]); code != 200 {
		t.Fatalf("first part: %d", code)
	}
	// the same part again (a repetition after a lost answer) is refused
	// with the position; the upload goes on there
	if code, body := admin.putPart(run.ID, 0, data[:half]); code != 409 || !strings.Contains(body, fmt.Sprint(half)) {
		t.Fatalf("part at the wrong place: %d %s", code, body)
	}
	if code, body := admin.putPart(run.ID, half, data[half:]); code != 200 || !strings.Contains(body, `"queued"`) {
		t.Fatalf("last part: %d %s", code, body)
	}
	if err := e.app.Workers.RunOnce(ctx, app.JobImportCheck); err != nil {
		t.Fatal(err)
	}
	admin.must("GET", fmt.Sprintf("/api/v1/admin/imports/%d", run.ID), nil, &run, 200)
	if run.State != "checked" || !strings.Contains(string(run.Report), `"revision":2`) || !strings.Contains(string(run.Report), `"problems":[]`) {
		t.Fatalf("dry run of a good file: %s %s %s", run.State, run.Error, run.Report)
	}
	// the dry run wrote nothing
	var after int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM categories`).Scan(&after); err != nil || after != categories {
		t.Fatalf("categories before %d, after %d (%v)", categories, after, err)
	}

	// a body the cleaning of the wiki changes is an error of the file
	bad := filepath.Join(dir, "bad.ewikiimport")
	badSum, err := importtest.Write(bad, importLines(`{"format":"html","source":"<p onclick=\"x()\">second</p><script>x()</script>"}`, file), [][]byte{file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	badData, _ := os.ReadFile(bad) // #nosec G304 -- a file of the test
	admin.must("POST", "/api/v1/admin/imports", map[string]any{"name": "bad.ewikiimport", "bytes": len(badData), "sha256": badSum}, &run, 201)
	if code, _ := admin.putPart(run.ID, 0, badData); code != 200 {
		t.Fatalf("upload: %d", code)
	}
	if err := e.app.Workers.RunOnce(ctx, app.JobImportCheck); err != nil {
		t.Fatal(err)
	}
	admin.must("GET", fmt.Sprintf("/api/v1/admin/imports/%d", run.ID), nil, &run, 200)
	if run.State != "refused" || !strings.Contains(string(run.Report), `"body_changed"`) {
		t.Fatalf("changed body: %s %s", run.State, run.Report)
	}

	// a file that changed on the way: refused after the last part, and
	// its file removed
	admin.must("POST", "/api/v1/admin/imports", map[string]any{"name": "good.ewikiimport", "bytes": len(data), "sha256": badSum}, &run, 201)
	if code, body := admin.putPart(run.ID, 0, data); code != 200 || !strings.Contains(body, `"refused"`) {
		t.Fatalf("changed on the way: %d %s", code, body)
	}

	// a file on the server: only below import.dir, never removed
	if err := os.WriteFile(filepath.Join(serverDir, "space.ewikiimport"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(good, filepath.Join(serverDir, "outside.ewikiimport")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"../good.ewikiimport", "/etc/passwd", "outside.ewikiimport"} {
		if code := admin.do("POST", "/api/v1/admin/imports/path", map[string]any{"path": p, "sha256": sum}, nil); code != 400 {
			t.Fatalf("path %s: %d", p, code)
		}
	}
	admin.must("POST", "/api/v1/admin/imports/path", map[string]any{"path": "space.ewikiimport", "sha256": sum}, &run, 201)
	if err := e.app.Workers.RunOnce(ctx, app.JobImportCheck); err != nil {
		t.Fatal(err)
	}
	admin.must("GET", fmt.Sprintf("/api/v1/admin/imports/%d", run.ID), nil, &run, 200)
	if run.State != "checked" {
		t.Fatalf("file on the server: %s %s", run.State, run.Error)
	}
	admin.must("DELETE", fmt.Sprintf("/api/v1/admin/imports/%d", run.ID), nil, nil, 204)
	if _, err := os.Stat(filepath.Join(serverDir, "space.ewikiimport")); err != nil {
		t.Fatalf("the file on the server was removed: %v", err)
	}

	// a run in its check is not deleted
	admin.must("POST", "/api/v1/admin/imports/path", map[string]any{"path": "space.ewikiimport", "sha256": sum}, &run, 201)
	if _, err := e.app.DB.Exec(ctx, `UPDATE import_runs SET state = 'checking' WHERE id = $1`, run.ID); err != nil {
		t.Fatal(err)
	}
	admin.must("DELETE", fmt.Sprintf("/api/v1/admin/imports/%d", run.ID), nil, nil, 409)
	// a node that stopped in the check: the next run of the job starts it again
	if err := e.app.Workers.RunOnce(ctx, app.JobImportCheck); err != nil {
		t.Fatal(err)
	}
	admin.must("GET", fmt.Sprintf("/api/v1/admin/imports/%d", run.ID), nil, &run, 200)
	if run.State != "checked" {
		t.Fatalf("check left by a stopped node: %s", run.State)
	}

	// without core.import.run: nothing; with it (no administrator): the
	// runs, but no file on the server (administrators of the instance only)
	const pw = "Passw0rd!Passw0rd"
	var role struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Importers", "permissions": []string{"core.import.run"}}, &role, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "olga", "password": pw, "display_name": "Olga", "email": "olga@example.com", "roles": []int64{}}, nil, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "ivan", "password": pw, "display_name": "Ivan", "email": "ivan@example.com", "roles": []int64{role.ID}}, nil, 201)
	olga := e.client()
	olga.login("olga", pw)
	olga.must("GET", "/api/v1/admin/imports", nil, nil, 403)
	olga.must("GET", fmt.Sprintf("/api/v1/admin/imports/%d", run.ID), nil, nil, 403)
	if code, _ := olga.putPart(run.ID, 0, data); code != 403 {
		t.Fatalf("part without the permission: %d", code)
	}
	ivan := e.client()
	ivan.login("ivan", pw)
	ivan.must("GET", fmt.Sprintf("/api/v1/admin/imports/%d", run.ID), nil, nil, 200)
	ivan.must("POST", "/api/v1/admin/imports/path", map[string]any{"path": "space.ewikiimport", "sha256": sum}, nil, 403)
}
