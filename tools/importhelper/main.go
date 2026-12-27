// Command importhelper reads an export of another system on a host without
// a wiki and prepares its import (first step of the import, see
// docs/en/developer/import-helper.md).
//
// This version reads exports of Confluence (XML and the tables of the Cloud
// variant) and of WordPress (WXR). It writes a report about the structure
// of the export (objects, macros or blocks with their parameters, files;
// never content), with -build the import file for the wiki and, with
// -anonymize, a copy of the export with the same structure and without
// content, people or files. The copy is meant for developing the importer
// where the original must not leave the house.
//
// The program only reads the export, needs no network and no database.
//
//	go build -o ewiki-import-helper ./tools/importhelper
//	./ewiki-import-helper -in export.zip -report report.json [-anonymize copy.zip]
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"

	"github.com/mtsonline/enterprisewiki/internal/importfile"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/capabilities"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/confluence"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/report"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/wordpress"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("ewiki-import-helper", flag.ContinueOnError)
	in := fs.String("in", "", "export file (zip) to read")
	system := fs.String("system", "confluence", "system the export comes from (confluence, wordpress)")
	reportFile := fs.String("report", "", "write the complete report as JSON to this file (must not exist)")
	anonymize := fs.String("anonymize", "", "write an anonymized copy of the export to this file (must not exist)")
	keepDates := fs.Bool("keep-dates", false, "keep dates and times in the anonymized copy")
	lang := fs.String("lang", "en", "language of the summary on the screen (en, de)")
	maxXML := fs.Int64("max-xml-gb", 64, "largest size of the object file inside the export in GiB")
	catalog := fs.Bool("catalog", false, "print the catalog of known macros as JSON and exit")
	build := fs.String("build", "", "write the import file for the wiki to this file (must not exist); holds all content")
	allowGaps := fs.Bool("allow-gaps", false, "write the import file even when the wiki does not cover everything; what is missing is marked in the file")
	verify := fs.String("verify", "", "check an import file completely and exit")
	siteMapping := fs.String("site-mapping", "", "mapping for the macros of this site (user macros), in the form of the built-in mapping; kept outside the program")
	pluginTables := fs.String("plugin-tables", "", "folder with tables exported from the database (Confluence: AO_….csv; WordPress: NAME.tsv from the queries; column names in the first line), for data an export of a space does not hold")
	sqlDump := fs.String("sql-dump", "", "dump of the database of the source as SQL text (PostgreSQL, MySQL or MariaDB, SQL Server, Oracle), for data an export of a space does not hold; only the tables the program names are read, nothing is executed")
	sqlTables := fs.String("sql-tables", "", "write the names of the tables of -sql-dump with their columns and counts of rows as JSON to this file (must not exist) and exit; holds no value of the dump")
	values := fs.String("values", "", "print the values the parameters of this macro have in the current pages and exit; this is content of the export, shown on the screen only")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *catalog {
		c, err := confluence.LoadCatalog()
		if err != nil {
			return err
		}
		return writeJSON(os.Stdout, c)
	}
	if *verify != "" {
		m, err := importfile.Verify(*verify, 64<<20)
		if err != nil {
			return err
		}
		fmt.Printf("ok: %s version %d, %d files\n", m.Format, m.Version, m.Files.Count)
		for _, kind := range importfile.Kinds {
			if n := m.Counts[kind]; n > 0 {
				fmt.Printf("  %-11s %d\n", kind, n)
			}
		}
		return nil
	}
	if *sqlTables != "" {
		return writeSQLTables(*sqlDump, *sqlTables)
	}
	if *in == "" {
		fs.Usage()
		return fmt.Errorf("-in is required")
	}
	if *lang != "en" && *lang != "de" {
		return fmt.Errorf("language %q is not available", *lang)
	}
	switch *system {
	case "confluence":
	case "wordpress":
		wlim := wordpress.DefaultLimits()
		wlim.MaxXMLBytes = *maxXML << 30
		exp, err := wordpress.Open(*in, wlim)
		if err != nil {
			return err
		}
		defer exp.Close()
		if *pluginTables != "" {
			if err := exp.UsePluginTables(*pluginTables); err != nil {
				return err
			}
			// names and counts only, never a value of a table
			fmt.Printf("tables of the database: %d files\n", len(exp.PluginTablesRead()))
			for _, t := range exp.PluginTablesRead() {
				use := "read"
				if !t.Used {
					use = "not used by this program"
				}
				fmt.Printf("  %-24s %d rows, %s\n", t.Name, t.Rows, use)
			}
		}
		rep, err := wordpress.Analyze(exp)
		if err != nil {
			return err
		}
		if err := writeReport(rep, *reportFile, *lang); err != nil {
			return err
		}
		if *build != "" {
			res, err := wordpress.Build(exp, *build, *allowGaps)
			if err != nil {
				return err
			}
			printBuild(res.Manifest, *build, res.Bytes, res.SHA256, *lang)
		}
		if *anonymize != "" {
			res, err := wordpress.Anonymize(exp, *anonymize, wordpress.AnonymizeOptions{KeepDates: *keepDates})
			if err != nil {
				return err
			}
			text := copyTexts[*lang]
			fmt.Printf("\n== %s ==\n  "+wpCopyTexts[*lang]+"\n  %s\n", text[0], *anonymize, res.Items, res.Files, text[3])
			for _, n := range res.KeptNames {
				fmt.Println("    " + n)
			}
		}
		return nil
	default:
		return fmt.Errorf("system %q is not supported yet", *system)
	}
	if *siteMapping != "" {
		wiki, err := capabilities.Load()
		if err != nil {
			return err
		}
		if err := confluence.UseSiteMapping(*siteMapping, wiki); err != nil {
			return err
		}
	}
	lim := confluence.DefaultLimits()
	lim.MaxXMLBytes = *maxXML << 30

	exp, err := confluence.Open(*in, lim)
	if err != nil {
		return err
	}
	defer exp.Close()

	if *pluginTables != "" {
		if err := exp.UsePluginTables(*pluginTables); err != nil {
			return err
		}
	}
	if *sqlDump != "" {
		if err := exp.UseSQLDump(*sqlDump); err != nil {
			return err
		}
	}
	if *values != "" {
		return printValues(exp, *values)
	}
	rep, err := confluence.Analyze(exp)
	if err != nil {
		return err
	}
	if err := writeReport(rep, *reportFile, *lang); err != nil {
		return err
	}
	if *build != "" {
		if err := buildFile(exp, *build, *allowGaps, *lang); err != nil {
			return err
		}
		if *sqlDump != "" {
			// names and counts only, never a value of the dump
			read, skipped := exp.SQLDumpRead()
			fmt.Printf("  sql dump: %d tables read, %d passed over\n", len(read), skipped)
			for _, t := range read {
				fmt.Printf("    %-40s %d rows", t.Name, t.Rows)
				if t.Unreadable > 0 {
					fmt.Printf(" (%d not readable)", t.Unreadable)
				}
				fmt.Println()
			}
			// what apps keep in tables of their own and nothing reads yet
			if apps, more := exp.SQLDumpPluginTables(); len(apps) > 0 {
				fmt.Printf("  tables of apps with rows that are not carried over: %d\n", len(apps)+more)
				for _, t := range apps {
					fmt.Printf("    %-40s %d rows\n", t.Name, t.Rows)
				}
				if more > 0 {
					fmt.Printf("    … and %d more\n", more)
				}
			}
		}
	}
	if *anonymize == "" {
		return nil
	}
	res, err := confluence.Anonymize(exp, *anonymize, confluence.AnonymizeOptions{KeepDates: *keepDates})
	if err != nil {
		return err
	}
	text := copyTexts[*lang]
	fmt.Printf("\n== %s ==\n  "+text[1]+"\n", text[0], *anonymize, res.Objects, res.Files, res.ValuesReplaced)
	if res.CheckSampled {
		fmt.Println("  " + text[2])
	}
	sort.Strings(res.KeptNames)
	fmt.Println("  " + text[3])
	for _, n := range res.KeptNames {
		fmt.Println("    " + n)
	}
	return nil
}

