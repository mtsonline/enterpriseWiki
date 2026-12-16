package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKContentPolicies: the content policy of an SDK plugin (the example
// hello: it refuses "top secret" and warns about an IBAN) is asked before
// a page or a comment is saved. A refusal saves nothing; a warning saves
// only when sent again accepting it; only an administrator overrides a
// refusal, with a reason; both are in the audit log. The administration
// chooses what a policy that does not answer means (refuse by default)
// and can switch it off; the plugin never sees who writes.
func TestSDKContentPolicies(t *testing.T) {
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

	// the policy and the administration's choices (the defaults)
	var pol struct {
		Policies []struct {
			Name           string            `json:"name"`
			Labels         map[string]string `json:"labels"`
			SuggestRefuse  bool              `json:"suggest_refuse"`
			NeedsPerson    bool              `json:"needs_person"`
			Off            bool              `json:"off"`
			AllowOnFailure bool              `json:"allow_on_failure"`
		} `json:"policies"`
	}
	admin.must("GET", "/api/v1/admin/plugins/sdk/example.hello/policies", nil, &pol, 200)
	if len(pol.Policies) != 1 || pol.Policies[0].Name != "no-secrets" || pol.Policies[0].Labels["de"] != "Keine Geheimnisse (Beispiel-Plugin)" ||
		!pol.Policies[0].SuggestRefuse || pol.Policies[0].Off || pol.Policies[0].AllowOnFailure {
		t.Fatalf("policies: %+v", pol.Policies)
	}
	// the person only for a policy that asks for it
	admin.must("PUT", "/api/v1/admin/plugins/sdk/example.hello/policies", map[string]any{"policies": map[string]any{"no-secrets": map[string]bool{"with_person": true}}}, nil, 400)
	admin.must("PUT", "/api/v1/admin/plugins/sdk/example.hello/policies", map[string]any{"policies": map[string]any{"nothing": map[string]bool{"off": true}}}, nil, 400)

	var editor struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "writer", "password": "Pw-writer-Passw0rd!xy"}, &editor, 201)
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Policies"}, "rules": []map[string]any{
		{"subject_type": "user", "subject_id": editor.ID, "permissions": 7},
	}}, &c, 201)
	writer := e.client()
	writer.login("writer", "Pw-writer-Passw0rd!xy")
	page := func(title, text string) map[string]any {
		return map[string]any{"category_id": c.ID, "type": "core.html", "title": title, "body": htmlBody("<p>" + text + "</p>")}
	}
	count := func() int {
		var n int
		if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM elements WHERE category_id=$1`, c.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	findings := func(out map[string]any) []map[string]any {
		t.Helper()
		er, _ := out["error"].(map[string]any)
		detail, _ := er["detail"].(string)
		var d struct {
			Findings []map[string]any `json:"findings"`
		}
		if err := json.Unmarshal([]byte(detail), &d); err != nil || len(d.Findings) != 1 {
			t.Fatalf("findings: %v %v", out, err)
		}
		return d.Findings
	}

	// refused: nothing saved, the reason of the plugin
	st, out := writer.rawJSON("POST", "/api/v1/elements", page("Plan", "This is top secret."))
	if st != 422 || out["error"].(map[string]any)["code"] != "policy_refused" {
		t.Fatalf("refused: %d %v", st, out)
	}
	if f := findings(out)[0]; f["policy"] != "no-secrets" || f["refuse"] != true || f["messages"].([]any)[0] != "The text is marked top secret; it must not be saved here." {
		t.Fatalf("finding: %v", f)
	}
	// accepting warnings does not pass a refusal; overriding needs an administrator
	writer.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Plan", "body": htmlBody("<p>top secret</p>"), "accept_warnings": true}, nil, 422)
	writer.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Plan", "body": htmlBody("<p>top secret</p>"), "override_policy": "I really want this saved."}, nil, 403)
	if n := count(); n != 0 {
		t.Fatalf("saved although refused: %d", n)
	}
	// the title counts too
	writer.must("POST", "/api/v1/elements", page("Top secret plan", "harmless"), nil, 422)

	// a warning: saved only when sent again
	iban := "Pay to DE89 3704 0044 0532 0130 00."
	st, out = writer.rawJSON("POST", "/api/v1/elements", page("Invoice", iban))
	if st != 409 || out["error"].(map[string]any)["code"] != "policy_warning" || findings(out)[0]["refuse"] != false {
		t.Fatalf("warning: %d %v", st, out)
	}
	if n := count(); n != 0 {
		t.Fatalf("saved before the warning was accepted: %d", n)
	}
	in := page("Invoice", iban)
	in["accept_warnings"] = true
	var inv elem
	writer.must("POST", "/api/v1/elements", in, &inv, 201)
	var accepted int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action='content.policy_warning_accepted' AND entity_id=$1`, inv.ID).Scan(&accepted); err != nil || accepted != 1 {
		t.Fatalf("audit of the accepted warning: %d %v", accepted, err)
	}

	// saving a page: refused; an administrator overrides with a reason
	save := func(cl *client, body map[string]any, want int) {
		t.Helper()
		body["lang"] = "en"
		body["title"] = "Invoice"
		cl.must("PUT", fmt.Sprintf("/api/v1/elements/%d", inv.ID), body, nil, want)
	}
	save(writer, map[string]any{"body": htmlBody("<p>now top secret</p>")}, 422)
	save(admin, map[string]any{"body": htmlBody("<p>now top secret</p>"), "override_policy": "short"}, 400)
	save(admin, map[string]any{"body": htmlBody("<p>now top secret</p>"), "override_policy": "Approved by the board, case 17."}, 200)
	var reason string
	if err := e.app.DB.QueryRow(ctx, `SELECT after->>'reason' FROM audit_log WHERE action='content.policy_overridden' AND entity_id=$1`, inv.ID).Scan(&reason); err != nil || reason != "Approved by the board, case 17." {
		t.Fatalf("audit of the override: %q %v", reason, err)
	}

	// comments are checked too (also for an administrator)
	cpath := fmt.Sprintf("/api/v1/x/core.comments/elements/%d/comments", inv.ID)
	admin.must("POST", cpath, map[string]any{"body": "This is top secret."}, nil, 422)
	admin.must("POST", cpath, map[string]any{"body": iban}, nil, 409)
	admin.must("POST", cpath, map[string]any{"body": iban, "accept_warnings": true}, nil, 201)
	admin.must("POST", cpath, map[string]any{"body": "Fine."}, nil, 201)

	// switched off: not asked
	admin.must("PUT", "/api/v1/admin/plugins/sdk/example.hello/policies", map[string]any{"policies": map[string]any{"no-secrets": map[string]bool{"off": true}}}, nil, 200)
	var off elem
	writer.must("POST", "/api/v1/elements", page("Old note", "top secret, but the policy is off"), &off, 201)
	admin.must("PUT", "/api/v1/admin/plugins/sdk/example.hello/policies", map[string]any{"policies": map[string]any{"no-secrets": map[string]bool{}}}, nil, 200)

	// the plugin stopped: refused by default, allowed when the administration chose so
	e.app.Instance.SDK.Stop()
	st, out = writer.rawJSON("POST", "/api/v1/elements", page("Harmless", "nothing to see"))
	if st != 422 || findings(out)[0]["failed"] != true {
		t.Fatalf("a policy that does not answer: %d %v", st, out)
	}
	admin.must("PUT", "/api/v1/admin/plugins/sdk/example.hello/policies", map[string]any{"policies": map[string]any{"no-secrets": map[string]bool{"allow_on_failure": true}}}, nil, 200)
	writer.must("POST", "/api/v1/elements", page("Harmless", "nothing to see"), nil, 201)
}

// TestSDKContentPoliciesNeedGrant: a plugin whose grant content.inspect is
// not confirmed gets no content: its policies are not listed and not
// asked, so "top secret" is saved.
func TestSDKContentPoliciesNeedGrant(t *testing.T) {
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
	var pol struct {
		Policies []map[string]any `json:"policies"`
	}
	admin.must("GET", "/api/v1/admin/plugins/sdk/example.hello/policies", nil, &pol, 200)
	if len(pol.Policies) != 0 {
		t.Fatalf("policies without the grant: %+v", pol.Policies)
	}
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Unchecked"}}, &c, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Plan",
		"body": htmlBody("<p>This plan is top secret.</p>")}, nil, 201)
}
