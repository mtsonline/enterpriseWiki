package sqldump

import (
	"fmt"
	"sort"
	"strings"
	"testing"
)

// read reads a dump and returns the rows of the wanted tables as lines
// "TABLE col=value …" (columns sorted) and the tables of the dump.
func read(t *testing.T, dump string, wanted map[string][]string) ([]string, map[string]Table) {
	t.Helper()
	var rows []string
	tables, err := Read(strings.NewReader(dump), Options{
		Wanted: func(table string) (func(string) bool, bool) {
			cols, ok := wanted[table]
			if !ok {
				return nil, false
			}
			if cols == nil {
				return nil, true
			}
			return func(c string) bool {
				for _, w := range cols {
					if w == c {
						return true
					}
				}
				return false
			}, true
		},
		Row: func(table string, rec map[string]string) error {
			keys := make([]string, 0, len(rec))
			for k := range rec {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			line := table
			for _, k := range keys {
				line += fmt.Sprintf(" %s=%q", k, rec[k])
			}
			rows = append(rows, line)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Table{}
	for _, tb := range tables {
		byName[tb.Name] = tb
	}
	return rows, byName
}

func same(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows\n got:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// The forms of pg_dump: COPY blocks and INSERT statements, with and
// without column names.
func TestPostgreSQL(t *testing.T) {
	dump := `--
-- PostgreSQL database dump
--
SET statement_timeout = 0;
SET standard_conforming_strings = on;
SELECT pg_catalog.set_config('search_path', '', false);

CREATE FUNCTION public.f() RETURNS trigger
    LANGUAGE plpgsql
    AS $$ BEGIN INSERT INTO "AO_T" VALUES (99, 'from a function', true); RETURN NEW; END; $$;

CREATE TABLE public."AO_T" (
    "ID" integer NOT NULL,
    "NAME" character varying(255),
    "ACTIVE" boolean,
    CONSTRAINT pk PRIMARY KEY ("ID")
);

COPY public."AO_T" ("ID", "NAME", "ACTIVE") FROM stdin;
1	plain	t
2	tab\there, line\nbreak, back\\slash	f
3	\N	\N
\.

INSERT INTO public."AO_T" VALUES (4, 'it''s; a (text) -- no comment', true);
INSERT INTO public."AO_T" ("NAME", "ID") VALUES (E'esc\'aped\n', 5), ('back\slash stays'::character varying(20), 6);
INSERT INTO public."AO_T" ("ID", "NAME") VALUES (7, $q$dollar 'quoted'$q$) ON CONFLICT DO NOTHING;
`
	rows, tables := read(t, dump, map[string][]string{"AO_T": nil})
	same(t, rows, []string{
		`AO_T ACTIVE="true" ID="1" NAME="plain"`,
		`AO_T ACTIVE="false" ID="2" NAME="tab\there, line\nbreak, back\\slash"`,
		`AO_T ID="3"`,
		`AO_T ACTIVE="true" ID="4" NAME="it's; a (text) -- no comment"`,
		`AO_T ID="5" NAME="esc'aped\n"`,
		`AO_T ID="6" NAME="back\\slash stays"`,
		`AO_T ID="7" NAME="dollar 'quoted'"`,
	})
	if tb := tables["AO_T"]; tb.Rows != 7 || !tb.Read || strings.Join(tb.Columns, ",") != "ID,NAME,ACTIVE" {
		t.Errorf("table: %+v", tb)
	}
}

// The form of mysqldump: many rows per statement, no column names,
// backticks, backslash escapes, comments that carry statements.
func TestMySQL(t *testing.T) {
	dump := "-- MySQL dump 10.13  Distrib 8.0\n" +
		"/*!40101 SET NAMES utf8mb4 */;\n" +
		"# a comment\n" +
		"DROP TABLE IF EXISTS `AO_T`;\n" +
		"CREATE TABLE `AO_T` (\n  `ID` int NOT NULL AUTO_INCREMENT,\n  `NAME` varchar(255) COLLATE utf8mb4_bin DEFAULT NULL,\n  `ACTIVE` tinyint(1) DEFAULT NULL,\n  `KEY` varchar(10),\n  PRIMARY KEY (`ID`),\n  KEY `idx` (`NAME`)\n) ENGINE=InnoDB;\n" +
		"LOCK TABLES `AO_T` WRITE;\n" +
		"/*!40000 ALTER TABLE `AO_T` DISABLE KEYS */;\n" +
		"INSERT INTO `AO_T` VALUES (1,'it\\'s \\\"quoted\\\"\\n',1,'k'),(2,NULL,0,_binary 'bin'),(3,'semi;colon)',NULL,0x6869);\n" +
		"UNLOCK TABLES;\n"
	rows, tables := read(t, dump, map[string][]string{"AO_T": nil})
	same(t, rows, []string{
		`AO_T ACTIVE="true" ID="1" KEY="k" NAME="it's \"quoted\"\n"`,
		`AO_T ACTIVE="false" ID="2" KEY="bin"`,
		`AO_T ID="3" KEY="hi" NAME="semi;colon)"`,
	})
	if got := strings.Join(tables["AO_T"].Columns, ","); got != "ID,NAME,ACTIVE,KEY" {
		t.Errorf("columns: %s", got)
	}
}

// The form of scripts of SQL Server: no ";", batches ended by GO, names
// in brackets, N'…' texts, CAST around dates.
func TestSQLServer(t *testing.T) {
	dump := "USE [confluence]\r\nGO\r\n" +
		"CREATE TABLE [dbo].[AO_T](\r\n\t[ID] [int] IDENTITY(1,1) NOT NULL,\r\n\t[NAME] [nvarchar](255) NULL,\r\n\t[ACTIVE] [bit] NULL,\r\n\t[CREATED] [datetime] NULL,\r\n CONSTRAINT [pk] PRIMARY KEY CLUSTERED ([ID] ASC)\r\n) ON [PRIMARY]\r\nGO\r\n" +
		"SET IDENTITY_INSERT [dbo].[AO_T] ON \r\nGO\r\n" +
		"INSERT [dbo].[AO_T] ([ID], [NAME], [ACTIVE], [CREATED]) VALUES (1, N'it''s [bracket]', 1, CAST(N'2020-01-02T03:04:05.000' AS DateTime))\r\n" +
		"INSERT [dbo].[AO_T] ([ID], [NAME], [ACTIVE], [CREATED]) VALUES (2, N'two' + CHAR(10) + N'lines', 0, NULL)\r\nGO\r\n" +
		"INSERT INTO [dbo].[AO_T] ([ID], [NAME], [ACTIVE], [CREATED]) VALUES (3, CONVERT(nvarchar(50), N'converted'), NULL, CONVERT(datetime, '2020-01-02', 120))\r\nGO\r\n" +
		"SET IDENTITY_INSERT [dbo].[AO_T] OFF\r\nGO\r\n"
	rows, _ := read(t, dump, map[string][]string{"AO_T": nil})
	same(t, rows, []string{
		`AO_T ACTIVE="true" CREATED="2020-01-02T03:04:05.000" ID="1" NAME="it's [bracket]"`,
		`AO_T ACTIVE="false" ID="2" NAME="two\nlines"`,
		`AO_T CREATED="2020-01-02" ID="3" NAME="converted"`,
	})
}

// The form of an export of Oracle as INSERT statements.
func TestOracle(t *testing.T) {
	dump := `REM INSERTING into CONF.AO_T
SET DEFINE OFF;
Insert into CONF.AO_T (ID,NAME,CREATED,BODY) values (1,'it''s',to_timestamp('02.01.20 03:04:05','DD.MM.RR HH24:MI:SS'),TO_CLOB('first ') || TO_CLOB('second') || CHR(10) || 'third');
Insert into CONF.AO_T (ID,NAME,CREATED,BODY) values (2,q'[with 'quotes' inside]',to_date('2020-01-02','YYYY-MM-DD'),EMPTY_CLOB());
Insert into CONF.AO_T (ID,NAME,CREATED,BODY) values (3,null,null,unknown_function('x', 1));
`
	rows, _ := read(t, dump, map[string][]string{"AO_T": nil})
	same(t, rows, []string{
		`AO_T BODY="first second\nthird" CREATED="02.01.20 03:04:05" ID="1" NAME="it's"`,
		`AO_T BODY="" CREATED="2020-01-02" ID="2" NAME="with 'quotes' inside"`,
		`AO_T ID="3"`,
	})
}

// Security: a table or column the caller did not ask for is never given
// to it, whatever the dump holds; the tables are still counted by name.
func TestOnlyWhatIsWanted(t *testing.T) {
	dump := `CREATE TABLE cwd_user (id int, user_name varchar(255), credential varchar(255));
INSERT INTO cwd_user VALUES (1, 'admin', '{PKCS5S2}secret-hash');
COPY bandana (bandanaid, bandanakey, bandanavalue) FROM stdin;
1	license	AAAB-secret-license
\.
INSERT INTO "AO_T" ("ID", "NAME", "API_TOKEN") VALUES (1, 'kept', 'secret-token');
`
	rows, tables := read(t, dump, map[string][]string{"AO_T": {"ID", "NAME"}})
	same(t, rows, []string{`AO_T ID="1" NAME="kept"`})
	for _, r := range rows {
		if strings.Contains(r, "secret") {
			t.Errorf("a secret reached the caller: %s", r)
		}
	}
	if tb := tables["CWD_USER"]; tb.Read || tb.Rows != 1 || strings.Join(tb.Columns, ",") != "ID,USER_NAME,CREDENTIAL" {
		t.Errorf("a table that is not wanted is counted by name only: %+v", tb)
	}
	if tb := tables["BANDANA"]; tb.Read || tb.Rows != 1 {
		t.Errorf("bandana: %+v", tb)
	}
}

// What cannot be read is counted and skipped; the rest is read.
func TestBrokenAndTooLarge(t *testing.T) {
	big := strings.Repeat("x", 300)
	dump := "INSERT INTO AO_A (ID, NAME) VALUES (1, 'ok');\n" +
		"INSERT INTO AO_A (ID, NAME) VALUES (2, 'too many', 3);\n" +
		"INSERT INTO AO_A (ID, NAME) VALUES (3, '" + big + "');\n" +
		"INSERT INTO AO_A SELECT * FROM other;\n" +
		"INSERT INTO AO_NOCOLUMNS VALUES (1, 'no names known');\n" +
		"INSERT INTO AO_A (ID, NAME) VALUES (4, 'after the broken ones');\n" +
		"COPY AO_A (ID, NAME) FROM stdin;\n5\t" + big + "\n6\tcopied\n\\.\n" +
		"INSERT INTO AO_A (ID, NAME) VALUES (7, 'unterminated"
	var rows []string
	tables, err := Read(strings.NewReader(dump), Options{
		MaxValueBytes: 100,
		Wanted:        func(string) (func(string) bool, bool) { return nil, true },
		Row: func(table string, rec map[string]string) error {
			rows = append(rows, table+" "+rec["ID"]+" "+rec["NAME"])
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	same(t, rows, []string{"AO_A 1 ok", "AO_A 4 after the broken ones", "AO_A 6 copied"})
	for _, tb := range tables {
		switch tb.Name {
		case "AO_A":
			if tb.Rows != 6 || tb.Unreadable != 3 {
				t.Errorf("AO_A: %+v", tb)
			}
		case "AO_NOCOLUMNS":
			if tb.Rows != 1 || tb.Unreadable != 1 {
				t.Errorf("AO_NOCOLUMNS: %+v", tb)
			}
		}
	}
}

// Nothing of a dump is executed: statements that are no data change
// nothing and give no rows.
func TestStatementsAreNotExecuted(t *testing.T) {
	dump := `DROP TABLE AO_T;
DELETE FROM AO_T;
UPDATE AO_T SET NAME = 'changed';
INSERT INTO AO_T (ID, NAME) VALUES (1, 'data');
CREATE TRIGGER x AFTER INSERT ON AO_T FOR EACH ROW EXECUTE FUNCTION f();
ALTER TABLE AO_T ADD COLUMN extra text;
GRANT ALL ON AO_T TO public;
\connect other
INSERT INTO AO_T (ID, NAME) VALUES (2, 'more data');
`
	rows, _ := read(t, dump, map[string][]string{"AO_T": nil})
	same(t, rows, []string{`AO_T ID="1" NAME="data"`, `AO_T ID="2" NAME="more data"`})
}

// A dump that breaks off anywhere ends the reading without an error of
// the program: every beginning of a dump is read to its end.
func TestBrokenOffAnywhere(t *testing.T) {
	dump := "-- MySQL dump\nCREATE TABLE `AO_T` (`ID` int, `NAME` text, PRIMARY KEY (`ID`));\n" +
		"INSERT INTO `AO_T` VALUES (1,'a\\'b'),(2,NULL);\n" +
		"COPY \"AO_U\" (\"ID\", \"NAME\") FROM stdin;\n1\tx\\ty\n\\.\n" +
		"INSERT [dbo].[AO_V] ([ID]) VALUES (CAST(N'1' AS int))\nGO\n" +
		"Insert into AO_W (ID,NAME) values (1,q'[x]' || CHR(10) || $t$y$t$::text);\n"
	for i := 0; i <= len(dump); i++ {
		_, err := Read(strings.NewReader(dump[:i]), Options{
			Wanted: func(string) (func(string) bool, bool) { return nil, true },
			Row:    func(string, map[string]string) error { return nil },
		})
		if err != nil {
			t.Fatalf("the first %d bytes: %v", i, err)
		}
	}
}
