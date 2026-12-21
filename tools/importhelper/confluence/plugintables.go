package confluence

import (
	"errors"
	"fmt"
	"html"
	"io"
	"sort"
	"strings"

	"github.com/mtsonline/enterprisewiki/tools/importhelper/xmlscan"
)

// Plugins keep their data in tables of their own (their names start with
// "AO_"). An export made of tables holds each as a CSV file like every
// other table. An XML export holds all of them in one file, the backup of
// the plugin tables:
//
//	<backup><database>…</database>
//	  <table name="AO_…"><column name="…" …/>…</table> …
//	  <data tableName="AO_…"><column name="…"/>…
//	    <row><string>…</string><integer>…</integer><boolean xsi:nil="true"/>…</row>
//	  </data> …
//	</backup>
//
// pluginRows reads the rows of both forms the same way.

// pluginDataName is the backup of the plugin tables in an XML export.
const pluginDataName = "plugin-data/com.atlassian.activeobjects.confluence.spi/activeObjectsBackupRestoreProvider.pdata"

// pluginTablePrefix starts the name of every table of a plugin.
const pluginTablePrefix = "AO_"

// pluginCell is one value of a row of the backup: its type (string,
// integer, boolean, timestamp, double …) and its text. Null says that the
// value is not set.
type pluginCell struct {
	Type  string
	Null  bool
	Value string
}

// shape names the shape of the cell for the report (never the value).
func (c pluginCell) shape() string {
	switch {
	case c.Null:
		return "empty"
	case c.Type == "integer":
		return "int"
	case c.Type == "boolean":
		return "bool"
	case c.Type == "timestamp":
		return "date"
	case c.Type == "double":
		return "number"
	case c.Type == "string":
		return "string"
	}
	return "text"
}

// maxPluginColumns limits the columns of one plugin table.
const maxPluginColumns = 500

// readPluginData reads the backup of the plugin tables of an XML export.
// other gets every token outside the rows (for a copy of the file), table
// is called at the start of the data of a table with its columns, row for
// every row. Each may be nil. Without the file nothing happens.
func (e *Export) readPluginData(other func(xmlscan.Token) error, table func(name string, columns []string) error, row func(name string, columns []string, cells []pluginCell) error) (int64, error) {
	if e.pluginData == nil {
		return 0, nil
	}
	rc, err := e.pluginData.Open()
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	cr := &countingReader{r: rc, max: e.lim.MaxXMLBytes}
	sc := xmlscan.New(cr, e.lim.MaxObjectBytes)
	var (
		name    string
		columns []string
		started bool // table was called for the current data
		cells   []pluginCell
		inRow   bool
		cell    *pluginCell
	)
	start := func() error {
		if started || table == nil {
			started = true
			return nil
		}
		started = true
		return table(name, columns)
	}
	pass := func(tok xmlscan.Token) error {
		if other == nil {
			return nil
		}
		return other(tok)
	}
	for {
		tok, err := sc.Next()
		if errors.Is(err, io.EOF) {
			return cr.n, nil
		}
		if err != nil {
			return cr.n, fmt.Errorf("plugin tables: %w", err)
		}
		switch {
		case inRow:
			switch tok.Kind {
			case xmlscan.StartTag:
				if len(cells) >= maxPluginColumns {
					return cr.n, fmt.Errorf("plugin tables: a row of %s has more than %d values", name, maxPluginColumns)
				}
				nilAttr, _ := tok.Attr("xsi:nil")
				cells = append(cells, pluginCell{Type: tok.Name, Null: nilAttr == "true"})
				cell = nil
				if !tok.SelfClosing {
					cell = &cells[len(cells)-1]
				}
			case xmlscan.Text:
				if cell != nil {
					cell.Value += html.UnescapeString(string(tok.Raw))
				}
			case xmlscan.CDATA:
				if cell != nil {
					cell.Value += string(tok.Data)
				}
			case xmlscan.EndTag:
				if tok.Name != "row" {
					cell = nil
					continue
				}
				inRow = false
				if err := start(); err != nil {
					return cr.n, err
				}
				if row != nil {
					if err := row(name, columns, cells); err != nil {
						return cr.n, err
					}
				}
			}
		case tok.Kind == xmlscan.StartTag && tok.Name == "data":
			v, _ := tok.Attr("tableName")
			name, columns, started = identifier(kSchemaName, html.UnescapeString(v)), nil, false
			if err := pass(tok); err != nil {
				return cr.n, err
			}
		case tok.Kind == xmlscan.StartTag && tok.Name == "column" && name != "":
			if len(columns) >= maxPluginColumns {
				return cr.n, fmt.Errorf("plugin tables: %s has more than %d columns", name, maxPluginColumns)
			}
			v, _ := tok.Attr("name")
			columns = append(columns, identifier(kSchemaName, html.UnescapeString(v)))
			if err := pass(tok); err != nil {
				return cr.n, err
			}
		case tok.Kind == xmlscan.StartTag && tok.Name == "row" && name != "":
			inRow, cells, cell = true, cells[:0], nil
		case tok.Kind == xmlscan.EndTag && tok.Name == "data":
			if err := start(); err != nil { // a table without rows is still a table
				return cr.n, err
			}
			name = ""
			if err := pass(tok); err != nil {
				return cr.n, err
			}
		default:
			if err := pass(tok); err != nil {
				return cr.n, err
			}
		}
	}
}

// pluginTableNames lists the plugin tables of an export made of tables.
func (e *Export) pluginTableNames() []string {
	var names []string
	for name := range e.tables {
		if strings.HasPrefix(name, pluginTablePrefix) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// pluginRows calls row for every row of every plugin table, whichever
// form the export has, then of the tables the operator added as CSV files
// or in a dump of the database, with the values by column name. A value that is
// not set is "". Times are milliseconds or dates as the source writes
// them; booleans are "true" or "false". The map is reused.
func (e *Export) pluginRows(row func(table string, rec map[string]string) error) error {
	if err := e.exportRows(row); err != nil {
		return err
	}
	if err := e.extraRows(row); err != nil {
		return err
	}
	return e.sqlRows(row)
}

// exportRows reads the plugin tables the export itself holds.
func (e *Export) exportRows(row func(table string, rec map[string]string) error) error {
	rec := map[string]string{}
	if e.entities == nil {
		for _, name := range e.pluginTableNames() {
			if _, err := e.readTable(name, func(columns []string, r map[string]string) error {
				clear(rec)
				for _, c := range columns {
					v := r[c]
					switch v { // the tables write booleans as t and f
					case "t":
						v = "true"
					case "f":
						v = "false"
					}
					rec[c] = v
				}
				return row(name, rec)
			}); err != nil {
				return err
			}
		}
		return nil
	}
	_, err := e.readPluginData(nil, nil, func(name string, columns []string, cells []pluginCell) error {
		clear(rec)
		for i, c := range columns {
			if i < len(cells) && !cells[i].Null {
				rec[c] = cells[i].Value
			} else {
				rec[c] = ""
			}
		}
		return row(name, rec)
	})
	return err
}
