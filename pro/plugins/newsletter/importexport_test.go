package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

// TestReadCSV: the separator is found, the columns are found by name, empty
// rows are skipped and the row limit holds.
func TestReadCSV(t *testing.T) {
	rows, err := readCSV("\ufeffNr\tE-Mail\tName\n1\ta@example.com\tAna\n\n2\tb@example.com\t\"Ben, Jr.\"\n", "", "", 10)
	if err != nil || len(rows) != 2 || rows[0].address != "a@example.com" || rows[1].name != "Ben, Jr." || rows[1].line != 4 {
		t.Fatalf("tab separated: %+v %v", rows, err)
	}
	rows, err = readCSV("Mail Address;Who\nc@example.com;Cleo\n", "mail address", "who", 10)
	if err != nil || len(rows) != 1 || rows[0].address != "c@example.com" || rows[0].name != "Cleo" {
		t.Fatalf("named columns: %+v %v", rows, err)
	}
	if _, err := readCSV("email\na@example.com\nb@example.com\n", "", "", 1); err == nil {
		t.Fatal("more rows than the limit")
	}
	if _, err := readCSV("who,what\na,b\n", "", "", 10); err == nil {
		t.Fatal("no column of addresses")
	}
	rows, err = readCSV("email,Sprache\nd@example.com,DE\ne@example.com,\n", "", "", 10)
	if err != nil || len(rows) != 2 || rows[0].lang != "DE" || rows[1].lang != "" {
		t.Fatalf("a column of languages: %+v %v", rows, err)
	}
}

// TestReadVCards: folded lines, escapes, a group prefix and the first
// address of a card.
func TestReadVCards(t *testing.T) {
	rows, err := readVCards("BEGIN:VCARD\r\nFN:Ana\\, the\r\n  first\r\nitem1.EMAIL;TYPE=work:a@example.com\r\nEMAIL:a2@example.com\r\nLANG;PREF=1:de\r\nLANG;PREF=2:en\r\nEND:VCARD\r\nBEGIN:VCARD\nFN:Ben\nEND:VCARD\n", 10)
	if err != nil || len(rows) != 2 || rows[0].address != "a@example.com" || rows[0].name != "Ana, the first" || rows[0].lang != "de" || rows[1].address != "" || rows[1].lang != "" {
		t.Fatalf("vCards: %+v %v", rows, err)
	}
	if _, err := readVCards("BEGIN:VCARD\nEND:VCARD\nBEGIN:VCARD\nEND:VCARD\n", 1); err == nil {
		t.Fatal("more cards than the limit")
	}
	if _, err := readVCards("no cards", 10); err == nil {
		t.Fatal("no card")
	}
}

// xlsxOf makes an Excel file with the rows in its first sheet.
func xlsxOf(t *testing.T, rows [][]any) []byte {
	t.Helper()
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	for i, r := range rows {
		cell, _ := excelize.CoordinatesToCellName(1, i+1)
		if err := f.SetSheetRow("Sheet1", cell, &r); err != nil {
			t.Fatal(err)
		}
	}
	var b bytes.Buffer
	if err := f.Write(&b); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestReadXLSX: the first sheet of an Excel file as a table, as a CSV
// file: named columns, empty rows left out, the limit of rows; a file
// that is no Excel file and one that unpacks into too much are refused.
func TestReadXLSX(t *testing.T) {
	data := xlsxOf(t, [][]any{{"Nr", "E-Mail", "Name"}, {1, "a@example.com", "Ana"}, {}, {2, "b@example.com", "Ben, Jr."}})
	rows, err := readXLSX(data, "", "", 10)
	if err != nil || len(rows) != 2 || rows[0].address != "a@example.com" || rows[1].name != "Ben, Jr." || rows[1].line != 4 {
		t.Fatalf("a sheet: %+v %v", rows, err)
	}
	if _, err := readXLSX(data, "", "", 1); err == nil {
		t.Fatal("more rows than the limit")
	}
	if _, err := readXLSX(xlsxOf(t, [][]any{{"who", "what"}, {"a", "b"}}), "", "", 10); err == nil {
		t.Fatal("no column of addresses")
	}
	if _, err := readXLSX([]byte("email\na@example.com\n"), "", "", 10); err == nil || !strings.Contains(err.Error(), "not an Excel file") {
		t.Fatalf("a text as Excel: %v", err)
	}
	// a file that unpacks into more than the limit (made smaller here)
	big := make([][]any, 0, 200)
	big = append(big, []any{"email", "name"})
	for i := range 200 {
		big = append(big, []any{fmt.Sprintf("p%d@example.com", i), fmt.Sprintf("%d %s", i, strings.Repeat("x", 2000))})
	}
	data = xlsxOf(t, big)
	if _, err := readXLSX(data, "", "", 100000); err != nil {
		t.Fatalf("within the limits: %v", err)
	}
	defer func(a, b int64) { xlsxUnzipMax, xlsxUnzipXMLMax = a, b }(xlsxUnzipMax, xlsxUnzipXMLMax)
	xlsxUnzipMax, xlsxUnzipXMLMax = 100<<10, 50<<10
	if _, err := readXLSX(data, "", "", 100000); err == nil {
		t.Fatal("a file that unpacks into more than the limit")
	}
}