// writeSQLTables writes what a dump of the database holds by name: its
// tables, their columns and counts of rows. No value of the dump is kept
// or written, so the file can be passed on.
func writeSQLTables(dump, out string) error {
	if dump == "" {
		return errors.New("-sql-tables needs -sql-dump")
	}
	tables, err := confluence.SQLDumpTables(dump)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- the file the operator named
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", " ")
	if err := enc.Encode(map[string]any{"tool": report.ToolName, "version": report.ToolVersion, "tables": tables}); err != nil {
		_ = f.Close()
		return err
	}
	fmt.Printf("%d tables written to %s (names, columns and counts of rows only)\n", len(tables), out)
	return f.Close()
}

// printValues lists the values of the parameters of one macro, most
// frequent first. The list is content and goes to the screen only.
func printValues(exp *confluence.Export, macro string) error {
	all, err := confluence.ParamValues(exp, macro)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(all))
	for name := range all {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		fmt.Printf("%s / %q\n", macro, name)
		vals := make([]string, 0, len(all[name]))
		for v := range all[name] {
			vals = append(vals, v)
		}
		sort.Slice(vals, func(i, j int) bool {
			if all[name][vals[i]] != all[name][vals[j]] {
				return all[name][vals[i]] > all[name][vals[j]]
			}
			return vals[i] < vals[j]
		})
		for _, v := range vals {
			fmt.Printf("  %6d  %q\n", all[name][v], v)
		}
	}
	if len(names) == 0 {
		fmt.Println("no parameters found for this macro in current pages")
	}
	return nil
}

