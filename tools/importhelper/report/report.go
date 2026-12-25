// Package report holds the result of reading an export of another system.
//
// A report describes the structure of an export: which kinds of objects,
// macros, elements and files it contains and how often. It never contains
// content: no titles, texts, names of people, file names or values of macro
// parameters. Names of macros, parameters, classes and properties are part
// of the structure and are listed, but only when they look like identifiers
// (see the adapters); everything else is counted without its name.
package report

import (
	"fmt"
	"io"
	"sort"
	"strings"
)

// ToolName and ToolVersion identify the program in reports and import
// files, whichever system an export comes from.
const (
	ToolName    = "ewiki-import-helper"
	ToolVersion = "0.52.0"
)

// Report is the result of the analysis of one export.
type Report struct {
	Tool        Tool           `json:"tool"`
	System      string         `json:"system"`
	Readiness   Readiness      `json:"readiness"`
	Export      Export         `json:"export"`
	Objects     []ObjectClass  `json:"objects"`
	Content     []ContentCount `json:"content"`
	Bodies      []BodyCount    `json:"bodies"`
	Macros      []Macro        `json:"macros"`
	Elements    []Element      `json:"elements"`
	Attachments Attachments    `json:"attachments"`
	Structure   Structure      `json:"structure"`
	Findings    []Finding      `json:"findings"`
	// Plugins are the extensions of the source system whose traces the
	// export shows (only for systems that have a catalogue of them).
	Plugins []Plugin `json:"plugins,omitempty"`
}

// Plugin is an extension of the source system found by its traces: names
// of blocks, shortcodes, types of items and settings. Evidence counts the
// uses by the kind of trace. Export says what of its data the export
// holds, State and Wiki what the wiki has for it.
type Plugin struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Group    string         `json:"group"`
	Evidence map[string]int `json:"evidence"`
	Export   string         `json:"export"`
	State    string         `json:"state"`
	Wiki     string         `json:"wiki"`
}

// Tool names the program and the catalog that produced the report.
type Tool struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Catalog string `json:"catalog"`
	// Mapping and Capabilities are the versions of the mapping table and
	// of the list of what the wiki offers that the program carries.
	Mapping      string `json:"mapping"`
	Capabilities string `json:"capabilities"`
}

// Readiness says how far the wiki covers the export. State is "blocked"
// when a macro, an element or a kind of permission the export uses has no
// complete place in the wiki, else "content-covered". Blocked does not stop
// the import file from being written when gaps are allowed: what is
// missing is then marked in the file.
type Readiness struct {
	State  string `json:"state"`
	Reason string `json:"reason"`
	// Macros used in the export by the state of their mapping.
	Mapped  int `json:"mapped"`
	Partial int `json:"partial"`
	Design  int `json:"design"`
	Missing int `json:"missing"`
	// ElementsOpen counts the kinds of elements in use that have no
	// complete place in the wiki.
	ElementsOpen int `json:"elements_open"`
	// PermissionsOpen counts the kinds of permissions in use without a
	// complete place in the wiki.
	PermissionsOpen int `json:"permissions_open"`
}

// Structure counts what an export holds besides the text of its content:
// the tree of pages, versions, comments, labels, people and permissions.
type Structure struct {
	Spaces         int `json:"spaces"`
	SpacesArchived int `json:"spaces_archived"`
	SpacesPersonal int `json:"spaces_personal"`
	// Pages are the current pages. PagesWithChildren become categories in
	// the wiki; MaxDepth is the longest chain of parents, MaxChildren the
	// largest number of pages directly below one page.
	Pages             int `json:"pages"`
	PagesWithChildren int `json:"pages_with_children"`
	MaxDepth          int `json:"max_depth"`
	MaxChildren       int `json:"max_children"`
	BlogPosts         int `json:"blog_posts"`
	// MaxVersions is the largest number of versions of one content object.
	MaxVersions    int `json:"max_versions"`
	Comments       int `json:"comments"`
	CommentReplies int `json:"comment_replies"`
	Labels         int `json:"labels"`
	Labellings     int `json:"labellings"`
	Users          int `json:"users"`
	Groups         int `json:"groups"`
	Memberships    int `json:"memberships"`
	Templates      int `json:"templates"`
	// Restrictions are the sets of restrictions on single pages.
	Restrictions int             `json:"restrictions"`
	Permissions  []PermissionUse `json:"permissions"`
}

