package server_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKPersonEvents (plan of the plugin account, step 3): a plugin with
// the confirmed grant users.read gets core.person.* (only the id of the
// account, once per change); without the grant the manifest is refused;
// accounts of plugins cause none. As for webhooks, a change of a person
// who is gone already when the changes are read only comes as deleted.
func TestSDKPersonEvents(t *testing.T) {
	raw, err := os.ReadFile("../../sdk/examples/hello/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	manifest := filepath.Join(dir, "plugin.yaml")
	// the example's lists of events and grants get the people's events and
	// the grant for them
	grant := "\ngrants:\n  - key: users.read\n    reason:\n      text: {en: Greets new people., de: Begrüßt neue Personen.}\n"
	for _, r := range [][2]string{{"\nevents:\n", "\nevents:\n  - type: core.person.*\n"}, {"\ngrants:\n", grant}} {
		if !bytes.Contains(raw, []byte(r[0])) {
			t.Fatalf("the example manifest has no %q", r[0])
		}
		raw = bytes.Replace(raw, []byte(r[0]), []byte(r[1]), 1)
	}
	if err := os.WriteFile(manifest, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	copyHelloTexts(t, dir)
	program := filepath.Join(dir, "hello")
	if err := os.WriteFile(program, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{
			{Program: program, Manifest: manifest, Grants: []string{"users.read"}},
		}
	})
	ctx := context.Background()
	for _, p := range e.app.Instance.SDK.List() {
		if p.ID == "example.hello" && p.Error != "" {
			t.Fatalf("the plugin: %s", p.Error)
		}
	}
	run := func() {
		t.Helper()
		if err := e.app.Workers.RunOnce(ctx, "identity.events"); err != nil {
			t.Fatal(err)
		}
	}
	run() // the site starts after the existing changes
	admin := e.client()
	admin.login("admin", adminPW)
	var u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "greeted", "password": "Greeted-Passw0rd!", "display_name": "Greeted"}, &u, 201)
	if _, err := e.app.DB.Exec(ctx, `INSERT INTO users (username, provider, subject, display_name, disabled, kind) VALUES ('example.other', 'plugin', 'example.other', 'example.other', true, 'plugin')`); err != nil {
		t.Fatal(err)
	}
	run()
	admin.must("PUT", "/api/v1/admin/users/"+itoa(u.ID), map[string]any{"disabled": true}, nil, 200)
	run()
	admin.must("DELETE", "/api/v1/admin/users/"+itoa(u.ID), nil, nil, 204)
	run()
	rows, err := e.app.Instance.Shared.Query(ctx, `SELECT type, object_kind, object_id, site FROM sdk_events WHERE plugin_id = 'example.hello' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var typ, kind, site string
		var id int64
		if err := rows.Scan(&typ, &kind, &id, &site); err != nil {
			t.Fatal(err)
		}
		if kind != "person" || id != u.ID || site != "main" {
			t.Fatalf("event %s about %s %d on %s", typ, kind, id, site)
		}
		got = append(got, typ)
	}
	want := []string{"core.person.created", "core.person.disabled", "core.person.deleted"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("events: %v, want %v", got, want)
	}
}
