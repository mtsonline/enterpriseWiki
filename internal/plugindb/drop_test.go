package plugindb

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestDumpDrop: the backup of a plugin's database holds its tables and
// rows (written as the plugin's role); then the database, both roles and
// the record go, and deleting again changes nothing.
func TestDumpDrop(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	acct := e.account(t, DefaultLimits())
	if _, err := Migrate(ctx, e.url, acct, []Migration{{Version: 1, Name: "0001_notes.sql", Sum: "x",
		SQL: "CREATE TABLE notes (id bigint PRIMARY KEY, text text); INSERT INTO notes VALUES (1, 'kept in the backup');"}}, nil); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(t.TempDir(), "backup")
	files, err := Dump(ctx, e.pool, e.url, acct.PluginID, base)
	if errors.Is(err, ErrNoPgDump) {
		t.Skip("pg_dump is not installed")
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("backup files: %v", files)
	}
	for _, f := range files {
		if st, err := os.Stat(f); err != nil || st.Size() == 0 || st.Mode().Perm() != 0o600 {
			t.Fatalf("backup %s: %v %v", f, st, err)
		}
	}
	file := files[0]
	if restore, err := exec.LookPath("pg_restore"); err == nil {
		out, err := exec.Command(restore, "--data-only", "--file", "-", file).CombinedOutput() // #nosec G204 -- a test's own file
		if err != nil || !strings.Contains(string(out), "kept in the backup") {
			t.Fatalf("the backup does not hold the row: %v\n%s", err, out)
		}
	}
	if err := Drop(ctx, e.pool, acct.PluginID); err != nil {
		t.Fatal(err)
	}
	var dbs, roles, records int
	if err := e.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM pg_database WHERE datname=$1), (SELECT count(*) FROM pg_roles WHERE rolname IN ($1, $2)),
		(SELECT count(*) FROM sdk_plugin_db WHERE plugin_id=$3)`, acct.Role, outboxRoleName(acct.Role), acct.PluginID).Scan(&dbs, &roles, &records); err != nil {
		t.Fatal(err)
	}
	if dbs+roles+records != 0 {
		t.Fatalf("left behind: %d databases, %d roles, %d records", dbs, roles, records)
	}
	if err := Drop(ctx, e.pool, acct.PluginID); err != nil {
		t.Fatalf("deleting again: %v", err)
	}
	if _, err := Dump(ctx, e.pool, e.url, acct.PluginID, base); !errors.Is(err, ErrNoDatabase) {
		t.Fatalf("a backup without a database: %v", err)
	}
}