// writeReport prints the summary and, when a file is named, writes the
// complete report.
func writeReport(rep *report.Report, file, lang string) error {
	if err := rep.WriteText(os.Stdout, lang); err != nil {
		return err
	}
	if file == "" {
		return nil
	}
	// #nosec G304 -- the path is given by the person running the tool
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create report: %w", err)
	}
	if err := writeJSON(f, rep); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// buildFile writes the import file and prints what it holds: counts and
// kinds only, never content.
func buildFile(exp *confluence.Export, out string, allowGaps bool, lang string) error {
	res, err := confluence.Build(exp, out, allowGaps)
	if err != nil {
		return err
	}
	printBuild(res.Manifest, out, res.Bytes, res.SHA256, lang)
	if tables := exp.PluginTablesRead(); len(tables) > 0 {
		// names and counts only, never a value of a table
		fmt.Printf("  plugin tables: %d files\n", len(tables))
		for _, t := range tables {
			use := "read"
			if !t.Used {
				use = "not used by this program"
			}
			fmt.Printf("    %-40s %d rows, %s\n", t.Name, t.Rows, use)
		}
	}
	if res.Statuses > 0 {
		fmt.Printf("  statuses of an app (all versions): %d, with the colours of its tables: %d\n", res.Statuses, res.StatusesColoured)
	}
	return nil
}

func printBuild(m *importfile.Manifest, out string, size int64, sum, lang string) {
	text := buildTexts[lang]
	fmt.Printf("\n== %s ==\n  "+text[1]+"\n", text[0], out, size, sum)
	for _, kind := range importfile.Kinds {
		if n := m.Counts[kind]; n > 0 {
			fmt.Printf("    %-11s %d\n", kind, n)
		}
	}
	fmt.Printf("    %-11s %d\n", "files", m.Files.Count)
	if len(m.Losses) > 0 {
		fmt.Println("  " + text[2])
		for _, l := range m.Losses {
			fmt.Printf("    %6d  %s\n", l.Count, l.What)
		}
	}
	fmt.Println("  " + text[3])
}

// buildTexts are the texts about the import file by language: heading,
// summary, heading of the losses, warning.
var buildTexts = map[string][4]string{
	"en": {
		"Import file",
		"%s: %d bytes, checked after writing\n  SHA-256 (give it to the import): %s",
		"not carried over in full (kept in the file as marked):",
		"The import file holds all content and personal data. Protect it like the export.",
	},
	"de": {
		"Import-Datei",
		"%s: %d Bytes, nach dem Schreiben geprüft\n  SHA-256 (beim Import angeben): %s",
		"nicht vollständig übernommen (in der Datei markiert erhalten):",
		"Die Import-Datei enthält alle Inhalte und persönlichen Daten. Schützen Sie sie wie den Export.",
	},
}

// wpCopyTexts is the summary of the anonymized copy of a WordPress export.
var wpCopyTexts = map[string]string{
	"en": "%s: %d items, %d files of the media library (empty); checked after writing",
	"de": "%s: %d Einträge, %d Dateien der Mediathek (leer); nach dem Schreiben geprüft",
}

// copyTexts are the texts about the anonymized copy by language: heading,
// summary, note for very large exports, heading of the list of names.
var copyTexts = map[string][4]string{
	"en": {
		"Anonymized copy",
		"%s: %d objects, %d attachment files (empty), %d distinct values replaced and checked",
		"note: the export is very large; the final check covered a part of the values",
		"names that stay readable in the copy (please look at them before passing it on):",
	},
	"de": {
		"Anonymisierte Kopie",
		"%s: %d Objekte, %d Dateien von Anhängen (leer), %d verschiedene Werte ersetzt und geprüft",
		"Hinweis: Der Export ist sehr groß; die Abschlussprüfung hat einen Teil der Werte abgedeckt",
		"Namen, die in der Kopie lesbar bleiben (bitte vor der Weitergabe ansehen):",
	},
}

func writeJSON(f *os.File, v any) error {
	enc := json.NewEncoder(f)
	enc.SetIndent("", " ")
	return enc.Encode(v)
}
