package main

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
)

// Import and export of contacts. Old newsletters bring their contacts as
// a CSV file (with a column of addresses and optionally one of names) or
// as vCards; the person who imports confirms that every contact agreed to
// receive the newsletter, as when adding one. An address that left the
// newsletter before is not added again (it is reported), nor one that is
// a contact already. Everything is one transaction: all or nothing.

const importLimit = "pro.newsletter.import_rows" // rows of one import

// consentImport is the version of the consent of imported contacts: the
// importing manager confirmed it for all of them.
const consentImport = "import-1"

// importInput is the body of an import.
type importInput struct {
	Format string `json:"format"` // "csv", "vcard" or "xlsx" (only as a file)
	// the text of the file, or the file itself (the file field of the
	// block, checked and scanned by the wiki before): exactly one of them
	Data string `json:"data"`
	File *struct {
		Name string `json:"name"`
		Type string `json:"type"`
		Data []byte `json:"data"` // Base64 in JSON
	} `json:"file"`
	// CSV: the column of the addresses and of the names, by the text of
	// the first row (case does not matter) or empty for "email"/"name";
	// the separator is found from the first row (, ; or tab)
	AddressColumn string `json:"address_column"`
	NameColumn    string `json:"name_column"`
	Consent       bool   `json:"consent"`
}

// importRow is one contact read from the data, with its line.
type importRow struct {
	line                int
	address, name, lang string
}

// importReport is the answer of an import.
type importReport struct {
	Added    int   `json:"added"`
	Existing int   `json:"existing"`
	Left     int   `json:"left"`
	Invalid  []int `json:"invalid"` // the lines with no usable address (at most 100 named)
	Invalids int   `json:"invalid_count"`
}

