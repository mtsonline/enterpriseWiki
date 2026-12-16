package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/plugins/content_forms"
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

// TestSDKPolicyProperties: a content policy sets a property it declares
// (sets_properties) only where the administration lets it: over what the
// person entered, noted for the person and in the audit log; a property
// not defined for the page is skipped without stopping the save.
func TestSDKPolicyProperties(t *testing.T) {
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

	var pol struct {
		Policies []struct {
			Name           string            `json:"name"`
			SetsProperties []string          `json:"sets_properties"`
			Properties     map[string]string `json:"properties"`
		} `json:"policies"`
	}
	const path = "/api/v1/admin/plugins/sdk/example.hello/policies"
	admin.must("GET", path, nil, &pol, 200)
	if len(pol.Policies) != 1 || len(pol.Policies[0].SetsProperties) != 1 || pol.Policies[0].SetsProperties[0] != "classification" || len(pol.Policies[0].Properties) != 0 {
		t.Fatalf("policies: %+v", pol.Policies)
	}
	choose := func(mode string, want int) {
		t.Helper()
		admin.must("PUT", path, map[string]any{"policies": map[string]any{"no-secrets": map[string]any{"properties": map[string]string{"classification": mode}}}}, nil, want)
	}
	admin.must("PUT", path, map[string]any{"policies": map[string]any{"no-secrets": map[string]any{"properties": map[string]string{"other": "change"}}}}, nil, 400)
	choose("anything", 400)

	var c, bare cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Invoices"}}, &c, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Notes"}}, &bare, 201)
	admin.must("POST", "/api/v1/x/core.properties/defs", map[string]any{"category_id": c.ID, "key": "classification", "type": "text",
		"labels": map[string]string{"en": "Classification", "de": "Vertraulichkeit"}}, nil, 201)
	iban := "<p>Pay to DE89 3704 0044 0532 0130 00.</p>"
	type saved struct {
		ID               int64 `json:"id"`
		PolicyProperties *struct {
			Changed []struct {
				Key         string            `json:"key"`
				Label       string            `json:"label"`
				Old         any               `json:"old"`
				New         any               `json:"new"`
				Policy      string            `json:"policy"`
				PluginNames map[string]string `json:"plugin_names"`
			} `json:"changed"`
			Skipped []struct {
				Key    string `json:"key"`
				Reason string `json:"reason"`
			} `json:"skipped"`
		} `json:"policy_properties"`
	}
	create := func(category int64, value string) saved {
		t.Helper()
		var s saved
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": category, "type": "core.html", "title": "Invoice", "body": htmlBody(iban),
			"accept_warnings": true, "fields": map[string]any{"core.properties": map[string]any{"values": map[string]string{"classification": value}}}}, &s, 201)
		return s
	}
	value := func(id int64) string {
		t.Helper()
		var v string
		if err := e.app.DB.QueryRow(ctx, `SELECT coalesce((SELECT raw #>> '{}' FROM plugin_prop_values WHERE element_id=$1 AND key='classification' AND block=''), '')`, id).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}

	// not let: the person's value stays, the plugin is not shown the property
	if s := create(c.ID, "public"); value(s.ID) != "public" || s.PolicyProperties != nil {
		t.Fatalf("without the administration's choice: %q %+v", value(s.ID), s.PolicyProperties)
	}
	choose("change", 200)
	// let: the policy's value wins, the person is told, the audit log notes it
	s := create(c.ID, "public")
	if value(s.ID) != "confidential" || s.PolicyProperties == nil || len(s.PolicyProperties.Changed) != 1 {
		t.Fatalf("with the choice: %q %+v", value(s.ID), s.PolicyProperties)
	}
	ch := s.PolicyProperties.Changed[0]
	if ch.Key != "classification" || ch.Label != "Classification" || ch.Old != "public" || ch.New != "confidential" || ch.Policy != "no-secrets" || ch.PluginNames["en"] == "" {
		t.Fatalf("the change told: %+v", ch)
	}
	var audited int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action='content.policy_properties' AND entity_id=$1`, s.ID).Scan(&audited); err != nil {
		t.Fatal(err)
	}
	if audited != 1 {
		t.Fatalf("audit entries: %d", audited)
	}
	// saved again with another value: the policy sets it again
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", s.ID), map[string]any{"lang": "en", "title": "Invoice", "body": htmlBody(iban), "accept_warnings": true,
		"fields": map[string]any{"core.properties": map[string]any{"values": map[string]string{"classification": "public"}}}}, nil, 200)
	if v := value(s.ID); v != "confidential" {
		t.Fatalf("after another save: %q", v)
	}
	// changing only the properties keeps the policy's value too, and tells it
	var props struct {
		PolicyProperties *struct {
			Changed []struct {
				Old any `json:"old"`
				New any `json:"new"`
			} `json:"changed"`
		} `json:"policy_properties"`
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/x/core.properties/elements/%d", s.ID), map[string]any{"values": map[string]string{"classification": "public"}}, &props, 200)
	if v := value(s.ID); v != "confidential" || props.PolicyProperties == nil || len(props.PolicyProperties.Changed) != 1 || props.PolicyProperties.Changed[0].Old != "public" {
		t.Fatalf("changing only the properties: %q %+v", v, props.PolicyProperties)
	}
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action='content.policy_properties' AND entity_id=$1`, s.ID).Scan(&audited); err != nil {
		t.Fatal(err)
	}
	if audited != 3 {
		t.Fatalf("audit entries after the changes: %d", audited)
	}
	// without an IBAN the policy sets nothing: the person decides
	admin.must("PUT", fmt.Sprintf("/api/v1/elements/%d", s.ID), map[string]any{"lang": "en", "title": "Invoice", "body": htmlBody("<p>Paid.</p>"),
		"fields": map[string]any{"core.properties": map[string]any{"values": map[string]string{"classification": "public"}}}}, nil, 200)
	if v := value(s.ID); v != "public" {
		t.Fatalf("without an IBAN: %q", v)
	}
	// not defined for the page: skipped and told, the page is saved
	var b saved
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": bare.ID, "type": "core.html", "title": "Invoice", "body": htmlBody(iban),
		"accept_warnings": true}, &b, 201)
	if b.PolicyProperties == nil || len(b.PolicyProperties.Skipped) != 1 || b.PolicyProperties.Skipped[0].Reason != "missing" || value(b.ID) != "" {
		t.Fatalf("not defined: %+v", b.PolicyProperties)
	}
	// let define it: the property is defined in the category of the page,
	// in the name of the plugin, and set
	choose("create", 200)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": bare.ID, "type": "core.html", "title": "Invoice 2", "body": htmlBody(iban),
		"accept_warnings": true}, &b, 201)
	var defined, viaPlugin int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM plugin_prop_defs WHERE category_id=$1 AND key='classification' AND type='text'`, bare.ID).Scan(&defined); err != nil {
		t.Fatal(err)
	}
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action='properties.define' AND via='plugin:example.hello'`).Scan(&viaPlugin); err != nil {
		t.Fatal(err)
	}
	if defined != 1 || viaPlugin != 1 || value(b.ID) != "confidential" || b.PolicyProperties == nil || len(b.PolicyProperties.Changed) != 1 {
		t.Fatalf("defined by the policy: %d %d %q %+v", defined, viaPlugin, value(b.ID), b.PolicyProperties)
	}
}

