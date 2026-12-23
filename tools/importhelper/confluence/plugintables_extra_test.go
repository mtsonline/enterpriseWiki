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
	write("ao_9437c1_status_macro_entity.csv", "ID,PAGE_ID,CATEGORY,STATUS,OUTLINE\n100,5,7,1,f\n101,5,8,99,t\n")
	write("notes.csv", "a,b\n1,2\n")
	if err := e.UsePluginTables(dir); err != nil {
		t.Fatal(err)
	}
	b := &builder{}
	if err := e.extraRows(b.pluginRow); err != nil {
		t.Fatal(err)
	}
	if bg, fg, _ := b.statusColours("100", "Done"); bg != "#36B37E" || fg != "#FFFFFF" {
		t.Errorf("by the id of the macro: %q %q", bg, fg)
	}
	if bg, _, _ := b.statusColours("", "open, NEW"); bg != "#FF5630" {
		t.Errorf("by a text that has one colour: %q", bg)
	}
	if bg, _, _ := b.statusColours("", "Done"); bg != "" {
		t.Errorf("a text with two colours must stay undecided: %q", bg)
	}
	// an old version of the page shows another status of the same set; a
	// status that is gone from the tables is still found by the set
	if bg, _, _ := b.statusColours("100", "Open, new"); bg != "#FF5630" {
		t.Errorf("another status of the set of the macro: %q", bg)
	}
	if bg, _, outline := b.statusColours("101", "Done"); bg != "#0000ff" || !outline {
		t.Errorf("a text with two colours, decided by the set of the macro: %q outline %v", bg, outline)
	}
	if _, why := b.plugins.statuses.look("101", "Gone"); why != statusUnknown {
		t.Errorf("a status the tables do not know: %q", why)
	}
	if _, why := (&statusSets{}).look("1", "Done"); why != statusNoTables {
		t.Errorf("without tables nothing is counted: %q", why)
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

// The columns the tables really have (seen in a database of the app, the
// values here are invented): the colours are found, a status without a
// colour of the text is taken with its background alone, and the table of
// the sets, which this program does not need, does no harm.
func TestStatusTablesInTheirRealForm(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"AO_9437C1_STATUS_ENTITY.csv":       "BG_COLOR,ID,NAME,PRIORITY,STATUS_SET_ID,TEXT_COLOR\n#dfe1e6,11,Open,1,4,#42526e\n#36b37e,12,Done,2,4,\n#ff5630,13,Open,,5,#ffffff\n",
		"AO_9437C1_STATUS_MACRO_ENTITY.csv": "CATEGORY,DRAFT_ID,ID,LABELLED,OUTLINE,PAGE_ID,PREFIX,STATUS\n4,,700,t,f,5,state-,12\n5,,701,,t,6,,13\n",
		"AO_9437C1_STATUS_SET.csv":          "ID,NAME,OWNER,PARENT,VIEW_TYPE,WIDTH\n4,Work,global,,,\n5,Risk,space:KEY,4,0,\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e := &Export{}
	if err := e.UsePluginTables(dir); err != nil {
		t.Fatal(err)
	}
	b := &builder{}
	if err := e.extraRows(b.pluginRow); err != nil {
		t.Fatal(err)
	}
	if len(b.plugins.statuses.unread) != 0 {
		t.Fatalf("not read: %v", b.plugins.statuses.columns)
	}
	// the operator sees which tables were taken, with counts only
	got := map[string]PluginTable{}
	for _, tb := range e.PluginTablesRead() {
		got[tb.Name] = tb
	}
	if s := got["AO_9437C1_STATUS_ENTITY"]; s.Rows != 3 || !s.Used {
		t.Errorf("table of statuses: %+v", s)
	}
	if s := got["AO_9437C1_STATUS_SET"]; s.Rows != 2 || s.Used {
		t.Errorf("table of sets: %+v", s)
	}
	if bg, fg, outline := b.statusColours("700", "Done"); bg != "#36b37e" || fg != "" || outline {
		t.Errorf("current status: %q %q %v", bg, fg, outline)
	}
	if bg, fg, _ := b.statusColours("700", "Open"); bg != "#dfe1e6" || fg != "#42526e" {
		t.Errorf("old version, status of the same set: %q %q", bg, fg)
	}
	if bg, _, outline := b.statusColours("701", "Open"); bg != "#ff5630" || !outline {
		t.Errorf("the same text in another set: %q %v", bg, outline)
	}
}
