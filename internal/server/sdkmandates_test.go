package server_test

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKMandates: a plugin acts later for a person only with a mandate
// the person gave in a call of their own; using it gives a call of that
// person (the plugin's own account cannot act for anyone otherwise), only
// for the same purpose, as often as allowed, before its end, while the
// person is active and the mandate not revoked. The person sees and
// revokes their mandates, the administration those of a plugin; all of it
// is audited.
func TestSDKMandates(t *testing.T) {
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
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: []string{"mandates.use"}}}
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)
	var alice, bob idResp
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "alice", "password": "Alice-Passw0rd!x", "display_name": "Alice"}, &alice, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "bob", "password": "Bob-Passw0rd!x", "display_name": "Bob"}, &bob, 201)
	a := e.client()
	a.login("alice", "Alice-Passw0rd!x")
	b := e.client()
	b.login("bob", "Bob-Passw0rd!x")

	var m struct {
		ID       string `json:"id"`
		UsesLeft int    `json:"uses_left"`
	}
	// limits of a mandate
	a.must("POST", "/api/v1/x/example.hello/mandates", map[string]any{"uses": 101}, nil, 400)
	a.must("POST", "/api/v1/x/example.hello/mandates", map[string]any{"minutes": -5}, nil, 400)
	a.must("POST", "/api/v1/x/example.hello/mandates", map[string]any{"minutes": 91 * 24 * 60}, nil, 400)
	// only from a call of the person, never with the plugin's own account
	a.must("POST", "/api/v1/x/example.hello/mandates", map[string]any{"own": true}, nil, 400)
	// at most core.plugins.sdk_mandates_per_person open ones
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.plugins.sdk_mandates_per_person": 1}}, nil, 200)
	a.must("POST", "/api/v1/x/example.hello/mandates", map[string]any{"uses": 2}, &m, 201)
	a.must("POST", "/api/v1/x/example.hello/mandates", map[string]any{"uses": 2}, nil, 429)
	admin.must("PUT", "/api/v1/admin/limits", map[string]any{"values": map[string]any{"core.plugins.sdk_mandates_per_person": 100}}, nil, 200)
	if m.ID == "" || m.UsesLeft != 2 {
		t.Fatalf("the mandate: %+v", m)
	}
	var used struct {
		Person   string `json:"person"`
		UsesLeft int    `json:"uses_left"`
	}
	use := func(c *client, id, purpose string, want int) {
		t.Helper()
		c.must("POST", "/api/v1/x/example.hello/mandates/"+id+"/use", map[string]string{"purpose": purpose}, &used, want)
	}
	// only for the same purpose
	use(b, m.ID, "hello:other", 404)
	// used by the plugin (here in bob's request, as a job would without
	// any): a call of alice, whoever triggers the job
	use(b, m.ID, "hello:greet", 200)
	if used.Person != "alice" || used.UsesLeft != 1 {
		t.Fatalf("the first use: %+v", used)
	}
	use(b, m.ID, "hello:greet", 200)
	use(b, m.ID, "hello:greet", 404) // used up

	// the person sees the open ones and revokes them
	var mine []struct {
		ID     string            `json:"id"`
		Plugin string            `json:"plugin"`
		Label  map[string]string `json:"label"`
	}
	a.must("POST", "/api/v1/x/example.hello/mandates", map[string]any{"uses": 5}, &m, 201)
	a.must("GET", "/api/v1/me/mandates", nil, &mine, 200)
	if len(mine) != 1 || mine[0].ID != m.ID || mine[0].Plugin != "example.hello" || mine[0].Label["en"] != "Greet later in your name" {
		t.Fatalf("alice's mandates: %+v", mine)
	}
	b.must("GET", "/api/v1/me/mandates", nil, &mine, 200)
	if len(mine) != 0 {
		t.Fatalf("bob sees mandates of others: %+v", mine)
	}
	b.must("DELETE", "/api/v1/me/mandates/"+m.ID, nil, nil, 404)
	// a key never revokes a mandate (it could be the plugin's)
	var key struct {
		Token string `json:"token"`
	}
	a.must("POST", "/api/v1/me/api-keys", map[string]any{"name": "k", "permissions": 3}, &key, 201)
	kc := e.client()
	kc.token, kc.csrf = key.Token, false
	if code := kc.do("DELETE", "/api/v1/me/mandates/"+m.ID, nil, nil); code != 403 {
		t.Fatalf("a key revoked a mandate: %d", code)
	}
	a.must("DELETE", "/api/v1/me/mandates/"+m.ID, nil, nil, 204)
	use(b, m.ID, "hello:greet", 404)

	// the administration lists and revokes those of a plugin
	a.must("POST", "/api/v1/x/example.hello/mandates", map[string]any{"uses": 5}, &m, 201)
	b.must("GET", "/api/v1/admin/plugins/sdk/example.hello/mandates", nil, nil, 403)
	admin.must("GET", "/api/v1/admin/plugins/sdk/example.hello/mandates", nil, &mine, 200)
	if len(mine) != 1 || mine[0].ID != m.ID {
		t.Fatalf("the plugin's mandates: %+v", mine)
	}
	admin.must("DELETE", "/api/v1/admin/mandates/"+m.ID, nil, nil, 204)
	use(b, m.ID, "hello:greet", 404)

	// the plugin revokes its own
	a.must("POST", "/api/v1/x/example.hello/mandates", map[string]any{"uses": 5}, &m, 201)
	b.must("DELETE", "/api/v1/x/example.hello/mandates/"+m.ID, nil, nil, 204)
	use(b, m.ID, "hello:greet", 404)

	// a disabled person gives no call
	a.must("POST", "/api/v1/x/example.hello/mandates", map[string]any{"uses": 5}, &m, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", alice.ID), map[string]any{"disabled": true}, nil, 200)
	use(b, m.ID, "hello:greet", 404)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", alice.ID), map[string]any{"disabled": false}, nil, 200)
	use(b, m.ID, "hello:greet", 200)

	// a mandate belongs to its site: on another site there is none
	b.must("POST", "/api/v1/x/example.hello/mandates/"+m.ID+"/use", map[string]string{"site": "other"}, nil, 404)

	// everything is in the audit log
	for action, want := range map[string]int{"plugin.mandate.create": 5, "plugin.mandate.use": 3, "plugin.mandate.revoke": 3} {
		var n int
		if err := e.app.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action = $1`, action).Scan(&n); err != nil || n != want {
			t.Errorf("%s: %d entries, want %d (%v)", action, n, want, err)
		}
	}
}
