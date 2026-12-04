package confluence

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/mtsonline/enterprisewiki/tools/importhelper/capabilities"
)

// The mapping says for every macro of the source system what shows it in
// the wiki: which macro of the wiki, which parameter goes where, and what
// is missing. It is the place where a developer records a decision; the
// report reads it to say what an export still needs. Its states:
//
//	mapped   a macro of the wiki exists and every parameter has a place
//	partial  a macro of the wiki exists, parameters or values are missing
//	design   needs a decision or the design of the conversion
//	missing  nothing in the wiki shows this
//
// A macro without an entry counts as missing. The conversion (convert.go)
// follows the mapping.

//go:embed mapping.json
var mappingJSON []byte

// Mapping is the content of mapping.json.
type Mapping struct {
	Version string         `json:"version"`
	Macros  []MacroMapping `json:"macros"`
}

// MacroMapping maps one macro of the source system.
type MacroMapping struct {
	Source string `json:"source"`
	State  string `json:"state"`
	Target string `json:"target"`
	// Params: parameter of the source -> parameter of the target, or
	// DroppedParam for a parameter that has no effect in the wiki. A
	// parameter that is not listed is missing.
	Params map[string]string `json:"params"`
	// Set are parameters of the target with a fixed value.
	Set  map[string]string `json:"set"`
	Note string            `json:"note"`

	// As says how the macro is converted when it does not simply become
	// the block Target (see the As… constants).
	As string `json:"as,omitempty"`
	// Parts: the macros with these names inside the body become the parts
	// of the target; the parameter Title of each is the heading of its part.
	Parts *PartsMapping `json:"parts,omitempty"`
	// BodyTo names the parameter of the target that gets the plain body.
	BodyTo string `json:"body_to,omitempty"`
	// Values translates the values of a parameter of the source (lower
	// case) into values of the wiki; "*" stands for every other value.
	Values map[string]map[string]string `json:"values,omitempty"`
	// Element is the HTML element for AsElement; Text the text for AsText;
	// Lang the language for AsLanguage ("" = the parameter "language").
	Element string `json:"element,omitempty"`
	Text    string `json:"text,omitempty"`
	Lang    string `json:"lang,omitempty"`
	// Preview: the parameters that name the file a diagram is stored in;
	// the picture of the diagram is the file with this name and ".png".
	Preview []string `json:"preview,omitempty"`
	// Derived are parameters of the target whose value follows from the
	// value of a parameter of the source, for example the colour of a
	// status from its text when the source keeps the colours outside the
	// page.
	Derived map[string]Derivation `json:"derived,omitempty"`
}

// Derivation gives a parameter of the target its value from a parameter
// of the source: Values translates the value (lower case); "*" stands for
// every other value. A value without a translation leaves the parameter
// of the target as it is.
type Derivation struct {
	From   string            `json:"from"`
	Values map[string]string `json:"values"`
}

// PartsMapping says which macros inside a macro are its parts.
type PartsMapping struct {
	Macros []string `json:"macros"`
	Title  string   `json:"title"`
	// Link names the parameter of a part that holds the address the whole
	// part leads to (a card that is a link); the part ends with this link.
	Link string `json:"link,omitempty"`
}

// The ways a macro is converted besides becoming a block of the wiki.
const (
	AsUnwrap     = "unwrap"     // only its body is kept: the macro has no effect in the wiki
	AsHidden     = "hidden"     // kept in the page but not shown (import-missing with hidden)
	AsRestricted = "restricted" // limited who sees the body: shown to editors only until decided
	AsPart       = "part"       // a part of the macro around it; converted there
	AsElement    = "element"    // an HTML element around the body
	AsText       = "text"       // a fixed text
	AsCode       = "code"       // the plain body as a code block
	AsLanguage   = "language"   // the content of the page in one language
	AsDiagram    = "diagram"    // a diagram stored in a file; its picture is shown
	AsMarkdown   = "markdown"   // Markdown in the plain body; converted like the rest of the page
	AsPages      = "pages"      // every page the body links to becomes a part of the target that shows this page
)

