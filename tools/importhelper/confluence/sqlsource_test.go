package confluence

import (
	"github.com/mtsonline/enterprisewiki/tools/importhelper/sqldump"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/importfile"
)

// TestSQLDumpOnlyNamedTables proves the rules for a dump of the database:
// only the tables of sqlTables reach the readers, without the columns
// whose name says they hold a secret; password hashes, licences, the
// content of other areas and tables of other apps never do. A calendar
// of another area is read and dropped before anything is written
// (TestSQLDumpCalendarsOfTheExportOnly).
func TestSQLDumpOnlyNamedTables(t *testing.T) {
	dump := `-- PostgreSQL database dump
CREATE TABLE public.cwd_user (id bigint, user_name varchar(255), credential varchar(255));
COPY public.cwd_user (id, user_name, credential) FROM stdin;
1	admin	{PKCS5S2}HASH-OF-A-PASSWORD
\.
COPY public.bandana (bandanaid, bandanacontext, bandanakey, bandanavalue) FROM stdin;
1	_GLOBAL	atlassian.license.message	LICENCE-OF-THE-SITE
\.
COPY public.bodycontent (bodycontentid, body, contentid) FROM stdin;
1	<p>CONTENT-OF-ANOTHER-AREA</p>	77
\.
COPY public."AO_950DC3_TC_SUBCALS" ("ID", "NAME", "SPACE_KEY") FROM stdin;
c1	CALENDAR-OF-ANOTHER-AREA	SECRETSPACE
\.
COPY public."AO_9437C1_STATUS_ENTITY" ("ID", "NAME", "BACKGROUND_COLOR", "TEXT_COLOR", "API_TOKEN") FROM stdin;
5	Approved	#36B37E	#ffffff	TOKEN-OF-AN-APP
\.
COPY public."AO_9437C1_STATUS_MACRO_ENTITY" ("ID", "STATUS") FROM stdin;
900	5
\.
`
	path := filepath.Join(t.TempDir(), "dump.sql")
	if err := os.WriteFile(path, []byte(dump), 0o600); err != nil {
		t.Fatal(err)
	}
	e := &Export{}
	if err := e.UseSQLDump(path); err != nil {
		t.Fatal(err)
	}
	var seen []string
	b := &builder{}
	err := e.sqlRows(func(table string, rec map[string]string) error {
		for k, v := range rec {
			seen = append(seen, table+"."+k+"="+v)
		}
		return b.pluginRow(table, rec)
	})
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(seen, "\n")
	for _, never := range []string{"HASH-OF-A-PASSWORD", "LICENCE-OF-THE-SITE", "CONTENT-OF-ANOTHER-AREA", "TOKEN-OF-AN-APP", "admin"} {
		if strings.Contains(all, never) {
			t.Errorf("%q reached a reader:\n%s", never, all)
		}
	}
	// the status is read and found by the number of its macro in a page
	if look, why := b.plugins.statuses.look("900", "Approved"); why != statusFound || look.background != "#36B37E" || look.text != "#ffffff" {
		t.Errorf("colours of the status of macro 900: %+v %v", look, why)
	}
	read, skipped := e.SQLDumpRead()
	if len(read) != 3 || skipped != 3 {
		t.Errorf("read %d tables, passed over %d; want 3 and 3", len(read), skipped)
	}

	// the list of tables for passing on holds names and counts, no value
	tables, err := SQLDumpTables(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) != 6 {
		t.Errorf("%d tables listed, want 6", len(tables))
	}
	for _, tb := range tables {
		if tb.Read {
			t.Errorf("listing read table %s", tb.Name)
		}
		if tb.Name == "CWD_USER" && (tb.Rows != 1 || strings.Join(tb.Columns, ",") != "ID,USER_NAME,CREDENTIAL") {
			t.Errorf("cwd_user: %+v", tb)
		}
	}
}

