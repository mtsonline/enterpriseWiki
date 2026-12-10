package server_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/mtsonline/enterprisewiki/internal/auth"
)

// TestPluginAccount: the account of an SDK plugin (decision of the project
// owner, 09.12.2026) is created once, stays disabled, never signs in, is
// no principal, appears in no list of people and no count, sends no
// user.* events, cannot be changed in the administration, and the
// database refuses it every group, role, key, session, address and rule.
func TestPluginAccount(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	var before map[string]any
	admin.must("GET", "/api/v1/admin/status", nil, &before, 200)
	var changes int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM identity_changes`).Scan(&changes); err != nil {
		t.Fatal(err)
	}

	id, err := auth.PluginAccount(ctx, e.app.DB, "example.account")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := auth.PluginAccount(ctx, e.app.DB, "example.account"); err != nil || again != id {
		t.Fatalf("created twice: %d %d %v", id, again, err)
	}
	var disabled bool
	var kind, handle string
	if err := e.app.DB.QueryRow(ctx, `SELECT disabled, kind, username || '@' || provider FROM users WHERE id=$1`, id).Scan(&disabled, &kind, &handle); err != nil ||
		!disabled || kind != "plugin" || handle != "example.account@plugin" {
		t.Fatalf("the account: disabled %v, kind %q, %q, %v", disabled, kind, handle, err)
	}
	var n int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM identity_changes`).Scan(&n); err != nil || n != changes {
		t.Fatalf("user.* events for a plugin's account: %d → %d %v", changes, n, err)
	}

	// the database refuses it everything that gives abilities or a way in
	var group, role, category int64
	if err := e.app.DB.QueryRow(ctx, `INSERT INTO groups(name) VALUES ('plugin-account-test') RETURNING id`).Scan(&group); err != nil {
		t.Fatal(err)
	}
	if err := e.app.DB.QueryRow(ctx, `SELECT (SELECT id FROM roles ORDER BY is_admin DESC, id LIMIT 1), (SELECT id FROM categories ORDER BY id DESC LIMIT 1)`).Scan(&role, &category); err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct {
		what, sql string
		args      []any
	}{
		{"group", `INSERT INTO user_groups(user_id, group_id) VALUES ($1, $2)`, []any{id, group}},
		{"role", `INSERT INTO user_roles(user_id, role_id) VALUES ($1, $2)`, []any{id, role}},
		{"instance administration", `INSERT INTO instance_admins(user_id) VALUES ($1)`, []any{id}},
		{"session", `INSERT INTO sessions(token_hash, user_id, expires_at) VALUES ('\x01', $1, now() + interval '1 hour')`, []any{id}},
		{"API key", `INSERT INTO api_keys(user_id, name, prefix, token_hash, permissions, expires_at) VALUES ($1, 'k', 'p', '\x02', 1, now() + interval '1 day')`, []any{id}},
		{"e-mail address", `INSERT INTO user_emails(user_id, email) VALUES ($1, 'plugin@example.com')`, []any{id}},
		{"category rule", `INSERT INTO acl_rules(category_id, subject_type, subject_id, permissions) VALUES ($1, 'user', $2, 1)`, []any{category, id}},
		{"enabled", `UPDATE users SET disabled = false WHERE id = $1`, []any{id}},
		{"password", `UPDATE users SET password_hash = 'x' WHERE id = $1`, []any{id}},
		{"a person with the provider plugin", `INSERT INTO users(username, provider, subject) VALUES ('someone', 'plugin', 'someone')`, nil},
	} {
		var pe *pgconn.PgError
		if _, err := e.app.DB.Exec(ctx, q.sql, q.args...); !errors.As(err, &pe) || pe.Code != "23514" {
			t.Errorf("%s for a plugin's account: %v", q.what, err)
		}
	}
	// rules for others stay possible
	if _, err := e.app.DB.Exec(ctx, `INSERT INTO acl_rules(category_id, subject_type, subject_id, permissions) VALUES ($1, 'group', $2, 1)`, category, group); err != nil {
		t.Fatalf("a rule for a group: %v", err)
	}

	// never a principal
	if p, err := e.app.Auth.LoadPrincipal(ctx, id); err == nil {
		t.Fatalf("loaded as a principal: %+v", p)
	}
	if ps, err := e.app.Auth.LoadGrantorsQ(ctx, e.app.DB, []int64{id}); err != nil || len(ps) != 0 {
		t.Fatalf("loaded as a grantor: %v %v", ps, err)
	}
	// in no list or count of people
	var list []map[string]any
	admin.must("GET", "/api/v1/admin/users?q=example.account", nil, &list, 200)
	if len(list) != 0 {
		t.Fatalf("in the list of users: %v", list)
	}
	var found []map[string]any
	admin.must("GET", "/api/v1/users/lookup?q=example.acc", nil, &found, 200)
	if len(found) != 0 {
		t.Fatalf("found as a person: %v", found)
	}
	var after map[string]any
	admin.must("GET", "/api/v1/admin/status", nil, &after, 200)
	if fmt.Sprint(before["users"]) != fmt.Sprint(after["users"]) {
		t.Fatalf("counted as a person: %v → %v", before["users"], after["users"])
	}
	// the administration does not change or delete it
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", id), map[string]any{"display_name": "Mine now"}, nil, 409)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", id), map[string]any{"disabled": false}, nil, 409)
	admin.must("DELETE", fmt.Sprintf("/api/v1/admin/users/%d", id), nil, nil, 409)

	if err := auth.DeletePluginAccount(ctx, e.app.DB, "example.account"); err != nil {
		t.Fatal(err)
	}
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM users WHERE id=$1`, id).Scan(&n); err != nil || n != 0 {
		t.Fatalf("deleted: %d %v", n, err)
	}
}
