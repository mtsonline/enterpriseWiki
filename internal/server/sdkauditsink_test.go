package server_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestSDKAuditSink: a plugin with audit_sink and the confirmed grant
// audit.export receives the new entries of the audit log in order; an
// entry it did not store is sent again, the error shown until then; the
// administration sees the state. Without the confirmed grant it receives
// nothing and is not listed.
func TestSDKAuditSink(t *testing.T) {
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
	type sinkState struct {
		Plugin    string `json:"plugin"`
		LastID    int64  `json:"last_id"`
		LastError string `json:"last_error"`
		Errors    int    `json:"errors"`
		Pending   int64  `json:"pending"`
	}
	type status struct {
		AuditEntries    int64  `json:"audit_entries"`
		AuditLastID     int64  `json:"audit_last_id"`
		AuditLastAction string `json:"audit_last_action"`
	}

	t.Run("nogrant", func(t *testing.T) {
		e := setupWith(t, func(c *config.Config) {
			c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest}}
		})
		t.Cleanup(e.app.Instance.SDK.Stop)
		admin := e.client()
		admin.login("admin", adminPW)
		if err := audit.Log(ctx, e.app.DB, "example.one", "test", 0, nil, nil); err != nil {
			t.Fatal(err)
		}
		if err := e.app.Workers.RunOnce(ctx, "audit.plugins"); err != nil {
			t.Fatal(err)
		}
		var s struct {
			Sinks []sinkState `json:"plugin_sinks"`
		}
		admin.must("GET", "/api/v1/admin/audit/settings", nil, &s, 200)
		var st status
		waitFor(t, "the plugin runs", func() bool { return admin.do("GET", "/api/v1/x/example.hello/greeting", nil, &st) == 200 })
		if len(s.Sinks) != 0 || st.AuditEntries != 0 {
			t.Fatalf("without the grant: %+v %+v", s.Sinks, st)
		}
	})

	e := setupWith(t, func(c *config.Config) {
		c.Plugins.SDKDev = []config.SDKDevPlugin{{Program: program, Manifest: manifest, Grants: []string{"audit.export"}}}
	})
	t.Cleanup(e.app.Instance.SDK.Stop)
	admin := e.client()
	admin.login("admin", adminPW)
	run := func() {
		t.Helper()
		if err := e.app.Workers.RunOnce(ctx, "audit.plugins"); err != nil {
			t.Fatal(err)
		}
	}
	logged := func(action string) int64 {
		t.Helper()
		if err := audit.Log(ctx, e.app.DB, action, "test", 0, nil, map[string]string{"x": "y"}); err != nil {
			t.Fatal(err)
		}
		var id int64
		if err := e.app.DB.QueryRow(ctx, `SELECT max(id) FROM audit_log WHERE action = $1`, action).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	sink := func() sinkState {
		t.Helper()
		var s struct {
			Sinks []sinkState `json:"plugin_sinks"`
		}
		admin.must("GET", "/api/v1/admin/audit/settings", nil, &s, 200)
		if len(s.Sinks) != 1 || s.Sinks[0].Plugin != "example.hello" {
			t.Fatalf("plugins that receive the audit log: %+v", s.Sinks)
		}
		return s.Sinks[0]
	}
	plugin := func() status {
		t.Helper()
		var st status
		admin.must("GET", "/api/v1/x/example.hello/greeting", nil, &st, 200)
		return st
	}

	// entries are sent once every older transaction of the database server
	// has ended (internal/audit/cursor.go): each step runs until it is done
	flush := func() {
		t.Helper()
		waitFor(t, "nothing pending", func() bool { run(); return sink().Pending == 0 })
	}
	// the first run takes its place: what was written before is not sent
	run()
	flush()
	before := plugin().AuditEntries
	logged("example.one")
	two := logged("example.two")
	waitFor(t, "two entries at the plugin", func() bool { run(); return plugin().AuditLastID == two })
	if st := plugin(); st.AuditEntries-before < 2 || st.AuditLastAction != "example.two" {
		t.Fatalf("after two entries: %+v", st)
	}
	if s := sink(); s.LastID != two || s.LastError != "" {
		t.Fatalf("state: %+v", s)
	}
	// refused once: the place stays, the error is shown, the next run sends it again
	flush()
	refused := logged("example.refuse-audit")
	waitFor(t, "the refusal", func() bool { run(); return sink().Errors == 1 })
	if s := sink(); s.LastID == refused || s.LastError == "" || s.Pending < 1 {
		t.Fatalf("refused once: %+v (refused id %d)", s, refused)
	}
	waitFor(t, "sent again", func() bool { run(); return plugin().AuditLastID == refused })
	if s := sink(); s.LastID != refused || s.Errors != 0 || s.LastError != "" {
		t.Fatalf("after sending again: %+v", s)
	}
}
