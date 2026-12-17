package server_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKSourceKeep: lists from a source are kept only when the
// administration switches it on for the plugin, and only for the person who
// read them. Until new data is there (0): the kept list is shown at once
// with its date and read again on request (fresh=1); for a time: shown
// without asking the plugin. The kept lists go with the person's last
// session, with their connection of the plugin, when keeping is switched
// off and when they expire; a person keeps at most the limit, the oldest
// go first.
func TestSDKSourceKeep(t *testing.T) {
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
		if c.Limits == nil {
			c.Limits = map[string]int64{}
		}
		c.Limits["core.plugins.sdk_source_kept_lists"] = 10
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	const path = "/api/v1/admin/plugins/sdk/example.hello/source-keep"
	type keepView struct {
		On      bool  `json:"on"`
		Seconds int64 `json:"seconds"`
		Kinds   []struct {
			Name string `json:"name"`
		} `json:"kinds"`
	}
	var kv keepView
	admin.must("GET", path, nil, &kv, 200)
	if kv.On || len(kv.Kinds) != 1 || kv.Kinds[0].Name != "greetings" {
		t.Fatalf("not kept by default: %+v", kv)
	}
	admin.must("PUT", path, map[string]any{"on": true, "seconds": -1}, nil, 400)
	admin.must("PUT", path, map[string]any{"on": true, "seconds": 0}, &kv, 200)

	var bob struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "bob", "password": "Passw0rd!Passw0rd", "display_name": "Bob", "email": "bob@example.com"}, &bob, 201)
	var open cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": bob.ID, "preset": "reader"}, nil, 201)
	greetings := int64(0)
	greet := func(title, text string) {
		t.Helper()
		var d struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/drafts", map[string]any{"category_id": open.ID, "type": "core.html", "title": title, "body": htmlBody("<p>x</p>")}, &d, 201)
		admin.must("POST", fmt.Sprintf("/api/v1/drafts/%d/publish", d.ID), map[string]any{"options": map[string]any{"example.hello.greet-readers": map[string]string{"text": text}}}, nil, 200)
		greetings++
		waitFor(t, "the greeting at the plugin", func() bool {
			var g struct {
				Greetings int64 `json:"greetings"`
			}
			admin.must("GET", "/api/v1/x/example.hello/greeting", nil, &g, 200)
			return g.Greetings == greetings
		})
	}
	greet("Alpha page", "Hello")
	var hub elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Hub",
		"body": htmlBody(`<div data-macro="example.hello.greetings" data-params='{"texts":"true"}'></div>`)}, &hub, 201)
	reader := e.client()
	reader.login("bob", "Passw0rd!Passw0rd")
	block := func(c *client, fresh bool) string {
		t.Helper()
		q := ""
		if fresh {
			q = "&fresh=1"
		}
		var frag struct {
			HTML string `json:"html"`
		}
		c.must("GET", fmt.Sprintf("/api/v1/elements/%d/macro/1?lang=en%s", hub.ID, q), nil, &frag, 200)
		return frag.HTML
	}
	kept := func(user int64) int {
		t.Helper()
		var n int
		if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM sdk_source_kept WHERE user_id = $1`, user).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	var adminID int64
	if err := e.app.DB.QueryRow(ctx, `SELECT id FROM users WHERE username = 'admin'`).Scan(&adminID); err != nil {
		t.Fatal(err)
	}
	// read: shown and kept for bob alone
	if got := block(reader, false); !strings.Contains(got, `data-source-state="loaded"`) || !strings.Contains(got, "Greeting 1: Hello") {
		t.Fatalf("first read: %s", got)
	}
	if kept(bob.ID) != 1 || kept(adminID) != 0 {
		t.Fatalf("kept: bob %d, admin %d", kept(bob.ID), kept(adminID))
	}
	// until new data: the kept list at once, with its date, read again on request
	greet("Beta page", "Welcome")
	got := block(reader, false)
	if !strings.Contains(got, `data-source-state="kept"`) || !strings.Contains(got, `data-source-refresh="1"`) || !strings.Contains(got, "As of") ||
		strings.Contains(got, "Greeting 2") {
		t.Fatalf("kept, before reading again: %s", got)
	}
	if got = block(reader, true); !strings.Contains(got, `data-source-state="loaded"`) || !strings.Contains(got, "Greeting 2: Welcome") {
		t.Fatalf("read again: %s", got)
	}
	if got = block(reader, false); !strings.Contains(got, "Greeting 2: Welcome") || !strings.Contains(got, `data-source-state="kept"`) {
		t.Fatalf("kept after reading again: %s", got)
	}
	// the administration reads its own list, never bob's
	if got = block(admin, false); !strings.Contains(got, `data-source-state="loaded"`) || !strings.Contains(got, "Asked for admin.") || strings.Contains(got, "Asked for bob.") {
		t.Fatalf("the administration: %s", got)
	}
	// for a time: shown without asking the plugin and without reading again
	admin.must("PUT", path, map[string]any{"on": true, "seconds": 3600}, nil, 200)
	block(reader, true)
	greet("Gamma page", "Hi")
	if got = block(reader, false); !strings.Contains(got, `data-source-state="kept"`) || strings.Contains(got, "data-source-refresh") || strings.Contains(got, "Greeting 3") {
		t.Fatalf("kept for a time: %s", got)
	}
	// expired: gone with the cleanup
	if _, err := e.app.DB.Exec(ctx, `UPDATE sdk_source_kept SET expires_at = now() - interval '1 second' WHERE user_id = $1`, bob.ID); err != nil {
		t.Fatal(err)
	}
	if got = block(reader, false); !strings.Contains(got, `data-source-state="loaded"`) || !strings.Contains(got, "Greeting 3: Hi") {
		t.Fatalf("an expired list is not shown: %s", got)
	}
	if _, err := e.app.DB.Exec(ctx, `UPDATE sdk_source_kept SET expires_at = now() - interval '1 second' WHERE user_id = $1`, bob.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.app.Workers.RunOnce(ctx, "plugin.sources.cleanup"); err != nil {
		t.Fatal(err)
	}
	if n := kept(bob.ID); n != 0 {
		t.Fatalf("expired lists after the cleanup: %d", n)
	}
	// at most the limit: the oldest go first
	for i := range 12 {
		key := sha256.Sum256([]byte{byte(i)})
		if _, err := e.app.DB.Exec(ctx, `INSERT INTO sdk_source_kept (visitor, user_id, plugin_id, kind, key, answer, bytes, stored_at, expires_at)
			VALUES ('u:' || $1::bigint, $1, 'example.hello', 'greetings', $2, '\x00', 1, now() - interval '1 hour', now() + interval '1 hour')`, bob.ID, key[:]); err != nil {
			t.Fatal(err)
		}
	}
	block(reader, false)
	var newest int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM sdk_source_kept WHERE user_id = $1 AND stored_at > now() - interval '1 minute'`, bob.ID).Scan(&newest); err != nil {
		t.Fatal(err)
	}
	if n := kept(bob.ID); n != 10 || newest != 1 {
		t.Fatalf("at most 10 lists, the newest kept: %d, newest %d", n, newest)
	}
	// the person's connection of the plugin goes: the kept lists go
	if _, err := e.app.DB.Exec(ctx, `INSERT INTO plugin_connections (plugin_id, name, user_id, access) VALUES ('example.hello', 'test', $1, '\x00')`, bob.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.DB.Exec(ctx, `DELETE FROM plugin_connections WHERE plugin_id = 'example.hello' AND user_id = $1`, bob.ID); err != nil {
		t.Fatal(err)
	}
	if n := kept(bob.ID); n != 0 {
		t.Fatalf("kept after the connection went: %d", n)
	}
	// signing out (the last session): the kept lists go
	block(reader, false)
	if kept(bob.ID) != 1 {
		t.Fatal("not kept again")
	}
	reader.must("POST", "/api/v1/auth/logout", nil, nil, 204)
	if n := kept(bob.ID); n != 0 {
		t.Fatalf("kept after signing out: %d", n)
	}
	// switched off: the kept lists go, nothing is kept
	block(admin, false)
	admin.must("PUT", path, map[string]any{"on": false}, &kv, 200)
	if n := kept(adminID); n != 0 || kv.On {
		t.Fatalf("switched off: %d kept, %+v", n, kv)
	}
	block(admin, false)
	if n := kept(adminID); n != 0 {
		t.Fatalf("kept although switched off: %d", n)
	}
	var audits int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'plugin.sdk.source_keep'`).Scan(&audits); err != nil || audits != 3 {
		t.Fatalf("in the audit log: %d %v", audits, err)
	}
}
