package confluence

import (
	"fmt"
	"os"

	"github.com/mtsonline/enterprisewiki/internal/importfile"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/sqldump"
)

// A dump of the database of the source can stand beside the export: it
// holds what an export of a space does not, the tables of apps above all.
// The export stays the base; the dump only adds what the export refers to.
//
// Security. A dump of a whole system holds password hashes, keys, access
// data of services, licences and the content of every area. So:
//
//   - only the tables named in sqlTables are read, every other table is
//     passed over without keeping a value (package sqldump);
//   - of a table that is read, a column whose name says it holds a secret
//     is passed over as well;
//   - a table is named here only when nothing of it reaches the import
//     file but what belongs to the export: a status by the number of its
//     macro in a page, a calendar by its space, a link of the navigation
//     by its space (settlePlugins, writePlugins). Rows of other spaces are
//     dropped before anything is written, with their people;
//   - the dump is read, never executed, and no database is started;
//   - nothing but names of tables and columns and counts of rows is shown
//     or written (SQLDumpTables).

// sqlTables are the tables read from a dump: the statuses of an app, the
// calendars with their events and rights, and the links of the navigation.
var sqlTables = map[string]bool{
	tableHandyStatus:  true,
	tableHandyMacro:   true,
	tableCalendars:    true,
	tableCalProps:     true,
	tableCalSpaces:    true,
	tableCalUsers:     true,
	tableCalGroups:    true,
	tableEvents:       true,
	tableEventInvited: true,
	tableEventExcl:    true,
	tableSidebarLinks: true,
}

// secretColumn reports whether the name of a column says it holds a
// secret (the rule for settings of blocks, importfile.WithoutSecrets).
func secretColumn(name string) bool {
	dropped := false
	importfile.WithoutSecrets(map[string]string{name: ""}, func() { dropped = true })
	return dropped
}

// UseSQLDump names a dump of the database of the source as SQL text.
func (e *Export) UseSQLDump(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("sql dump: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("sql dump: %s is not a regular file", path)
	}
	e.sqlDump = path
	return nil
}

// sqlRows calls row for every row of the tables of sqlTables in the dump.
func (e *Export) sqlRows(row func(table string, rec map[string]string) error) error {
	if e.sqlDump == "" {
		return nil
	}
	tables, err := readSQLDump(e.sqlDump, sqldump.Options{
		Wanted: func(table string) (func(string) bool, bool) {
			if !sqlTables[table] {
				return nil, false
			}
			return func(column string) bool { return !secretColumn(column) }, true
		},
		Row: row,
	})
	e.sqlSeen = tables
	return err
}

// SQLDumpTables lists the tables of a dump: names, columns and counts of
// rows, never a value. It is what an operator can pass on so that readers
// for further tables can be written without the data.
func SQLDumpTables(path string) ([]sqldump.Table, error) {
	return readSQLDump(path, sqldump.Options{})
}

// SQLDumpRead says what the last reading of the dump took: the tables it
// read and how many it passed over.
func (e *Export) SQLDumpRead() (read []sqldump.Table, skipped int) {
	for _, t := range e.sqlSeen {
		if t.Read {
			read = append(read, t)
		} else {
			skipped++
		}
	}
	return read, skipped
}

func readSQLDump(path string, o sqldump.Options) ([]sqldump.Table, error) {
	f, err := os.Open(path) // #nosec G304 -- the file the operator named
	if err != nil {
		return nil, fmt.Errorf("sql dump: %w", err)
	}
	defer f.Close()
	tables, err := sqldump.Read(f, o)
	if err != nil {
		return nil, fmt.Errorf("sql dump: %w", err)
	}
	return tables, nil
}
