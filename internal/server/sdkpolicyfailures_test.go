package server_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKPolicyFailing: a content policy that does not answer is recorded
// with how often and since when, shown to the administration (policies of
// the plugin, overview) and told to the administrators once, not with
// every failure; saving is refused meanwhile (the default). When the
// policy answers again, the record goes.
func TestSDKPolicyFailing(t *testing.T) {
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
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: []string{"content.inspect"}}}
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Policies"}}, &c, 201)
	save := func(text string, want int) {
		t.Helper()
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Page", "body": htmlBody("<p>" + text + "</p>")}, nil, want)
	}
	type policies struct {
		Policies []struct {
			Name    string `json:"name"`
			Failing *struct {
				Failures  int64  `json:"failures"`
				LastError string `json:"last_error"`
			} `json:"failing"`
		} `json:"policies"`
	}
	notices := func() int {
		t.Helper()
		var n int
		if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE kind = 'policy_failing'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	overview := func() int {
		t.Helper()
		var o struct {
			Failing int `json:"policies_failing"`
		}
		admin.must("GET", "/api/v1/admin/status", nil, &o, 200)
		return o.Failing
	}

	save("all fine", 201)
	if notices() != 0 || overview() != 0 {
		t.Fatal("a failure before any")
	}
	// it does not answer: refused (the default), recorded, told once
	save("example-policy-silent one", 422)
	save("example-policy-silent two", 422)
	var p policies
	admin.must("GET", "/api/v1/admin/plugins/sdk/example.hello/policies", nil, &p, 200)
	if len(p.Policies) != 1 || p.Policies[0].Failing == nil || p.Policies[0].Failing.Failures != 2 || p.Policies[0].Failing.LastError == "" {
		t.Fatalf("the failing policy: %+v", p.Policies)
	}
	if n := notices(); n != 1 {
		t.Fatalf("the administrators are told once: %d", n)
	}
	if overview() != 1 {
		t.Fatal("the overview counts the failing policy")
	}
	// it answers again: the record goes
	save("all fine again", 201)
	p = policies{}
	admin.must("GET", "/api/v1/admin/plugins/sdk/example.hello/policies", nil, &p, 200)
	if p.Policies[0].Failing != nil || overview() != 0 {
		t.Fatalf("after an answer: %+v", p.Policies[0].Failing)
	}
}
