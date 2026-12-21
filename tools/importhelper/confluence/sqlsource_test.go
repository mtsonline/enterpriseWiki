package confluence

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSQLDumpOnlyNamedTables proves the rules for a dump of the database:
// only the tables of sqlTables reach the readers, without the columns
// whose name says they hold a secret; password hashes, licences, the
// content of other areas and tables of other apps never do.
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
	for _, never := range []string{"HASH-OF-A-PASSWORD", "LICENCE-OF-THE-SITE", "CONTENT-OF-ANOTHER-AREA", "CALENDAR-OF-ANOTHER-AREA", "SECRETSPACE", "TOKEN-OF-AN-APP", "admin"} {
		if strings.Contains(all, never) {
			t.Errorf("%q reached a reader:\n%s", never, all)
		}
	}
	// the status is read and found by the number of its macro in a page
	if look, ok := b.plugins.statuses.look("900", "Approved"); !ok || look.background != "#36B37E" || look.text != "#ffffff" {
		t.Errorf("colours of the status of macro 900: %+v %v", look, ok)
	}
	if len(b.plugins.calendars) != 0 {
		t.Errorf("a calendar came from the dump: %+v", b.plugins.calendars)
	}
	read, skipped := e.SQLDumpRead()
	if len(read) != 2 || skipped != 4 {
		t.Errorf("read %d tables, passed over %d; want 2 and 4", len(read), skipped)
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
