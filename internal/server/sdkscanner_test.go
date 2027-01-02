package server_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKScanner: with the confirmed grant files.inspect the upload
// scanner of a plugin sees every file before it is stored: clean files are
// stored, infected ones and those against a rule are refused (422,
// file_refused) and noted in the audit log, also in a part the stream
// splits. A file the scanner cannot tell is refused unless the
// administration allows it; when the scanner does not answer, uploads are
// refused unless the administration allows them. Without the grant it sees
// nothing.
func TestSDKScanner(t *testing.T) {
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
	ctx := context.Background()
	marker := []byte("EXAMPLE-MALWARE-MARKER")

	t.Run("nogrant", func(t *testing.T) {
		e := setupWith(t, func(c *config.Config) {
			c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest}}
		})
		t.Cleanup(e.app.Instance.SDK.Stop)
		admin := e.client()
		admin.login("admin", adminPW)
		if code, _ := admin.upload(t, "a.txt", append([]byte("x "), marker...)); code != 201 {
			t.Fatalf("without the grant the file is not checked: %d", code)
		}
		admin.must("GET", "/api/v1/admin/plugins/sdk/example.hello/scanner", nil, nil, 404)
	})

	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: []string{"files.inspect"}}}
		if c.Limits == nil {
			c.Limits = map[string]int64{}
		}
		c.Limits["core.plugins.sdk_scan_seconds"] = 2 // a scanner that is off is waited for briefly
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)
	refusals := func(verdict string) int {
		t.Helper()
		var n int
		if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'files.scan_refused' AND after->>'verdict' = $1`, verdict).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	stored := func() int {
		t.Helper()
		var n int
		if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM files`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := stored()
	if code, f := admin.upload(t, "clean.txt", []byte("all good")); code != 201 || f.Hash == "" {
		t.Fatalf("a clean file: %d %+v", code, f)
	}
	// the marker across two parts of the stream (64 KB each)
	big := append(bytes.Repeat([]byte("a"), 64<<10-10), marker...)
	if code, _ := admin.upload(t, "big.bin", big); code != 422 {
		t.Fatalf("an infected file: %d", code)
	}
	if code, _ := admin.upload(t, "secret.txt", []byte("x EXAMPLE-SECRET-MARKER y")); code != 422 {
		t.Fatalf("a file against a rule: %d", code)
	}
	if code, _ := admin.upload(t, "archive.locked", []byte("cannot read")); code != 422 {
		t.Fatalf("a file that cannot be checked: %d", code)
	}
	if n := stored(); n != before+1 || refusals("infected") != 1 || refusals("policy") != 1 || refusals("unknown") != 1 {
		t.Fatalf("stored %d (before %d), refusals %d %d %d", n, before, refusals("infected"), refusals("policy"), refusals("unknown"))
	}
	// a file in a request to an action (the file field of a view) is
	// scanned as well, before the plugin gets it
	if code := admin.do("POST", "/api/v1/x/example.hello/files/scanned/upload", map[string]any{"file": map[string]string{
		"name": "note.txt", "type": "text/plain", "data": base64.StdEncoding.EncodeToString([]byte("x EXAMPLE-SECRET-MARKER y"))}}, nil); code != 422 || refusals("policy") != 2 {
		t.Fatalf("a file of a request against a rule: %d, refusals %d", code, refusals("policy"))
	}
	// the administration allows files that cannot be checked
	var sc struct {
		AllowOnFailure bool `json:"allow_on_failure"`
		AllowUnknown   bool `json:"allow_unknown"`
	}
	admin.must("GET", "/api/v1/admin/plugins/sdk/example.hello/scanner", nil, &sc, 200)
	if sc.AllowOnFailure || sc.AllowUnknown {
		t.Fatalf("refused by default: %+v", sc)
	}
	admin.must("PUT", "/api/v1/admin/plugins/sdk/example.hello/scanner", map[string]any{"allow_unknown": true}, &sc, 200)
	if code, _ := admin.upload(t, "archive.locked", []byte("cannot read")); code != 201 {
		t.Fatalf("allowed although it cannot be checked: %d", code)
	}
	if code, _ := admin.upload(t, "again.txt", append([]byte("y "), marker...)); code != 422 {
		t.Fatalf("an infected file is always refused: %d", code)
	}
	// the scanner does not answer: refused, unless allowed
	e.app.Instance.SDK.Stop()
	if code, _ := admin.upload(t, "while-off.txt", []byte("fine")); code != 503 {
		t.Fatalf("while the scanner is off: %d", code)
	}
	admin.must("PUT", "/api/v1/admin/plugins/sdk/example.hello/scanner", map[string]any{"allow_on_failure": true}, nil, 200)
	if code, _ := admin.upload(t, "while-off.txt", []byte("fine")); code != 201 {
		t.Fatalf("allowed while the scanner is off: %d", code)
	}
	var skipped int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'files.scan_skipped'`).Scan(&skipped); err != nil || skipped != 2 {
		t.Fatalf("stored unchecked, in the audit log: %d %v", skipped, err)
	}
}