// PermissionUse is a kind of permission in the export with its place in
// the wiki (Target names the rights of the wiki).
type PermissionUse struct {
	Kind  string    `json:"kind"` // space | content
	Type  string    `json:"type"`
	Count int       `json:"count"`
	Wiki  MacroWiki `json:"wiki"`
}

// Element is an element of the bodies with its attributes (names and
// counts) and its place in the wiki.
type Element struct {
	Name       string         `json:"name"`
	Count      int            `json:"count"`
	Attributes map[string]int `json:"attributes,omitempty"`
	Wiki       MacroWiki      `json:"wiki"`
}

// MacroWiki says what shows a macro or an element in the wiki. For an
// element, MissingParameters are its attributes without a place.
type MacroWiki struct {
	// State: mapped, partial, design or missing.
	State  string `json:"state"`
	Target string `json:"target,omitempty"`
	Note   string `json:"note,omitempty"`
	// As: how the macro is converted when it does not become a block of
	// the wiki (unwrap, hidden, restricted, part, element, text, code,
	// language, diagram).
	As string `json:"as,omitempty"`
	// MissingParameters are used parameters without a place in the wiki.
	MissingParameters []string `json:"missing_parameters,omitempty"`
}

// Export describes the package itself.
type Export struct {
	Format      string            `json:"format"`
	Descriptor  map[string]string `json:"descriptor"`
	Entries     int               `json:"entries"`
	EntityBytes int64             `json:"entity_bytes"`
	OtherFiles  []Count           `json:"other_files"`
}

// Count is a name with a number.
type Count struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// ObjectClass is one kind of object in the export with its properties.
type ObjectClass struct {
	Class      string     `json:"class"`
	Package    string     `json:"package,omitempty"`
	Count      int        `json:"count"`
	Properties []Property `json:"properties"`
}

// Property is a property of a kind of object. Kinds counts the shapes of
// its values (int, bool, date, string, ref:Class, collection, empty).
// Values lists the values of enumerations and plugin keys only.
type Property struct {
	Name   string         `json:"name"`
	Count  int            `json:"count"`
	Kinds  map[string]int `json:"kinds"`
	Values map[string]int `json:"values,omitempty"`
}

// ContentCount counts content objects by class and state.
type ContentCount struct {
	Class      string `json:"class"`
	Status     string `json:"status"`
	Current    int    `json:"current"`
	Historical int    `json:"historical"`
}

// BodyCount counts bodies by the class of their owner and their format.
type BodyCount struct {
	Owner  string `json:"owner"`
	Format string `json:"format"`
	Count  int    `json:"count"`
	Bytes  int64  `json:"bytes"`
}

// Macro describes the use of one macro in the export.
type Macro struct {
	Name string `json:"name"`
	// Catalog: "builtin" or "app" (documented), "observed" (met in public
	// sample exports, not researched) or "unknown" (not in the catalog).
	Catalog string `json:"catalog"`
	Title   string `json:"title,omitempty"`
	// App is the app the macro belongs to, as far as the catalog knows;
	// AppAssumed says that this is an assumption from the name.
	App        string `json:"app,omitempty"`
	AppAssumed bool   `json:"app_assumed,omitempty"`
	// Does says in a sentence what the macro does, from the catalog.
	Does string `json:"does,omitempty"`
	Docs string `json:"docs,omitempty"`
	// Uses counts every occurrence, UsesCurrent those in current content
	// (no old versions, drafts or deleted content).
	Uses          int `json:"uses"`
	UsesCurrent   int `json:"uses_current"`
	Bodies        int `json:"bodies"`
	BodiesCurrent int `json:"bodies_current"`
	// Legacy counts occurrences written with the element of the first
	// version of the storage format.
	Legacy    int            `json:"legacy,omitempty"`
	BodyKinds map[string]int `json:"body_kinds"`
	Schema    map[string]int `json:"schema_versions,omitempty"`
	Parents   map[string]int `json:"parents,omitempty"`
	// Queries counts the queries of a list macro by their build: fields,
	// operators and functions, with "x" at the place of every value.
	Queries    map[string]int   `json:"queries,omitempty"`
	Parameters []MacroParameter `json:"parameters"`
	// Undocumented lists used parameters the catalog does not know.
	Undocumented []string `json:"undocumented_parameters,omitempty"`
	// Wiki says what shows the macro in the wiki.
	Wiki MacroWiki `json:"wiki"`
}

// MacroParameter is a parameter of a macro; Kinds counts the shapes of its
// values (empty, bool, int, number, text, reference), never the values.
type MacroParameter struct {
	Name  string         `json:"name"`
	Count int            `json:"count"`
	Kinds map[string]int `json:"kinds"`
}

