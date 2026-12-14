package app

import (
	"reflect"
	"testing"
)

// TestPrivacyExportHidesOthers: in a row of a copy of one's data, the
// columns that hold someone else are emptied; names as written stay only
// in rows that are the person's own.
func TestPrivacyExportHidesOthers(t *testing.T) {
	cols := []string{"t.author_id:own", "t.author:name", "t.approved_by:handle", "t.reviewer_id", "t.mail:email"}
	own := map[string]any{"author_id": float64(7), "author": "Pia", "approved_by": "max@local", "reviewer_id": float64(8), "mail": "Pia@Example.com", "text": "mine"}
	hideOthers(own, cols, 7, "pia@local", []string{"pia@example.com"})
	want := map[string]any{"author_id": float64(7), "author": "Pia", "approved_by": nil, "reviewer_id": nil, "mail": "Pia@Example.com", "text": "mine"}
	if !reflect.DeepEqual(own, want) {
		t.Fatalf("own row: %v", own)
	}
	// found because pia approved it: the author and the name are someone else's
	other := map[string]any{"author_id": float64(8), "author": "Max", "approved_by": "pia@local", "mail": "max@example.com"}
	hideOthers(other, cols, 7, "pia@local", []string{"pia@example.com"})
	want = map[string]any{"author_id": nil, "author": nil, "approved_by": "pia@local", "mail": nil}
	if !reflect.DeepEqual(other, want) {
		t.Fatalf("row of someone else: %v", other)
	}
}

// TestPrivacyExportReference: a shared row keeps ids, times, its kind and
// the column that holds the person, nothing of its content.
func TestPrivacyExportReference(t *testing.T) {
	row := map[string]any{"id": 1, "category_id": 2, "created_at": "x", "updated_by": 7, "type": "core.html", "title": "T", "body": "B", "ip": "192.0.2.1"}
	referenceOnly(row, "updated_by")
	want := map[string]any{"id": 1, "category_id": 2, "created_at": "x", "updated_by": 7, "type": "core.html", "ip": "192.0.2.1"}
	if !reflect.DeepEqual(row, want) {
		t.Fatalf("reference: %v", row)
	}
}

// TestPluginFileNames: a file an SDK plugin gives for a copy has a plain
// name, never a path.
func TestPluginFileNames(t *testing.T) {
	for _, ok := range []string{"note.json", "bookings-2026.csv", "a"} {
		if !pluginFileRe.MatchString(ok) {
			t.Errorf("%q is a name", ok)
		}
	}
	for _, bad := range []string{"", "../index.json", "a/b.json", ".hidden", "x\\y", "README.html\x00", "-x"} {
		if pluginFileRe.MatchString(bad) {
			t.Errorf("%q is refused", bad)
		}
	}
}
