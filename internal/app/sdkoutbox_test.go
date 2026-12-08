package app

import (
	"errors"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/plugindb"
)

// TestCheckAuditEntry: the wiki checks an audit entry of a plugin's
// outbox again; the plugin's database is not trusted.
func TestCheckAuditEntry(t *testing.T) {
	ok := map[string]any{"author": "a"}
	if err := checkAuditEntry("example.notes", "main", "example.notes.note.add", "note", ok); err != nil {
		t.Fatal(err)
	}
	bad := []struct {
		site, action, typ string
		detail            map[string]any
	}{
		{"main", "page.delete", "note", ok},                    // a core action
		{"main", "example.notesx.add", "note", ok},             // another plugin's namespace
		{"main", "example.notes", "note", ok},                  // no action after the prefix
		{"main", "other.plugin.example.notes.add", "note", ok}, // the id inside, not in front
		{"Main", "example.notes.note.add", "note", ok},         // not a site name
		{"main", "example.notes.note.add", "Note!", ok},        // entity type
		{"main", "example.notes.note.add", "note", map[string]any{"api_token": "x"}},
		{"main", "example.notes.note.add", "note", map[string]any{"signing_key": "x"}},
		{"main", "example.notes.note.add", "note", map[string]any{"Password": "x"}},
		{"main", "example.notes.note.add", "note", map[string]any{"plugin": "core"}},
	}
	for _, b := range bad {
		if err := checkAuditEntry("example.notes", b.site, b.action, b.typ, b.detail); !errors.Is(err, plugindb.ErrInvalid) {
			t.Errorf("%+v: %v", b, err)
		}
	}
}
