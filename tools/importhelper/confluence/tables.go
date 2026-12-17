package confluence

import (
	"bufio"
	"compress/gzip"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
)

// The Cloud product also exports a space or a site as tables: one CSV file
// per database table (content, bodycontent, spaces …) instead of
// entities.xml. The files are named <table>.csv.gz and lie at the top of
// the zip (space export) or in the folder data/ (site backup). Public
// samples show that they are sometimes not compressed in spite of their
// name, so the content decides. The bodies are in the same storage format.

// tableName returns the name of the table a file of the zip holds.
func tableName(file string) (string, bool) {
	dir, base := path.Split(file)
	if dir != "" && dir != "data/" {
		return "", false
	}
	for _, suffix := range []string{".csv.gz", ".csv"} {
		if name, ok := strings.CutSuffix(base, suffix); ok && keepShape[kToken].MatchString(name) {
			return name, true
		}
	}
	return "", false
}

// maybeGzip returns a reader of the plain content, whether or not the
// input is compressed.
func maybeGzip(r io.Reader) (io.Reader, error) {
	br := bufio.NewReader(r)
	magic, err := br.Peek(2)
	if err == nil && magic[0] == 0x1f && magic[1] == 0x8b {
		return gzip.NewReader(br)
	}
	return br, nil
}

// recordGuard fails when one record of a table is larger than the limit
// (a record is read into memory as a whole).
type recordGuard struct {
	r      io.Reader
	n, max int
}

func (g *recordGuard) Read(p []byte) (int, error) {
	n, err := g.r.Read(p)
	if g.n += n; g.n > g.max {
		return n, fmt.Errorf("one record of a table is larger than the limit of %d bytes", g.max)
	}
	return n, err
}

// readTable calls row for every record of a table with the values by
// column name. A table that the export does not have is not an error. The
// map passed to row is reused.
func (e *Export) readTable(name string, row func(columns []string, rec map[string]string) error) (int64, error) {
	f := e.tables[name]
	if f == nil {
		return 0, nil
	}
	rc, err := f.Open()
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	plain, err := maybeGzip(rc)
	if err != nil {
		return 0, fmt.Errorf("table %s: %w", name, err)
	}
	cr := &countingReader{r: plain, max: e.lim.MaxXMLBytes}
	guard := &recordGuard{r: cr, max: e.lim.MaxObjectBytes}
	r := csv.NewReader(guard)
	r.FieldsPerRecord = -1 // damaged rows are read as far as they go
	r.LazyQuotes = true
	r.ReuseRecord = true
	header, err := r.Read()
	if errors.Is(err, io.EOF) {
		return cr.n, nil
	}
	if err != nil {
		return cr.n, fmt.Errorf("table %s: %w", name, err)
	}
	columns := make([]string, len(header))
	for i, h := range header {
		columns[i] = identifier(kSchemaName, strings.TrimPrefix(h, "\xef\xbb\xbf"))
	}
	rec := make(map[string]string, len(columns))
	for {
		guard.n = 0
		fields, err := r.Read()
		if errors.Is(err, io.EOF) {
			return cr.n, nil
		}
		if err != nil {
			return cr.n, fmt.Errorf("table %s: %w", name, err)
		}
		for i, c := range columns {
			if i < len(fields) {
				rec[c] = fields[i]
			} else {
				rec[c] = ""
			}
		}
		if err := row(columns, rec); err != nil {
			return cr.n, err
		}
	}
}