// A dump must be a regular file: a link or a folder is refused.
func TestSQLDumpRegularFile(t *testing.T) {
	dir := t.TempDir()
	if err := (&Export{}).UseSQLDump(dir); err == nil {
		t.Error("a folder was accepted as a dump")
	}
	target := filepath.Join(dir, "real.sql")
	if err := os.WriteFile(target, []byte("-- empty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.sql")
	if err := os.Symlink(target, link); err == nil {
		if err := (&Export{}).UseSQLDump(link); err == nil {
			t.Error("a link was accepted as a dump")
		}
	}
}

// From a dump of a whole system only the calendars of the spaces of the
// export are carried over, with their events, rights and people. Nothing
// of a calendar of another space or of a personal calendar reaches the
// import file: no name, no event, no person, no group, no link.
func TestSQLDumpCalendarsOfTheExportOnly(t *testing.T) {
	const store = "com.atlassian.confluence.extra.calendar3.calendarstore.generic."
	dump := `-- PostgreSQL database dump
COPY public."AO_950DC3_TC_SUBCALS" ("ID", "NAME", "PARENT_ID", "SPACE_KEY", "STORE_KEY", "CREATOR") FROM stdin;
own	OWN-CALENDAR	\N	SECRETKEY	` + store + `GenericSubCalendarDataStore	own-creator
own-events	OWN-EVENTS	own	\N	` + store + `GenericLocalSubCalendarDataStore	own-creator
foreign	FOREIGN-CALENDAR	\N	OTHERSPACE	` + store + `GenericSubCalendarDataStore	foreign-creator
foreign-events	FOREIGN-EVENTS	foreign	\N	` + store + `GenericLocalSubCalendarDataStore	foreign-creator
personal	PERSONAL-CALENDAR	\N	\N	` + store + `GenericSubCalendarDataStore	personal-creator
\.
COPY public."AO_950DC3_TC_SUBCALS_IN_SPACE" ("ID", "SUB_CALENDAR_ID", "SPACE_KEY") FROM stdin;
1	foreign	SECRETKEY
2	own	SECRETKEY
\.
COPY public."AO_950DC3_TC_SUBCALS_PROPS" ("ID", "SUB_CALENDAR_ID", "KEY", "VALUE") FROM stdin;
1	foreign	note	FOREIGN-SETTING
\.
COPY public."AO_950DC3_TC_SUBCALS_PRIV_USR" ("ID", "SUB_CALENDAR_ID", "TYPE", "USER_KEY") FROM stdin;
1	foreign	VIEW	foreign-reader
2	own	VIEW	own-reader
\.
COPY public."AO_950DC3_TC_SUBCALS_PRIV_GRP" ("ID", "SUB_CALENDAR_ID", "TYPE", "GROUP_NAME") FROM stdin;
1	foreign	EDIT	FOREIGN-GROUP
\.
COPY public."AO_950DC3_TC_EVENTS" ("ID", "SUB_CALENDAR_ID", "SUMMARY", "DESCRIPTION", "UTC_START", "UTC_END", "ALL_DAY", "ORGANISER") FROM stdin;
1	own-events	OWN-EVENT	\N	1781240400000	1781265600000	f	own-organiser
2	foreign-events	FOREIGN-EVENT	FOREIGN-DESCRIPTION	1781240400000	1781265600000	f	foreign-organiser
3	personal	PERSONAL-EVENT	\N	1781240400000	1781265600000	f	personal-creator
\.
COPY public."AO_950DC3_TC_EVENTS_INVITEES" ("ID", "EVENT_ID", "INVITEE_ID") FROM stdin;
1	2	foreign-invitee
2	1	own-invitee
\.
COPY public."AO_187CCC_SIDEBAR_LINK" ("ID", "SPACE_KEY", "CUSTOM_TITLE", "HARDCODED_URL", "POSITION", "HIDDEN", "TYPE") FROM stdin;
1	OTHERSPACE	FOREIGN-LINK	https://example.com/foreign	0	f	EXTERNAL_LINK
2	SECRETKEY	OWN-LINK	https://example.com/own	0	f	EXTERNAL_LINK
\.
`
	build := func(withDump bool) (*importfile.Manifest, []importfile.Line, string) {
		e, err := Open(writeTestExport(t, testEntities()), DefaultLimits())
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		if withDump {
			path := filepath.Join(t.TempDir(), "dump.sql")
			if err := os.WriteFile(path, []byte(dump), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := e.UseSQLDump(path); err != nil {
				t.Fatal(err)
			}
		}
		out := filepath.Join(t.TempDir(), "out.ewikiimport")
		if _, err := Build(e, out, true); err != nil {
			t.Fatal(err)
		}
		m, lines, _ := readImport(t, out)
		var all strings.Builder
		for name, content := range readZip(t, out) {
			all.WriteString(name + "\n" + content + "\n")
		}
		return m, lines, all.String()
	}
	_, before, _ := build(false)
	m, lines, all := build(true)
	for _, never := range []string{"FOREIGN", "PERSONAL", "OTHERSPACE", "foreign", "personal-creator"} {
		if i := strings.Index(all, never); i >= 0 {
			t.Errorf("%q reached the import file: …%s…", never, all[max(0, i-60):min(len(all), i+60)])
		}
	}
	cal, ev := ofKind(lines, "calendar"), ofKind(lines, "event")
	if len(cal) != 2 || cal[0].Name != "OWN-CALENDAR" || cal[0].Category != "c-s100" || cal[1].Name != "OWN-EVENTS" || cal[1].Parent != cal[0].Ref {
		t.Errorf("calendars: %+v", cal)
	}
	if len(ev) != 1 || ev[0].Title != "OWN-EVENT" || ev[0].Calendar != cal[1].Ref || len(ev[0].Invitees) != 1 || ev[0].Author == "" {
		t.Errorf("events: %+v", ev)
	}
	// the people of the own calendar are people of the file, nobody else
	if got, want := len(ofKind(lines, "user")), len(ofKind(before, "user"))+4; got != want {
		t.Errorf("%d people, want %d (creator, reader, organiser and invitee of the own calendar)", got, want)
	}
	if got, want := len(ofKind(lines, "group")), len(ofKind(before, "group")); got != want {
		t.Errorf("%d groups, want %d", got, want)
	}
	links := ofKind(lines, "shortcut")
	if len(links) != 1 || links[0].Title != "OWN-LINK" {
		t.Errorf("links of the navigation: %+v", links)
	}
	hint := 0
	for _, l := range m.Losses {
		if strings.Contains(l.What, "calendar of a space outside the export that is shown in a space of the export") {
			hint = l.Count
		}
	}
	if hint != 1 {
		t.Errorf("the calendar of another space shown here is counted %d times, want 1: %+v", hint, m.Losses)
	}
}

// Tables of apps that the dump holds and nothing reads are named, the
// largest first, so that it shows which data of apps do not arrive.
func TestTablesOfAppsThatAreNotCarriedOverAreNamed(t *testing.T) {
	e := &Export{sqlSeen: []sqldump.Table{
		{Name: "AO_1234AB_SMALL", Rows: 2}, {Name: "ao_1234ab_big", Rows: 900}, {Name: "AO_9437C1_STATUS_ENTITY", Rows: 5, Read: true},
		{Name: "AO_1234AB_EMPTY"}, {Name: "cwd_user", Rows: 40},
	}}
	tables, more := e.SQLDumpPluginTables()
	if more != 0 || len(tables) != 2 || tables[0].Name != "ao_1234ab_big" || tables[1].Name != "AO_1234AB_SMALL" {
		t.Errorf("tables: %+v, more %d", tables, more)
	}
}
