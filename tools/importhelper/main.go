// Command importhelper reads an export of another system on a host without
// a wiki and prepares its import (first step of the import, see
// docs/en/developer/import-helper.md).
//
// This version reads exports of Confluence (XML, and the tables of the Cloud
// variant for the report). It writes a report about
// the structure of the export (objects, macros with their parameters,
// files; never content) and, with -anonymize, a copy of the export with the
// same structure and without content, people or files. The copy is meant
// for developing the importer where the original must not leave the house.
//
// The program only reads the export, needs no network and no database.
//
//	go build -o ewiki-import-helper ./tools/importhelper
//	./ewiki-import-helper -in export.zip -report report.json [-anonymize copy.zip]
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"

	"github.com/mtsonline/enterprisewiki/tools/importhelper/confluence"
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
	system := fs.String("system", "confluence", "system the export comes from (confluence)")
	reportFile := fs.String("report", "", "write the complete report as JSON to this file (must not exist)")
	anonymize := fs.String("anonymize", "", "write an anonymized copy of the export to this file (must not exist)")
	keepDates := fs.Bool("keep-dates", false, "keep dates and times in the anonymized copy")
	lang := fs.String("lang", "en", "language of the summary on the screen (en, de)")
	maxXML := fs.Int64("max-xml-gb", 64, "largest size of the object file inside the export in GiB")
	catalog := fs.Bool("catalog", false, "print the catalog of known macros as JSON and exit")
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
	if *in == "" {
		fs.Usage()
		return fmt.Errorf("-in is required")
	}
	if *system != "confluence" {
		return fmt.Errorf("system %q is not supported yet", *system)
	}
	if *lang != "en" && *lang != "de" {
		return fmt.Errorf("language %q is not available", *lang)
	}
	lim := confluence.DefaultLimits()
	lim.MaxXMLBytes = *maxXML << 30

	exp, err := confluence.Open(*in, lim)
	if err != nil {
		return err
	}
	defer exp.Close()

	rep, err := confluence.Analyze(exp)
	if err != nil {
		return err
	}
	if err := rep.WriteText(os.Stdout, *lang); err != nil {
		return err
	}
	if *reportFile != "" {
		// #nosec G304 -- the path is given by the person running the tool
		f, err := os.OpenFile(*reportFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return fmt.Errorf("create report: %w", err)
		}
		if err := writeJSON(f, rep); err != nil {
			_ = f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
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
