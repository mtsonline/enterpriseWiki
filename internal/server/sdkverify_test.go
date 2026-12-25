package server_test

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
)

// TestSDKVerify: the check of a plugin of the development mode runs its
// examples in a process of its own and reports each one per way; only
// who manages plugins may start it, and the audit log records it.
func TestSDKVerify(t *testing.T) {
	if sdkhost.LandlockABI() < 1 {
		t.Skip("the kernel offers no Landlock")
	}
	program := filepath.Join(t.TempDir(), "example.package")
	build := exec.Command("go", "build", "-o", program, "./examples/package")
	build.Dir = "../../sdk"
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	manifest, err := filepath.Abs("../../sdk/examples/package/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest}}
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)
	var res struct {
		Passed bool `json:"passed"`
		Checks []struct {
			Action, Example, Way, State, Detail string
		} `json:"checks"`
	}
	admin.must("POST", "/api/v1/admin/plugins/sdk/example.package/verify", nil, &res, 200)
	if !res.Passed || len(res.Checks) != 2 || res.Checks[0].State != "passed" || res.Checks[1].Way != "cli" {
		t.Fatalf("the check: %+v", res)
	}
	admin.must("POST", "/api/v1/admin/plugins/sdk/example.none/verify", nil, nil, 404)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "vera", "password": "Verify-Pw-123456", "display_name": "Vera"}, nil, 201)
	vera := e.client()
	vera.login("vera", "Verify-Pw-123456")
	vera.must("POST", "/api/v1/admin/plugins/sdk/example.package/verify", nil, nil, 403)
	var n int
	if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE action='plugin.sdk.verify'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audit entries: %d %v", n, err)
	}
}
