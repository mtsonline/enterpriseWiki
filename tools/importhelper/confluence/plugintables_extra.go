package confluence

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Some apps keep data in their own tables that an export of a space does
// not hold (the colours of the statuses of an app, for example). The
// operator can export such tables from the database as CSV files, one per
// table, named like the table ("AO_….csv"), with the column names in the
// first line, and name their folder. extraRows reads them after the
// tables of the export.

const (
	maxExtraTables     = 200
	maxExtraTableBytes = 256 << 20
)

// UsePluginTables names a folder with tables of plugins as CSV files.
func (e *Export) UsePluginTables(dir string) error {
	names, err := extraTableFiles(dir)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return fmt.Errorf("plugin tables: no file named AO_….csv in %s", dir)
	}
	e.extraTables = dir
	return nil
}

func extraTableFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("plugin tables: %w", err)
	}
	var names []string
	for _, en := range entries {
		name := en.Name()
		if en.IsDir() || !strings.HasPrefix(strings.ToUpper(name), pluginTablePrefix) || !strings.EqualFold(filepath.Ext(name), ".csv") {
			continue
		}
		info, err := en.Info()
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			continue // never follow a link out of the folder
		}
		if info.Size() > maxExtraTableBytes {
			return nil, fmt.Errorf("plugin tables: %s is larger than %d bytes", name, maxExtraTableBytes)
		}
		names = append(names, name)
	}
	if len(names) > maxExtraTables {
		return nil, fmt.Errorf("plugin tables: more than %d files", maxExtraTables)
	}
	sort.Strings(names)
	return names, nil
}

// extraRows calls row for every row of the tables in the folder. Column
// names are upper case, as the database of the source writes them.
func (e *Export) extraRows(row func(table string, rec map[string]string) error) error {
	if e.extraTables == "" {
		return nil
	}
	names, err := extraTableFiles(e.extraTables)
	if err != nil {
		return err
	}
	rec := map[string]string{}
	e.extraSeen = e.extraSeen[:0]
	for _, name := range names {
		table := strings.ToUpper(strings.TrimSuffix(name, filepath.Ext(name)))
		seen := PluginTable{Name: table, Used: sqlTables[table]}
		f, err := os.Open(filepath.Join(e.extraTables, name)) // #nosec G304 -- a file of the folder the operator named
		if err != nil {
			return err
		}
		r := csv.NewReader(f)
		r.FieldsPerRecord = -1
		r.LazyQuotes = true
		header, err := r.Read()
		if err != nil {
			_ = f.Close()
			if errors.Is(err, io.EOF) {
				continue
			}
			return fmt.Errorf("plugin tables: %s: %w", name, err)
		}
		for i := range header {
			header[i] = strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(header[i], "\ufeff")))
		}
		for {
			cells, err := r.Read()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				_ = f.Close()
				return fmt.Errorf("plugin tables: %s: %w", name, err)
			}
			clear(rec)
			for i, c := range header {
				if i < len(cells) {
					rec[c] = cells[i]
				}
			}
			if err := row(table, rec); err != nil {
				_ = f.Close()
				return err
			}
			seen.Rows++
		}
		if err := f.Close(); err != nil {
			return err
		}
		e.extraSeen = append(e.extraSeen, seen)
	}
	return nil
}

// PluginTable is one table of the folder of -plugin-tables: its name, the
// count of its rows, and whether this program takes anything from it.
type PluginTable struct {
	Name string
	Rows int
	Used bool
}

// PluginTablesRead says which tables of the folder the last reading took;
// names and counts only, never a value.
func (e *Export) PluginTablesRead() []PluginTable { return e.extraSeen }
