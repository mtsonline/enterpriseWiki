package server_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/db/migrations"
	"github.com/mtsonline/enterprisewiki/internal/privacy"
)

// TestPersonalDataComplete: every column of every table of the core and of
// the core plugins that names a person belongs to a declared kind of
// personal data (or is exempt with a reason), and every declared column
// exists. A new table with a person in it fails here until it is declared
// (plan "Datenschutz-Übersicht").
func TestPersonalDataComplete(t *testing.T) {
	e := setup(t)
	var sql strings.Builder
	for _, fsys := range []fs.FS{migrations.FS, migrations.Shared, migrations.Identity} {
		_ = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(p, ".sql") {
				b, _ := fs.ReadFile(fsys, p)
				sql.Write(b)
				sql.WriteString("\n")
			}
			return nil
		})
	}
	files, _ := filepath.Glob("../../plugins/*/migrations/*.sql")
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		sql.Write(b)
		sql.WriteString("\n")
	}
	found := privacy.PersonColumns(sql.String())
	if len(found) < 50 {
		t.Fatalf("only %d columns found: the scan is broken", len(found))
	}
	reg := e.app.Privacy
	var missing []string
	for _, c := range found {
		if reg.Owner(c) == "" && privacy.Exempt[c] == "" {
			missing = append(missing, c)
		}
	}
	if len(missing) > 0 {
		t.Errorf("columns with a person that belong to no kind of personal data (declare them, privacy.Kind / Host.RegisterPersonalData):\n%s", strings.Join(missing, "\n"))
	}
	// every declared column exists (no stale declaration)
	all := sql.String()
	for _, k := range reg.Kinds() {
		for _, c := range k.Columns {
			table, col, _ := strings.Cut(c, ".")
			if !slices.Contains(found, c) && !(strings.Contains(all, "CREATE TABLE "+table+" (") && strings.Contains(all, "\n    "+col+" ")) {
				t.Errorf("%s declares %s, which no table has", k.Key, c)
			}
		}
	}
}
