package server_test

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKImporter: an importer of the example plugin is listed with its
// form and coverage; the answers must fit the form. The plugin delivers an
// import file (lines, a file, the manifest), the wiki builds it, checks
// it like an uploaded one and imports it; the warnings of the delivery
// are kept, the answers never. A file whose checksum the plugin names
// wrongly is refused, and a delivery stopped by a restart is marked
// failed.
func TestSDKImporter(t *testing.T) {
	ctx := context.Background()
	program := filepath.Join(t.TempDir(), "hello")
	build := exec.Command("go", "build", "-o", program, "./examples/hello")
	build.Dir = "../../sdk"
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	manifest, err := filepath.Abs("../../sdk/examples/hello/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest}}
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)

	var list struct {
		Importers []app.ImporterInfo `json:"importers"`
	}
	admin.must("GET", "/api/v1/admin/imports/importers", nil, &list, 200)
	if len(list.Importers) != 1 || list.Importers[0].Plugin != "example.hello" || list.Importers[0].Name != "greetings" || list.Importers[0].Label["de"] != "Grüße (Beispiel-Plugin)" {
		t.Fatalf("importers: %+v", list)
	}
	const path = "/api/v1/admin/imports/importers/example.hello/greetings"
	var form app.ImporterForm
	admin.must("GET", path, nil, &form, 200)
	if len(form.Params) != 1 || form.Params[0].Name != "greeting" || !form.Params[0].Required || len(form.Covered) != 2 || len(form.NotCovered) != 1 {
		t.Fatalf("form: %+v", form)
	}
	admin.must("GET", "/api/v1/admin/imports/importers/example.hello/nothing", nil, nil, 404)
	// the answers must fit the form
	admin.must("POST", path, map[string]any{"answers": map[string]string{}}, nil, 400)
	admin.must("POST", path, map[string]any{"answers": map[string]string{"greeting": "hi", "other": "x"}}, nil, 400)

	wait := func(id int64) app.ImportRun {
		t.Helper()
		var run app.ImportRun
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
			admin.must("GET", fmt.Sprintf("/api/v1/admin/imports/%d", id), nil, &run, 200)
			if run.State != "delivering" {
				return run
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("still delivering: %+v", run)
		return run
	}
	const secret = "Hello from the source 7f3a"
	var run app.ImportRun
	admin.must("POST", path, map[string]any{"answers": map[string]string{"greeting": secret}}, &run, 201)
	if run.State != "delivering" {
		t.Fatalf("started: %+v", run)
	}
	run = wait(run.ID)
	if run.State != "queued" || len(run.SHA256) != 64 || run.Bytes <= 0 || !strings.Contains(string(run.Delivery), "rights of the source") {
		t.Fatalf("delivered: %+v %s", run, run.Delivery)
	}
	// the answers are kept nowhere
	var kept int
	if err := e.app.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM import_runs WHERE row_to_json(import_runs)::text LIKE '%' || $1 || '%')
		+ (SELECT count(*) FROM audit_log WHERE row_to_json(audit_log)::text LIKE '%' || $1 || '%')`, secret).Scan(&kept); err != nil || kept != 0 {
		t.Fatalf("the answers were kept: %d %v", kept, err)
	}
	if err := e.app.Workers.RunOnce(ctx, app.JobImportCheck); err != nil {
		t.Fatal(err)
	}
	admin.must("GET", fmt.Sprintf("/api/v1/admin/imports/%d", run.ID), nil, &run, 200)
	if run.State != "checked" {
		t.Fatalf("dry run: %s %s %s", run.State, run.Error, run.Report)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/imports/%d/answers", run.ID), map[string]any{"target": 0}, nil, 200)
	runImport(t, e, admin, run.ID, "test")
	if run, _ = runImport(t, e, admin, run.ID, "write"); run.State != "written" {
		t.Fatalf("writing: %s %s", run.State, run.Error)
	}
	var pages int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM element_revisions r JOIN import_refs i ON i.target_id = r.element_id AND i.run_id = $1 AND i.kind = 'element'
		WHERE r.body::text LIKE '%' || $2 || '%'`, run.ID, secret).Scan(&pages); err != nil || pages != 1 {
		t.Fatalf("the imported page: %d %v", pages, err)
	}

	// a file whose checksum the plugin names wrongly
	admin.must("POST", path, map[string]any{"answers": map[string]string{"greeting": "BROKEN"}}, &run, 201)
	if run = wait(run.ID); run.State != "failed" || !strings.Contains(run.Error, "SHA-256") {
		t.Fatalf("a wrong checksum: %+v", run)
	}

	// a delivery stopped by a restart
	var stale int64
	if err := e.app.DB.QueryRow(ctx, `INSERT INTO import_runs (file_name, state, updated_at) VALUES ('x.ewikiimport', 'delivering', now() - interval '1 hour') RETURNING id`).Scan(&stale); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Workers.RunOnce(ctx, app.JobImportCheck); err != nil {
		t.Fatal(err)
	}
	admin.must("GET", fmt.Sprintf("/api/v1/admin/imports/%d", stale), nil, &run, 200)
	if run.State != "failed" || !strings.Contains(run.Error, "start it again") {
		t.Fatalf("a stale delivery: %+v", run)
	}
}
