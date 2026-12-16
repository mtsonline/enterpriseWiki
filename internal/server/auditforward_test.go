package server_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/audit"
)

// TestAuditForwardLateCommit: an entry whose transaction commits after
// one with a higher id is still forwarded, once, and before it; nothing of
// a transaction still running is forwarded (the place never moves past
// it).
func TestAuditForwardLateCommit(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("PUT", "/api/v1/admin/audit/settings", map[string]any{"log_logins": true,
		"forward": []map[string]any{{"id": "file", "name": "File", "type": "file", "address": "late.jsonl", "enabled": true}}}, nil, 204)
	run := func() {
		t.Helper()
		if err := e.app.Workers.RunOnce(ctx, "audit.forward"); err != nil {
			t.Fatal(err)
		}
	}
	read := func() string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(filepath.Dir(e.app.Config.Path()), "logs", "late.jsonl"))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return string(b)
	}
	run() // the place: from now on
	// the early entry takes its id in a transaction that stays open
	tx, err := e.app.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := audit.Log(ctx, tx, "example.early", "test", 0, nil, nil); err != nil {
		t.Fatal(err)
	}
	// the late entry: a higher id, committed at once
	if err := audit.Log(ctx, e.app.DB, "example.late", "test", 0, nil, nil); err != nil {
		t.Fatal(err)
	}
	run()
	if out := read(); strings.Contains(out, "example.late") || strings.Contains(out, "example.early") {
		t.Fatalf("forwarded while an older transaction runs: %s", out)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "both entries forwarded", func() bool {
		run()
		return strings.Contains(read(), "example.late")
	})
	out := read()
	early, late := strings.Index(out, "example.early"), strings.Index(out, "example.late")
	if early < 0 || late < early || strings.Count(out, "example.early") != 1 || strings.Count(out, "example.late") != 1 {
		t.Fatalf("each once, the early one first: %s", out)
	}
}