// importContacts adds the contacts of a CSV file, of vCards or of an
// Excel file (only as a file).
func (n *newsletter) importContacts(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	var in importInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !in.Consent || (in.Data == "") == (in.File == nil) {
		http.Error(w, "invalid body: consent and either data or file", http.StatusBadRequest)
		return
	}
	if in.Format == "xlsx" && in.File == nil {
		http.Error(w, "an Excel file comes as a file", http.StatusBadRequest)
		return
	}
	if in.File != nil && in.Format != "xlsx" {
		if !utf8.Valid(in.File.Data) {
			http.Error(w, "the file is not a text in UTF-8", http.StatusBadRequest)
			return
		}
		in.Data = strings.TrimPrefix(string(in.File.Data), "\uFEFF") // a byte order mark of spreadsheet programs
	}
	max, err := n.limit(r.Context(), importLimit)
	if err != nil {
		http.Error(w, "the host did not answer", http.StatusBadGateway)
		return
	}
	var rows []importRow
	switch in.Format {
	case "csv":
		rows, err = readCSV(in.Data, in.AddressColumn, in.NameColumn, int(max))
	case "vcard":
		rows, err = readVCards(in.Data, int(max))
	case "xlsx":
		rows, err = readXLSX(in.File.Data, in.AddressColumn, in.NameColumn, int(max))
	default:
		err = errors.New("format is csv, vcard or xlsx")
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// the valid rows, each address once
	rep := importReport{Invalid: []int{}}
	var list []newContact
	seen := map[string]bool{}
	for _, row := range rows {
		addr, err := normalAddress(row.address)
		name := cleanName(row.name)
		lang, langOK := normalLang(row.lang)
		if err != nil || utf8.RuneCountInString(name) > 200 || !langOK {
			rep.Invalids++
			if len(rep.Invalid) < 100 {
				rep.Invalid = append(rep.Invalid, row.line)
			}
			continue
		}
		if seen[addr] {
			rep.Existing++
			continue
		}
		seen[addr] = true
		list = append(list, newContact{address: addr, name: name, lang: lang})
	}
	call := plugin.Call(r.Context())
	st := site(call)
	given := len(list)
	err = inTx(r.Context(), db, func(tx *sql.Tx) error {
		// the importing manager confirmed the consent: it takes the place
		// of a sign-up that waits
		added, left, err := addContactsTx(r.Context(), tx, st, nl, list, contactSource{"manager", consentImport, true}, personID(call))
		if err != nil {
			return err
		}
		rep.Added, rep.Left = added, left
		rep.Existing += given - added - left
		return audit(r.Context(), tx, call.GetSite(), "pro.newsletter.contacts.import", nl, map[string]any{"added": added, "left": left, "invalid": rep.Invalids})
	})
	if err != nil {
		dbError(w)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

// readCSV reads the contacts of CSV data: the first row names the
// columns; the separator is the one of , ; and tab that the first row has
// most of.
func readCSV(data, addressCol, nameCol string, max int) ([]importRow, error) {
	data = strings.TrimPrefix(data, "\ufeff") // a byte order mark of spreadsheet programs
	first, _, _ := strings.Cut(data, "\n")
	sep := ','
	for _, c := range []rune{';', '\t'} {
		if strings.Count(first, string(c)) > strings.Count(first, string(sep)) {
			sep = c
		}
	}
	rd := csv.NewReader(strings.NewReader(data))
	rd.Comma = sep
	rd.FieldsPerRecord = -1
	rd.LazyQuotes = true
	head, err := rd.Read()
	if err != nil {
		return nil, errors.New("the data has no first row with the names of the columns")
	}
	cols, err := columnsOf(head, addressCol, nameCol)
	if err != nil {
		return nil, err
	}
	var out []importRow
	for {
		rec, err := rd.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		var pe *csv.ParseError
		if errors.As(err, &pe) {
			return nil, errors.New("the data is not valid CSV in line " + strconv.Itoa(pe.Line))
		}
		if err != nil {
			return nil, errors.New("the data is not valid CSV")
		}
		line, _ := rd.FieldPos(0) // the line in the data (the reader skips empty lines)
		if out, err = addRow(out, rec, line, cols, max); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// columns are the indexes of the columns of a table: the addresses, and
// the names and the languages (-1 when there is none).
type columns struct {
	address, name, lang int
}

// columnsOf finds the column of the addresses, of the names and of the
// languages in the first row: by the names given (case does not matter),
// else by the usual names.
func columnsOf(head []string, addressCol, nameCol string) (columns, error) {
	col := func(want string, fallback ...string) int {
		for _, name := range append([]string{want}, fallback...) {
			if name == "" {
				continue
			}
			for i, h := range head {
				if strings.EqualFold(strings.TrimSpace(h), name) {
					return i
				}
			}
		}
		return -1
	}
	ai := col(addressCol, "email", "e-mail", "e-mail-adresse", "email address", "address", "adresse", "mail")
	if ai < 0 {
		return columns{}, errors.New("no column of e-mail addresses (name it, or call it email)")
	}
	return columns{address: ai, name: col(nameCol, "name"), lang: col("", "language", "sprache", "lang")}, nil
}

// addRow adds the contact of one row of a table (an empty row is left
// out), at most max of them.
func addRow(out []importRow, rec []string, line int, cols columns, max int) ([]importRow, error) {
	row := importRow{line: line}
	if cols.address < len(rec) {
		row.address = rec[cols.address]
	}
	if cols.name >= 0 && cols.name < len(rec) {
		row.name = rec[cols.name]
	}
	if cols.lang >= 0 && cols.lang < len(rec) {
		row.lang = rec[cols.lang]
	}
	if strings.TrimSpace(row.address) == "" && strings.TrimSpace(row.name) == "" {
		return out, nil // an empty row
	}
	if len(out) >= max {
		return nil, errors.New("more rows than one import may have (limit " + importLimit + ")")
	}
	return append(out, row), nil
}

// Limits of an Excel file: its parts are compressed, so the wiki bounds
// what it unpacks (a small file must not unpack into gigabytes).
var (
	xlsxUnzipMax    int64 = 64 << 20 // bytes of all parts unpacked
	xlsxUnzipXMLMax int64 = 16 << 20 // bytes of the XML of one sheet kept in memory
)

// readXLSX reads the first sheet of an Excel file (.xlsx) as a table: the
// first row names the columns, as in a CSV file. Formulas count with their
// stored value; only the rows up to the limit are read.
func readXLSX(data []byte, addressCol, nameCol string, max int) ([]importRow, error) {
	f, err := excelize.OpenReader(bytes.NewReader(data), excelize.Options{UnzipSizeLimit: xlsxUnzipMax, UnzipXMLSizeLimit: xlsxUnzipXMLMax})
	if err != nil {
		return nil, errors.New("the file is not an Excel file (.xlsx)")
	}
	defer func() { _ = f.Close() }()
	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return nil, errors.New("the Excel file has no sheet")
	}
	rows, err := f.Rows(sheets[0])
	if err != nil {
		return nil, errors.New("the first sheet of the Excel file cannot be read")
	}
	defer func() { _ = rows.Close() }()
	var out []importRow
	line := 0
	cols := columns{address: -1}
	for rows.Next() {
		line++
		rec, err := rows.Columns()
		if err != nil {
			return nil, errors.New("the Excel file cannot be read in row " + strconv.Itoa(line))
		}
		if cols.address < 0 {
			if len(rec) == 0 {
				continue // empty rows before the names of the columns
			}
			if cols, err = columnsOf(rec, addressCol, nameCol); err != nil {
				return nil, err
			}
			continue
		}
		if out, err = addRow(out, rec, line, cols, max); err != nil {
			return nil, err
		}
	}
	if err := rows.Error(); err != nil {
		return nil, errors.New("the Excel file cannot be read")
	}
	if cols.address < 0 {
		return nil, errors.New("the data has no first row with the names of the columns")
	}
	return out, nil
}

// readVCards reads the first e-mail address, the name (FN) and the first
// language (LANG) of each vCard.
func readVCards(data string, max int) ([]importRow, error) {
	// unfold the lines (RFC 6350: a line that starts with a space or tab
	// continues the one before)
	var lines []string
	sc := bufio.NewScanner(strings.NewReader(strings.ReplaceAll(data, "\r\n", "\n")))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		l := sc.Text()
		if len(lines) > 0 && (strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t")) {
			lines[len(lines)-1] += l[1:]
			continue
		}
		lines = append(lines, l)
	}
	if sc.Err() != nil {
		return nil, errors.New("a line of the vCards is too long")
	}
	var out []importRow
	var cur *importRow
	for i, l := range lines {
		key, value, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		prop := strings.ToUpper(key)
		if k, _, found := strings.Cut(prop, ";"); found {
			prop = k
		}
		if g, p, found := strings.Cut(prop, "."); found && g != "" {
			prop = p // a group prefix such as item1.EMAIL
		}
		switch prop {
		case "BEGIN":
			if strings.EqualFold(value, "VCARD") {
				cur = &importRow{line: i + 1}
			}
		case "EMAIL":
			if cur != nil && cur.address == "" {
				cur.address = strings.TrimSpace(value)
			}
		case "FN":
			if cur != nil {
				cur.name = vcardText(value)
			}
		case "LANG":
			if cur != nil && cur.lang == "" {
				cur.lang = strings.TrimSpace(value)
			}
		case "END":
			if cur != nil && strings.EqualFold(value, "VCARD") {
				if len(out) >= max {
					return nil, errors.New("more contacts than one import may have (limit " + importLimit + ")")
				}
				out = append(out, *cur)
				cur = nil
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no vCard in the data")
	}
	return out, nil
}

// vcardText undoes the escapes of a vCard text value.
func vcardText(s string) string {
	return strings.NewReplacer(`\,`, ",", `\;`, ";", `\n`, " ", `\N`, " ", `\\`, `\`).Replace(strings.TrimSpace(s))
}

// exportContacts answers the active contacts as CSV with the proof of
// their consent (recorded in the audit log).
func exportContacts(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	call := plugin.Call(r.Context())
	st := site(call)
	rows, err := db.QueryContext(r.Context(), `SELECT address, name, source, consent_version,
		to_char(added_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
		COALESCE(to_char(confirmed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''),
		page_title, page_path, lang
		FROM contacts WHERE site = $1 AND newsletter = $2 AND state = 'active' ORDER BY id`, st, nl)
	if err != nil {
		dbError(w)
		return
	}
	defer func() { _ = rows.Close() }()
	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	// the language last: an import of the file reads it again (language)
	_ = cw.Write([]string{"email", "name", "source", "consent", "added_at", "confirmed_at", "page_title", "page_path", "language"})
	count := 0
	for rows.Next() {
		rec := make([]string, 9)
		if err := rows.Scan(&rec[0], &rec[1], &rec[2], &rec[3], &rec[4], &rec[5], &rec[6], &rec[7], &rec[8]); err != nil {
			dbError(w)
			return
		}
		// a spreadsheet program must not read a name or a title as a formula
		for _, i := range []int{1, 6} {
			if rec[i] != "" && strings.ContainsRune("=+-@\t\r", rune(rec[i][0])) {
				rec[i] = "'" + rec[i]
			}
		}
		_ = cw.Write(rec)
		count++
	}
	if rows.Err() != nil {
		dbError(w)
		return
	}
	cw.Flush()
	if err := inTx(r.Context(), db, func(tx *sql.Tx) error {
		return audit(r.Context(), tx, call.GetSite(), "pro.newsletter.contacts.export", nl, map[string]any{"contacts": count})
	}); err != nil {
		dbError(w)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="contacts.csv"`)
	_, _ = w.Write(buf.Bytes())
}