// DroppedParam marks a parameter that is left out on purpose.
const DroppedParam = "-"

// The states of a mapping.
const (
	StateMapped  = "mapped"
	StatePartial = "partial"
	StateDesign  = "design"
	StateMissing = "missing"
)

// The mapping of elements does the same for the elements of the storage
// format that are not HTML (links, images, tasks, layouts …). HTML elements
// need no entry: the list of capabilities says which the wiki keeps.

//go:embed elements.json
var elementsJSON []byte

// ElementMapping maps one element of the storage format. State is one of
// the states of a macro, or StateMacro for the parts of a macro.
type ElementMapping struct {
	Element string `json:"element"`
	State   string `json:"state"`
	Target  string `json:"target"`
	Note    string `json:"note"`
}

// StateMacro marks the elements a macro is written with; the list of
// macros says what shows them.
const StateMacro = "macro"

// LoadElementMapping returns the built-in mapping of elements by name.
func LoadElementMapping() (map[string]*ElementMapping, error) {
	var f struct {
		Elements []ElementMapping `json:"elements"`
	}
	if err := json.Unmarshal(elementsJSON, &f); err != nil {
		return nil, err
	}
	out := make(map[string]*ElementMapping, len(f.Elements))
	for i := range f.Elements {
		out[f.Elements[i].Element] = &f.Elements[i]
	}
	return out, nil
}

// The mapping of permissions does the same for the permissions on spaces
// (and the global ones a site backup holds) and for the restrictions of
// single pages: which rights of the wiki each becomes.

//go:embed permissions.json
var permissionsJSON []byte

// PermissionMapping maps one permission of the source. Kind is "space" or
// "content" (restriction of a page).
type PermissionMapping struct {
	Kind   string   `json:"kind"`
	Type   string   `json:"type"`
	State  string   `json:"state"`
	Rights []string `json:"rights"`
	Note   string   `json:"note"`
}

// LoadPermissionMapping returns the built-in mapping of permissions.
func LoadPermissionMapping() ([]PermissionMapping, error) {
	var f struct {
		Permissions []PermissionMapping `json:"permissions"`
	}
	if err := json.Unmarshal(permissionsJSON, &f); err != nil {
		return nil, err
	}
	return f.Permissions, nil
}

// LoadMapping returns the built-in mapping.
func LoadMapping() (*Mapping, error) {
	var m Mapping
	if err := json.Unmarshal(mappingJSON, &m); err != nil {
		return nil, err
	}
	if len(siteMacros) > 0 {
		// the mapping of the site wins over the built-in one
		own := map[string]bool{}
		for _, mm := range siteMacros {
			own[mm.Source] = true
		}
		kept := m.Macros[:0]
		for _, mm := range m.Macros {
			if !own[mm.Source] {
				kept = append(kept, mm)
			}
		}
		m.Macros = append(kept, siteMacros...)
		m.Version += "+site"
	}
	return &m, nil
}

// siteMacros is the mapping of one site (see UseSiteMapping).
var siteMacros []MacroMapping

// siteMacro reports whether the mapping of the site names a macro.
func siteMacro(name string) bool {
	for i := range siteMacros {
		if siteMacros[i].Source == name {
			return true
		}
	}
	return false
}

// maxSiteMappingBytes limits the file with the mapping of a site.
const maxSiteMappingBytes = 4 << 20

// UseSiteMapping adds the mapping of one site to the built-in mapping.
//
// Every Confluence site has macros of its own (user macros written by its
// administrators) that no public list knows. Their names say something
// about the site, so they do not belong into the built-in mapping. The
// file has the form of the built-in mapping ({"macros": […]}) and is
// checked against the wiki like it; an entry for a macro the built-in
// mapping knows replaces that one.
func UseSiteMapping(path string, wiki *capabilities.List) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.Size() > maxSiteMappingBytes {
		return fmt.Errorf("site mapping: the file is larger than %d bytes", maxSiteMappingBytes)
	}
	data, err := os.ReadFile(path) // #nosec G304 -- the file the operator named on the command line
	if err != nil {
		return err
	}
	var m Mapping
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields() // a misspelled field must not be ignored silently
	if err := dec.Decode(&m); err != nil {
		return fmt.Errorf("site mapping: %w", err)
	}
	if problems := m.Check(wiki); len(problems) > 0 {
		return fmt.Errorf("site mapping: %s", strings.Join(problems, "; "))
	}
	siteMacros = m.Macros
	return nil
}

