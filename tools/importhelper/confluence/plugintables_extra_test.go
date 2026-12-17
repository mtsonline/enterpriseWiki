package confluence

import (
	"os"
	"path/filepath"
	"testing"
)

// Tables the operator exported from the database are read like the tables
// of the export; the statuses of the app get their colours from them.
func TestExtraPluginTables(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e := &Export{}
	if err := e.UsePluginTables(dir); err == nil {
		t.Error("a folder without tables was accepted")
	}
	write("AO_9437C1_STATUS_ENTITY.csv", "\ufeffid,name,background_color,text_color,status_set_id\n1,Done,#36B37E,#FFFFFF,7\n2,\"Open, new\",#FF5630,#ffffff,7\n3,Done,#0000ff,#ffffff,8\n")
	write("ao_9437c1_status_macro_entity.csv", "ID,PAGE_ID,CATEGORY,STATUS\n100,5,7,1\n")
	write("notes.csv", "a,b\n1,2\n")
	if err := e.UsePluginTables(dir); err != nil {
		t.Fatal(err)
	}
	b := &builder{}
	if err := e.extraRows(b.pluginRow); err != nil {
		t.Fatal(err)
	}
	if bg, fg := b.statusColours("100", "Done"); bg != "#36B37E" || fg != "#FFFFFF" {
		t.Errorf("by the id of the macro: %q %q", bg, fg)
	}
	if bg, _ := b.statusColours("", "open, NEW"); bg != "#FF5630" {
		t.Errorf("by a text that has one colour: %q", bg)
	}
	if bg, _ := b.statusColours("", "Done"); bg != "" {
		t.Errorf("a text with two colours must stay undecided: %q", bg)
	}
	if len(b.plugins.statuses.unread) != 0 {
		t.Errorf("unread: %v", b.plugins.statuses.columns)
	}
	// a table in a form this program does not know is named, not guessed
	other := &builder{}
	if err := other.pluginRow(tableHandyStatus, map[string]string{"ID": "1", "SOMETHING": "x"}); err != nil {
		t.Fatal(err)
	}
	if !other.plugins.statuses.unread[tableHandyStatus] || len(other.plugins.statuses.columns[tableHandyStatus]) != 2 {
		t.Errorf("unknown columns: %+v", other.plugins.statuses)
	}
	if statusColour("#36B37E") != "green" || statusColour("#6554C0") != "blue" || statusColour("#000") != "grey" || statusColour("rgb(255,171,0)") != "yellow" {
		t.Error("nearest colour of a status")
	}
	for in, want := range map[string]string{"fa fa-phone": "phone", "aui-iconfont-edit": "edit", "Arrow_Left": "arrow-left", "<b>": "", "fas fa-user-circle": "user-circle"} {
		if got := iconName(in); got != want {
			t.Errorf("icon %q: %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{"24px": "l", "12": "s", "fa-lg": "l", "2x": "l", "3em": "xl", "wide": "", "18pt": "l"} {
		if got := sizeOption(in); got != want {
			t.Errorf("size %q: %q, want %q", in, got, want)
		}
	}
}
