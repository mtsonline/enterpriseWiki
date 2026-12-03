package confluence

import (
	_ "embed"
	"encoding/json"
	"fmt"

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
// A macro without an entry counts as missing. The mapping names targets
// only; the conversion itself is a later step.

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
}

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
	return &m, nil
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
		switch mm.State {
		case StateMapped, StatePartial:
			if mm.Target == "" {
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
	}
	return problems
}