// TestSDKContentKinds: content a plugin keeps itself (the note of
// example.hello, manifest: content_kinds) is checked by the content
// policies before the plugin keeps it: a refusal keeps nothing, a warning
// passes only when accepted, an administrator overrides a refusal with a
// reason; both are in the audit log. The administration sees the kinds.
func TestSDKContentKinds(t *testing.T) {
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

	var list struct {
		Plugins []struct {
			ID           string   `json:"id"`
			ContentKinds []string `json:"content_kinds"`
		} `json:"plugins"`
	}
	admin.must("GET", "/api/v1/admin/plugins/sdk", nil, &list, 200)
	if len(list.Plugins) != 1 || len(list.Plugins[0].ContentKinds) != 1 || list.Plugins[0].ContentKinds[0] != "example.hello.note" {
		t.Fatalf("content kinds: %+v", list.Plugins)
	}
	const path = "/api/v1/x/example.hello/note"
	note := func() string {
		var n struct {
			Note string `json:"note"`
		}
		admin.must("PUT", path, map[string]any{"text": "Plain."}, &n, 200)
		return n.Note
	}
	audit := func(action string) int {
		var n int
		if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action=$1 AND entity_type='example.hello.note'`, action).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if note() != "Plain." {
		t.Fatal("a plain note is kept")
	}
	// refused: nothing kept; overridden by an administrator with a reason
	admin.must("PUT", path, map[string]any{"text": "top secret"}, nil, 422)
	var kept struct {
		Note string `json:"note"`
	}
	admin.must("PATCH", path, map[string]any{"text": ""}, &kept, 200)
	if kept.Note != "Plain." {
		t.Fatalf("kept although refused: %q", kept.Note)
	}
	admin.must("PUT", path, map[string]any{"text": "top secret", "override_policy": "short"}, nil, 400) // a reason of 10 characters at least
	admin.must("PUT", path, map[string]any{"text": "top secret", "override_policy": "Approved for the test run."}, nil, 200)
	if n := audit("content.policy_overridden"); n != 1 {
		t.Fatalf("overrides in the audit log: %d", n)
	}
	// warned: kept only when accepted
	iban := "Pay to DE89 3704 0044 0532 0130 00."
	admin.must("PUT", path, map[string]any{"text": iban}, nil, 409)
	admin.must("PUT", path, map[string]any{"text": iban, "accept_warnings": true}, nil, 200)
	if n := audit("content.policy_warning_accepted"); n != 1 {
		t.Fatalf("accepted warnings in the audit log: %d", n)
	}
}

// TestFormPolicies: the answers to a form are checked by the content
// policies before anything is stored (core plugin content.forms): a
// refusal stores nothing, a warning stores only when the person sends
// again accepting it (noted in the audit log). Guests too.
func TestFormPolicies(t *testing.T) {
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
	guest := e.client()

	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Contact"}, "rules": []map[string]any{
		{"subject_type": "guest", "permissions": 1}}}, &c, 201)
	var form elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "content.forms", "title": "Contact", "body": map[string]any{
		"fields": []map[string]any{{"id": "msg", "type": "textarea", "label": "Message", "required": true}}, "targets": map[string]any{"store": true}}}, &form, 201)
	old := content_forms.MinAge
	content_forms.MinAge = 0
	t.Cleanup(func() { content_forms.MinAge = old })
	submit := func(msg string, accept bool) (int, string) {
		t.Helper()
		var st struct {
			Token string `json:"token"`
		}
		guest.must("GET", fmt.Sprintf("/api/v1/x/content.forms/elements/%d/start", form.ID), nil, &st, 200)
		return guest.submitForm(t, form.ID, map[string]any{"token": st.Token, "values": map[string]any{"msg": msg}, "accept_warnings": accept}, nil)
	}
	stored := func() int {
		var n int
		if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM plugin_form_submissions WHERE element_id=$1`, form.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if code, body := submit("Hello.", false); code != 201 || stored() != 1 {
		t.Fatalf("a plain message: %d %s", code, body)
	}
	if code, body := submit("This is top secret.", true); code != 422 || !strings.Contains(body, "policy_refused") || stored() != 1 {
		t.Fatalf("refused: %d %s", code, body)
	}
	iban := "Pay to DE89 3704 0044 0532 0130 00."
	if code, body := submit(iban, false); code != 409 || !strings.Contains(body, "policy_warning") || stored() != 1 {
		t.Fatalf("warned: %d %s", code, body)
	}
	if code, body := submit(iban, true); code != 201 || stored() != 2 {
		t.Fatalf("accepted: %d %s", code, body)
	}
	var audited int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action='content.policy_warning_accepted' AND entity_type='form_submission'`).Scan(&audited); err != nil {
		t.Fatal(err)
	}
	if audited != 1 {
		t.Fatalf("audit entries: %d", audited)
	}
}

// TestEventNotePolicies: the note of a registration for an event
// is checked by the content policies (core plugin content.events): a
// refusal registers nobody, a warning only when accepted.
func TestEventNotePolicies(t *testing.T) {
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
	var team cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Team"}}, &team, 201)
	var calEl elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": team.ID, "type": "content.events", "title": "Courses", "body": map[string]any{"view": "list"}}, &calEl, 201)
	start := time.Now().Add(72 * time.Hour).Truncate(time.Hour)
	var ev struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", fmt.Sprintf("/api/v1/x/content.events/calendars/%d/events", calEl.ID), map[string]any{"title": "Yoga", "starts_at": start, "ends_at": start.Add(time.Hour),
		"tz": "UTC", "registration": true}, &ev, 201)
	reg := fmt.Sprintf("/api/v1/x/content.events/events/%d/registrations", ev.ID)
	date := start.UTC().Format("2006-01-02")
	registered := func() int {
		var n int
		if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM plugin_event_registrations WHERE event_id=$1 AND status='registered'`, ev.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	admin.must("POST", reg, map[string]any{"occurrence": date, "note": "top secret", "accept_warnings": true}, nil, 422)
	iban := "Refund to DE89 3704 0044 0532 0130 00."
	admin.must("POST", reg, map[string]any{"occurrence": date, "note": iban}, nil, 409)
	if n := registered(); n != 0 {
		t.Fatalf("registered although stopped: %d", n)
	}
	admin.must("POST", reg, map[string]any{"occurrence": date, "note": iban, "accept_warnings": true}, nil, 200)
	if n := registered(); n != 1 {
		t.Fatalf("registered: %d", n)
	}
}
