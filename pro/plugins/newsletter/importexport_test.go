package main

import "testing"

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
}

// TestReadVCards: folded lines, escapes, a group prefix and the first
// address of a card.
func TestReadVCards(t *testing.T) {
	rows, err := readVCards("BEGIN:VCARD\r\nFN:Ana\\, the\r\n  first\r\nitem1.EMAIL;TYPE=work:a@example.com\r\nEMAIL:a2@example.com\r\nEND:VCARD\r\nBEGIN:VCARD\nFN:Ben\nEND:VCARD\n", 10)
	if err != nil || len(rows) != 2 || rows[0].address != "a@example.com" || rows[0].name != "Ana, the first" || rows[1].address != "" {
		t.Fatalf("vCards: %+v %v", rows, err)
	}
	if _, err := readVCards("BEGIN:VCARD\nEND:VCARD\nBEGIN:VCARD\nEND:VCARD\n", 1); err == nil {
		t.Fatal("more cards than the limit")
	}
	if _, err := readVCards("no cards", 10); err == nil {
		t.Fatal("no card")
	}
}
