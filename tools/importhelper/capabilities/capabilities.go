// Package capabilities says what the wiki can show: its macros (blocks)
// with their parameters and its element types. The import helper runs on
// hosts without a wiki, so it carries this list with it and compares the
// macros of an export against it.
//
// The list is the file wiki.json. It is written from a running wiki by the
// test TestImportCapabilities in internal/server (with
// EWIKI_UPDATE_CAPABILITIES=1); the same test fails in the CI when the file
// and the wiki differ, so the list can not fall behind. An import file
// names the version of the list it was built with, and the wiki checks
// again when it imports.
package capabilities

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
)

//go:embed wiki.json
var wikiJSON []byte

// List is what the wiki offers to imported content.
type List struct {
	Macros       []Macro       `json:"macros"`
	ElementTypes []ElementType `json:"element_types"`
}

// Macro is a macro of the wiki.
type Macro struct {
	Name    string  `json:"name"`
	Plugin  string  `json:"plugin"`
	HasBody bool    `json:"has_body"`
	Inline  bool    `json:"inline"`
	Parts   bool    `json:"parts"` // the body is split into parts (tabs, columns …)
	Params  []Param `json:"params"`
}

// Param is a parameter of a macro.
type Param struct {
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	Options  []string `json:"options,omitempty"`
	Required bool     `json:"required,omitempty"`
}

// ElementType is a type of element (page, blog, form …).
type ElementType struct {
	ID     string `json:"id"`
	Plugin string `json:"plugin"`
}

// Load returns the list built into the program.
func Load() (*List, error) {
	var l List
	if err := json.Unmarshal(wikiJSON, &l); err != nil {
		return nil, err
	}
	return &l, nil
}

// Version identifies the built-in list (the start of its SHA-256).
func Version() string {
	sum := sha256.Sum256(wikiJSON)
	return hex.EncodeToString(sum[:6])
}

// Encode returns the form of a list that is stored in wiki.json.
func Encode(l *List) ([]byte, error) {
	data, err := json.MarshalIndent(l, "", " ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// Macro returns the macro with this name, or nil.
func (l *List) Macro(name string) *Macro {
	for i := range l.Macros {
		if l.Macros[i].Name == name {
			return &l.Macros[i]
		}
	}
	return nil
}

// Param returns the parameter with this name, or nil.
func (m *Macro) Param(name string) *Param {
	for i := range m.Params {
		if m.Params[i].Name == name {
			return &m.Params[i]
		}
	}
	return nil
}
