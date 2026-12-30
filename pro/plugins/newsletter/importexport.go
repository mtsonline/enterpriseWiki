package main

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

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
	Format string `json:"format"` // "csv" or "vcard"
	Data   string `json:"data"`
	// CSV: the column of the addresses and of the names, by the text of
	// the first row (case does not matter) or empty for "email"/"name";
	// the separator is found from the first row (, ; or tab)
	AddressColumn string `json:"address_column"`
	NameColumn    string `json:"name_column"`
	Consent       bool   `json:"consent"`
}

// importRow is one contact read from the data, with its line.
type importRow struct {
	line          int
	address, name string
}

// importReport is the answer of an import.
type importReport struct {
	Added    int   `json:"added"`
	Existing int   `json:"existing"`
	Left     int   `json:"left"`
	Invalid  []int `json:"invalid"` // the lines with no usable address (at most 100 named)
	Invalids int   `json:"invalid_count"`
}

// importContacts adds the contacts of a CSV file or of vCards.
func (n *newsletter) importContacts(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	var in importInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !in.Consent {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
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
	default:
		err = errors.New("format is csv or vcard")
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// the valid rows, each address once
	rep := importReport{Invalid: []int{}}
	var addrs, names []string
	var hashes [][]byte
	seen := map[string]bool{}
	for _, row := range rows {
		addr, err := normalAddress(row.address)
		if err != nil || utf8.RuneCountInString(row.name) > 200 {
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
		h := addressHash(addr)
		addrs, names, hashes = append(addrs, addr), append(names, strings.TrimSpace(row.name)), append(hashes, h[:])
	}
	call := plugin.Call(r.Context())
	st := site(call)
	given := len(addrs)
	err = inTx(r.Context(), db, func(tx *sql.Tx) error {
		added, left, err := importContactsTx(r.Context(), tx, st, nl, addrs, names, hashes, personID(call))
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

// importContactsTx adds the addresses in a few statements within tx: not
// those that are contacts already, nor those that left the newsletter
// before (their hash is kept). A sign-up that waits for one of them gives
// way to the consent the importing manager confirmed. It returns how many
// were added and how many had left.
func importContactsTx(ctx context.Context, tx *sql.Tx, st string, nl int64, addrs, names []string, hashes [][]byte, by int64) (added, left int, err error) {
	if len(addrs) == 0 {
		return 0, 0, nil
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(DISTINCT address_hash) FROM contacts l WHERE l.site = $1 AND l.newsletter = $2 AND l.state = 'left'
		AND l.address_hash = ANY($3::bytea[])
		AND NOT EXISTS (SELECT 1 FROM contacts a WHERE a.site = $1 AND a.newsletter = $2 AND a.state = 'active' AND a.address_hash = l.address_hash)`,
		st, nl, hashes).Scan(&left); err != nil {
		return 0, 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM contacts WHERE site = $1 AND newsletter = $2 AND state = 'pending' AND lower(address) = ANY($3::text[])`, st, nl, addrs); err != nil {
		return 0, 0, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO contacts (site, newsletter, address, name, state, source, consent_version, added_by, address_hash, confirmed_at)
		SELECT $1, $2, u.address, u.name, 'active', 'manager', $4, $5, u.hash, now()
		FROM unnest($3::text[], $6::text[], $7::bytea[]) AS u(address, name, hash)
		WHERE NOT EXISTS (SELECT 1 FROM contacts c WHERE c.site = $1 AND c.newsletter = $2
			AND (c.state = 'active' AND lower(c.address) = u.address OR c.state = 'left' AND c.address_hash = u.hash))`,
		st, nl, addrs, consentImport, by, names, hashes)
	if err != nil {
		return 0, 0, err
	}
	k, _ := res.RowsAffected()
	return int(k), left, nil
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
	col := func(want string, fallback ...string) int {
		names := append([]string{want}, fallback...)
		for _, name := range names {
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
		return nil, errors.New("no column of e-mail addresses (name it, or call it email)")
	}
	ni := col(nameCol, "name")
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
		if len(out) >= max {
			return nil, errors.New("more rows than one import may have (limit " + importLimit + ")")
		}
		row := importRow{line: line}
		if ai < len(rec) {
			row.address = rec[ai]
		}
		if ni >= 0 && ni < len(rec) {
			row.name = rec[ni]
		}
		if strings.TrimSpace(row.address) == "" && strings.TrimSpace(row.name) == "" {
			continue // an empty row
		}
		out = append(out, row)
	}
	return out, nil
}

// readVCards reads the first e-mail address and the name (FN) of each
// vCard.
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
		COALESCE(to_char(confirmed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), '')
		FROM contacts WHERE site = $1 AND newsletter = $2 AND state = 'active' ORDER BY id`, st, nl)
	if err != nil {
		dbError(w)
		return
	}
	defer func() { _ = rows.Close() }()
	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	_ = cw.Write([]string{"email", "name", "source", "consent", "added_at", "confirmed_at"})
	count := 0
	for rows.Next() {
		rec := make([]string, 6)
		if err := rows.Scan(&rec[0], &rec[1], &rec[2], &rec[3], &rec[4], &rec[5]); err != nil {
			dbError(w)
			return
		}
		// a spreadsheet program must not read a name as a formula
		if rec[1] != "" && strings.ContainsRune("=+-@\t\r", rune(rec[1][0])) {
			rec[1] = "'" + rec[1]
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
