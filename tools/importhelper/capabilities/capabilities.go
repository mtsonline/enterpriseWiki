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
	"slices"
	"strings"
)

//go:embed wiki.json
var wikiJSON []byte

// List is what the wiki offers to imported content.
type List struct {
	Macros       []Macro       `json:"macros"`
	ElementTypes []ElementType `json:"element_types"`
	HTML         HTML          `json:"html"`
	Permissions  Permissions   `json:"permissions"`
}

// Permissions are the rights the wiki can grant: the core rights on a
// category (view, edit …) and the named permissions of the core and the
// plugins with their scope (global or category).
type Permissions struct {
	Category []string     `json:"category"`
	Named    []Permission `json:"named"`
}

// Permission is a named permission.
type Permission struct {
	Key   string `json:"key"`
	Scope string `json:"scope"`
}

// Has reports whether the wiki knows a right: a core right on a category
// or the key of a named permission.
func (p *Permissions) Has(right string) bool {
	if slices.Contains(p.Category, right) {
		return true
	}
	return slices.ContainsFunc(p.Named, func(n Permission) bool { return n.Key == right })
}

// HTML says which markup the wiki keeps in the text of a page: the
// elements, and for each element the attributes. It is measured, not
// declared: the test that writes the list passes every pair of ProbeElements
// and ProbeAttributes through the sanitizer of the wiki and records what
// comes out.
type HTML struct {
	Elements   []string            `json:"elements"`
	Attributes map[string][]string `json:"attributes"`
}

// ProbeElements are the HTML elements the list is measured for: everything
// that can occur in the text of a page of a source system.
var ProbeElements = strings.Fields(`a abbr b big blockquote br caption center cite code col colgroup dd del
	details div dl dt em figcaption figure font h1 h2 h3 h4 h5 h6 hr i img ins kbd label li mark ol p pre q s
	samp small span strike strong sub summary sup table tbody td tfoot th thead time tr tt u ul var`)

// ProbeAttributes are the attributes measured on every element, with a
// harmless value each.
var ProbeAttributes = map[string]string{
	"align": "center", "alt": "text", "border": "1", "cellpadding": "2", "cellspacing": "2",
	"cite": "https://example.com/", "class": "example", "colspan": "2", "datetime": "2026-01-01",
	"dir": "ltr", "height": "100", "href": "https://example.com/", "id": "example", "lang": "en",
	"name": "example", "rel": "nofollow", "rowspan": "2", "scope": "col", "span": "2",
	"src": "https://example.com/a.png", "start": "3", "style": "color: #aa0000; background-color: #eeeeee",
	"target": "_blank", "title": "text", "type": "a", "valign": "top", "width": "100",
	// what the wiki writes itself: the free background of a table cell, the
	// info of a code block, the state of a task
	"data-ew-bg": "#aabbcc", "data-lang": "go lines", "data-type": "taskList", "data-checked": "true",
}

// ProbeHTML returns the markup that tests whether the wiki keeps an element
// with an attribute ("" = without one).
func ProbeHTML(element, attr string) string {
	a := ""
	if attr != "" {
		a = " " + attr + `="` + ProbeAttributes[attr] + `"`
	}
	switch element {
	case "br", "hr", "img", "col":
		return "<" + element + a + ">"
	}
	return "<" + element + a + ">text</" + element + ">"
}

// KeepsElement reports whether the wiki keeps an HTML element.
func (h *HTML) KeepsElement(element string) bool {
	return slices.Contains(h.Elements, element)
}

// KeepsAttribute reports whether the wiki keeps an attribute of an element.
func (h *HTML) KeepsAttribute(element, attr string) bool {
	return slices.Contains(h.Attributes[element], attr)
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
