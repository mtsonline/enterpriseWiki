package server_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// TestImportReport: the report of a written run downloads as CSV and as
// PDF, in the language asked for, with what was written and left out;
// texts of the file never become formulas; the person who started the
// writing got a notice with the link to the report; who may not import
// gets nothing.
func TestImportReport(t *testing.T) {
	ctx := context.Background()
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	path, sum := writeUndoFile(t, "=SUM(1)")
	run := uploadImport(t, e, admin, path, sum)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/imports/%d/answers", run.ID), map[string]any{"target": 0, "permissions": "source"}, nil, 200)
	runImport(t, e, admin, run.ID, "test")
	run, _ = runImport(t, e, admin, run.ID, "write")
	if run.State != "written" {
		t.Fatalf("writing: %s", run.State)
	}
	res, body := admin.raw(fmt.Sprintf("/api/v1/admin/imports/%d/report?format=csv&lang=de", run.ID), nil)
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/csv") ||
		!strings.Contains(res.Header.Get("Content-Disposition"), fmt.Sprintf("import-%d-report.csv", run.ID)) {
		t.Fatalf("csv: %d %v", res.StatusCode, res.Header)
	}
	for _, want := range []string{"Abschnitt", "Geschrieben", "Kategorien", "'=SUM(1).ewikiimport"} {
		if !strings.Contains(body, want) {
			t.Errorf("csv without %q:\n%s", want, body)
		}
	}
	for _, line := range strings.Split(body, "\n") {
		for _, cell := range strings.Split(line, ",") {
			if c := strings.TrimPrefix(cell, `"`); strings.HasPrefix(c, "=") {
				t.Fatalf("a cell is a formula: %q", line)
			}
		}
	}
	res, body = admin.raw(fmt.Sprintf("/api/v1/admin/imports/%d/report?format=pdf&lang=en", run.ID), nil)
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/pdf" || !strings.HasPrefix(body, "%PDF") {
		t.Fatalf("pdf: %d %v", res.StatusCode, res.Header)
	}
	if code := admin.do("GET", fmt.Sprintf("/api/v1/admin/imports/%d/report?format=xlsx", run.ID), nil, nil); code != 400 {
		t.Fatalf("unknown format: %d", code)
	}
	var notices int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE kind = 'import_done' AND entity_id = $1 AND link = $2`,
		run.ID, fmt.Sprintf("/app/admin/import?run=%d", run.ID)).Scan(&notices); err != nil || notices != 1 {
		t.Fatalf("notice: %d %v", notices, err)
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "rita", "password": "Passw0rd!Passw0rd", "display_name": "Rita", "email": "rita@example.com"}, nil, 201)
	rita := e.client()
	rita.login("rita", "Passw0rd!Passw0rd")
	if res, _ := rita.raw(fmt.Sprintf("/api/v1/admin/imports/%d/report?format=csv", run.ID), nil); res.StatusCode != 403 {
		t.Fatalf("without the permission: %d", res.StatusCode)
	}
}