// Attachments summarises files and their objects.
type Attachments struct {
	Objects      int     `json:"objects"`
	Current      int     `json:"current"`
	Files        int     `json:"files"`
	FileBytes    int64   `json:"file_bytes"`
	Matched      int     `json:"matched"`
	MissingFiles int     `json:"missing_files"`
	OrphanFiles  int     `json:"orphan_files"`
	Extensions   []Count `json:"extensions"`
	MediaTypes   []Count `json:"media_types"`
}

// Finding is something a developer has to look at.
type Finding struct {
	Level   string `json:"level"` // info | warning | blocker
	Code    string `json:"code"`
	Message string `json:"message"`
	Count   int    `json:"count,omitempty"`
}

func quoted(names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = fmt.Sprintf("%q", n)
	}
	return out
}

// SortedCounts turns a map into a list, largest first, then by name.
func SortedCounts(m map[string]int) []Count {
	out := make([]Count, 0, len(m))
	for k, v := range m {
		out = append(out, Count{k, v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	return out
}

var labels = map[string][2]string{ // en, de
	"title":          {"Import helper: analysis of the export", "Import-Helper: Analyse des Exports"},
	"system":         {"System", "System"},
	"readiness":      {"Readiness", "Bereitschaft"},
	"descriptor":     {"Descriptor", "Beschreibung des Exports"},
	"objects":        {"Objects by class", "Objekte nach Klasse"},
	"content":        {"Content by class and state (current / old versions)", "Inhalte nach Klasse und Zustand (aktuell / alte Versionen)"},
	"bodies":         {"Bodies by owner and format", "Inhaltskörper nach Besitzer und Format"},
	"macros":         {"Macros (uses in current content / all uses)", "Makros (Verwendungen in aktuellen Inhalten / alle)"},
	"params":         {"parameters", "Parameter"},
	"elements":       {"Elements of the storage format", "Elemente des Speicherformats"},
	"attachments":    {"Attachments", "Anhänge"},
	"att_line":       {"objects %d (current %d), files %d (%d bytes), matched %d, files missing %d, files without object %d", "Objekte %d (aktuell %d), Dateien %d (%d Bytes), zugeordnet %d, fehlende Dateien %d, Dateien ohne Objekt %d"},
	"findings":       {"Findings", "Befunde"},
	"none":           {"(none)", "(keine)"},
	"readiness_line": {"macros in use: %d mapped, %d partial, %d need a decision, %d missing; kinds of elements without a complete place: %d, kinds of permissions: %d", "genutzte Makros: %d abgebildet, %d teilweise, %d brauchen eine Entscheidung, %d fehlen; Arten von Elementen ohne vollständigen Platz: %d, Arten von Rechten: %d"},
	"readiness_note": {"Macros, the elements of bodies and the kinds of permissions are compared. With -build -allow-gaps the import file is written anyway; what is missing is marked in it.", "Verglichen werden Makros, die Elemente der Inhaltskörper und die Arten von Rechten. Mit -build -allow-gaps wird die Import-Datei trotzdem geschrieben; was fehlt, ist darin markiert."},
	"structure":      {"Structure and permissions (count, kind, type, rights in the wiki)", "Aufbau und Rechte (Anzahl, Art, Typ, Rechte im Wiki)"},
	"st_spaces":      {"spaces %d (archived %d, personal %d)", "Bereiche %d (archiviert %d, persönlich %d)"},
	"st_pages":       {"pages %d, of these with child pages %d (become categories), deepest level %d, most children %d; blog posts %d", "Seiten %d, davon mit Unterseiten %d (werden Kategorien), tiefste Ebene %d, meiste Unterseiten %d; Blog-Beiträge %d"},
	"st_versions":    {"most versions of one object %d; comments %d (replies %d); labels %d (assignments %d)", "meiste Versionen eines Objekts %d; Kommentare %d (Antworten %d); Schlagwörter %d (Zuweisungen %d)"},
	"st_people":      {"users %d, groups %d, memberships %d; templates %d; page restrictions %d", "Benutzer %d, Gruppen %d, Mitgliedschaften %d; Vorlagen %d; Einschränkungen an Seiten %d"},
	"app":            {"app", "App"},
	"assumed":        {"assumed from the name", "aus dem Namen vermutet"},
	"missing_attrs":  {"attributes the wiki does not keep", "Attribute, die das Wiki nicht behält"},
	"missing_params": {"parameters without a place in the wiki", "Parameter ohne Platz im Wiki"},
	"plugins":        {"Plugins found by their traces (state, group, name)", "Plugins, an ihren Spuren erkannt (Zustand, Gruppe, Name)"},
	"pl_evidence":    {"traces", "Spuren"},
	"pl_export":      {"in the export", "im Export"},
	"pl_wiki":        {"wiki", "Wiki"},
	"nocontent":      {"This report contains no content of the export.", "Dieser Bericht enthält keine Inhalte des Exports."},
}

// findingsDE are the German texts of the findings by code; the JSON form
// always carries the English message.
var findingsDE = map[string]string{
	"macros-not-covered":         "Genutzte Makros ohne vollständigen Platz im Wiki (Zustand partial, design oder missing oder mit fehlenden Parametern); die Liste der Makros nennt jedes mit dem, was fehlt",
	"permissions-not-covered":    "Arten von Rechten ohne vollständigen Platz im Wiki; der Abschnitt Aufbau und Rechte nennt jede",
	"elements-not-covered":       "Arten von Elementen in Inhaltskörpern ohne vollständigen Platz im Wiki (Element fehlt, braucht eine Entscheidung, oder das Wiki behält genutzte Attribute nicht); die Liste der Elemente nennt jedes",
	"macros-not-in-catalog":      "Makros, die der Katalog nicht dokumentiert (Katalog „unknown“ oder „observed“: Apps, selbst gebaute oder neuere Makros); jedes braucht Recherche",
	"wiki-markup-bodies":         "Inhaltskörper von Seiten, Beiträgen oder Kommentaren in der alten Wiki-Syntax; sie brauchen eine eigene Umwandlung",
	"unknown-elements":           "Elemente in Inhaltskörpern, die weder HTML noch Teil des Speicherformats sind (Namen nicht gezeigt)",
	"invalid-macro-names":        "Makros, deren Name kein Bezeichner ist (Namen nicht gezeigt)",
	"attachment-files-missing":   "Anhang-Objekte ohne Datei im Ordner der Anhänge",
	"attachment-files-unmatched": "Dateien im Ordner der Anhänge, auf die kein Anhang-Objekt zeigt",
	"no-attachment-files":        "Der Export enthält keine Dateien der Anhänge; bitte mit Anhängen neu exportieren",
	"access-rules-not-in-export": "SICHERHEIT: Ein Plugin, das Inhalte nur bestimmten Personen zeigt, hat Spuren hinterlassen, aber seine Regeln stehen nicht im Export. Welche Seiten geschützt waren, ist nicht erkennbar; beim Import muss ein Mensch entscheiden, wer lesen darf",
	"custom-fields":              "Werte eigener Felder; sie kommen als versteckte Eigenschaften an, und der Import fragt, bevor Leser sie sehen",
	"restricted-by-plugin":       "Beiträge, die ein Plugin nur bestimmten Personen zeigt; sie kommen als Entwurf an, die Regel wird nicht übernommen",
	"restricted-content":         "Inhalte in Shortcodes, die nur bestimmten Personen gezeigt werden; sie stehen in einem markierten Block, den nur Bearbeitende sehen",
	"plugin-types-as-drafts":     "Einträge von Plugin-Typen, die nicht für alle gedacht sind oder eine Funktion brauchen, die dem Wiki fehlt; sie kommen als Entwurf an",
	"builder-layout-not-read":    "Seiten eines Page-Builders, der sein Layout nicht im Inhalt speichert; übernommen wird die Kopie im Inhaltsfeld (kann leer sein)",
	"other-files":                "Dateien neben Objekten, Beschreibung und Anhängen (zum Beispiel Tabellen von Plugins); noch nicht gelesen",
}

// WriteText writes a short readable form of the report in English ("en")
// or German ("de"). The JSON form is the complete one.
func (r *Report) WriteText(w io.Writer, lang string) error {
	col := 0
	if lang == "de" {
		col = 1
	}
	l := func(key string) string { return labels[key][col] }
	var b strings.Builder
	p := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	head := func(key string) { p("\n== %s ==", l(key)) }

	p("%s", l("title"))
	p("%s", l("nocontent"))
	p("%s: %s (%s), %s %s, catalog %s, mapping %s, wiki %s", l("system"), r.System, r.Export.Format, r.Tool.Name, r.Tool.Version, r.Tool.Catalog, r.Tool.Mapping, r.Tool.Capabilities)
	rd := r.Readiness
	p("%s: %s – "+l("readiness_line"), l("readiness"), rd.State, rd.Mapped, rd.Partial, rd.Design, rd.Missing, rd.ElementsOpen, rd.PermissionsOpen)
	p("  %s", l("readiness_note"))

	head("descriptor")
	keys := make([]string, 0, len(r.Export.Descriptor))
	for k := range r.Export.Descriptor {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		p("  %s = %s", k, r.Export.Descriptor[k])
	}

	head("objects")
	for _, o := range r.Objects {
		p("  %8d  %s", o.Count, o.Class)
	}
	head("content")
	for _, c := range r.Content {
		p("  %-28s %-12s %8d / %d", c.Class, c.Status, c.Current, c.Historical)
	}
	head("bodies")
	for _, c := range r.Bodies {
		p("  %-28s %-12s %8d  (%d bytes)", c.Owner, c.Format, c.Count, c.Bytes)
	}
	head("macros")
	if len(r.Macros) == 0 {
		p("  %s", l("none"))
	}
	for _, m := range r.Macros {
		target := m.Wiki.State
		if m.Wiki.Target != "" {
			target += " -> " + m.Wiki.Target
		} else if m.Wiki.As != "" {
			target += " (" + m.Wiki.As + ")"
		}
		p("  %-32s %-8s %8d / %-8d %s", m.Name, m.Catalog, m.UsesCurrent, m.Uses, target)
		if m.App != "" {
			assumed := ""
			if m.AppAssumed {
				assumed = " (" + l("assumed") + ")"
			}
			p("      %s: %s%s", l("app"), m.App, assumed)
		}
		if len(m.Wiki.MissingParameters) > 0 {
			p("      %s: %s", l("missing_params"), strings.Join(quoted(m.Wiki.MissingParameters), ", "))
		}
		if len(m.Parameters) > 0 {
			names := make([]string, len(m.Parameters))
			for i, mp := range m.Parameters {
				names[i] = fmt.Sprintf("%q", mp.Name)
			}
			p("      %s: %s", l("params"), strings.Join(names, ", "))
		}
	}
	head("elements")
	for _, c := range r.Elements {
		target := c.Wiki.State
		if c.Wiki.Target != "" {
			target += " -> " + c.Wiki.Target
		}
		p("  %8d  %-28s %s", c.Count, c.Name, target)
		if len(c.Wiki.MissingParameters) > 0 {
			p("      %s: %s", l("missing_attrs"), strings.Join(quoted(c.Wiki.MissingParameters), ", "))
		}
	}
	head("structure")
	st := r.Structure
	p("  "+l("st_spaces"), st.Spaces, st.SpacesArchived, st.SpacesPersonal)
	p("  "+l("st_pages"), st.Pages, st.PagesWithChildren, st.MaxDepth, st.MaxChildren, st.BlogPosts)
	p("  "+l("st_versions"), st.MaxVersions, st.Comments, st.CommentReplies, st.Labels, st.Labellings)
	p("  "+l("st_people"), st.Users, st.Groups, st.Memberships, st.Templates, st.Restrictions)
	for _, pu := range st.Permissions {
		target := pu.Wiki.State
		if pu.Wiki.Target != "" {
			target += " -> " + pu.Wiki.Target
		}
		p("  %8d  %-8s %-28s %s", pu.Count, pu.Kind, pu.Type, target)
	}
	if len(r.Plugins) > 0 {
		head("plugins")
		for _, pl := range r.Plugins {
			p("  %-8s %-15s %s (%s)", pl.State, pl.Group, pl.Name, pl.ID)
			var ev []string
			for _, c := range SortedCounts(pl.Evidence) {
				ev = append(ev, fmt.Sprintf("%s %d", c.Name, c.Count))
			}
			p("      %s: %s", l("pl_evidence"), strings.Join(ev, ", "))
			p("      %s: %s", l("pl_export"), pl.Export)
			p("      %s: %s", l("pl_wiki"), pl.Wiki)
		}
	}
	head("attachments")
	a := r.Attachments
	p("  "+l("att_line"), a.Objects, a.Current, a.Files, a.FileBytes, a.Matched, a.MissingFiles, a.OrphanFiles)
	head("findings")
	if len(r.Findings) == 0 {
		p("  %s", l("none"))
	}
	for _, f := range r.Findings {
		msg := f.Message
		if de, ok := findingsDE[f.Code]; ok && col == 1 {
			msg = de
		}
		if f.Count > 0 {
			p("  [%s] %s: %s (%d)", f.Level, f.Code, msg, f.Count)
		} else {
			p("  [%s] %s: %s", f.Level, f.Code, msg)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}