func (m *Mapping) bySource() map[string]*MacroMapping {
	out := make(map[string]*MacroMapping, len(m.Macros))
	for i := range m.Macros {
		out[m.Macros[i].Source] = &m.Macros[i]
	}
	return out
}

// Check compares the mapping with what the wiki offers: every target and
// every target parameter must exist, and a macro can only be "mapped" when
// it has a target. It returns one message per problem.
func (m *Mapping) Check(wiki *capabilities.List) []string {
	var problems []string
	seen := map[string]bool{}
	for _, mm := range m.Macros {
		bad := func(format string, a ...any) {
			problems = append(problems, mm.Source+": "+fmt.Sprintf(format, a...))
		}
		if seen[mm.Source] {
			bad("listed twice")
		}
		seen[mm.Source] = true
		switch mm.As {
		case "", AsUnwrap, AsHidden, AsRestricted, AsPart, AsText, AsCode, AsLanguage, AsDiagram, AsMarkdown:
		case AsPages:
			if t := wiki.Macro(mm.Target); t == nil || !t.Parts || wiki.Macro("include") == nil {
				bad("the way %q needs a target with parts and the macro include of the wiki", mm.As)
			}
		case AsElement:
			if !wiki.HTML.KeepsElement(mm.Element) {
				bad("the wiki does not keep the element %q", mm.Element)
			}
		default:
			bad("unknown way of conversion %q", mm.As)
		}
		switch mm.State {
		case StateMapped, StatePartial:
			if mm.Target == "" && mm.As == "" {
				bad("state %s without a target", mm.State)
			}
		case StateDesign, StateMissing:
		default:
			bad("unknown state %q", mm.State)
		}
		if mm.Target == "" {
			if len(mm.Params)+len(mm.Set) > 0 {
				bad("parameters without a target")
			}
			continue
		}
		target := wiki.Macro(mm.Target)
		if target == nil {
			bad("the wiki has no macro %q", mm.Target)
			continue
		}
		for from, to := range mm.Params {
			if to != DroppedParam && target.Param(to) == nil {
				bad("parameter %q: the macro %s of the wiki has no parameter %q", from, mm.Target, to)
			}
		}
		for to := range mm.Set {
			if target.Param(to) == nil {
				bad("the macro %s of the wiki has no parameter %q", mm.Target, to)
			}
		}
		if mm.BodyTo != "" && target.Param(mm.BodyTo) == nil {
			bad("the macro %s of the wiki has no parameter %q for the body", mm.Target, mm.BodyTo)
		}
		if mm.Parts != nil && !target.Parts {
			bad("the macro %s of the wiki has no parts", mm.Target)
		}
		for to, d := range mm.Derived {
			p := target.Param(to)
			if p == nil {
				bad("derived parameter: the macro %s of the wiki has no parameter %q", mm.Target, to)
				continue
			}
			for _, v := range d.Values {
				if len(p.Options) > 0 && !slices.Contains(p.Options, v) {
					bad("derived parameter %q: %q is not an option of %s/%s", to, v, mm.Target, to)
				}
			}
		}
		for from, values := range mm.Values {
			to := mm.Params[from]
			p := target.Param(to)
			if p == nil {
				bad("values for parameter %q, which has no place", from)
				continue
			}
			for _, v := range values {
				if len(p.Options) > 0 && !slices.Contains(p.Options, v) {
					bad("parameter %q: %q is not an option of %s/%s", from, v, mm.Target, to)
				}
			}
		}
	}
	return problems
}
