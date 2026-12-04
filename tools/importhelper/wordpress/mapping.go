package wordpress

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

// Mapping says what becomes of one block of the block editor ("wp:name")
// or one shortcode ("[name]") in the wiki.
type Mapping struct {
	Source string `json:"source"`
	// State: mapped (same function), partial (content kept, part of the
	// look or function lost), design (the wiki plans a counterpart),
	// missing (no counterpart).
	State string `json:"state"`
	// As names the way of the conversion, see the constants.
	As string `json:"as"`
	// Target is the block of the wiki for AsMacro; Set its fixed settings.
	Target string            `json:"target,omitempty"`
	Set    map[string]string `json:"set,omitempty"`
	Note   string            `json:"note,omitempty"`
}

// The ways of the conversion.
const (
	AsHTML    = "html"    // the HTML of the block, as far as the wiki keeps it
	AsDrop    = "drop"    // only spacing or a break: nothing
	AsGrid    = "grid"    // columns become the parts of a grid
	AsButton  = "button"  // a link shown as a button
	AsRaw     = "raw"     // HTML written by hand, kept apart for a decision
	AsMacro   = "macro"   // a block of the wiki that builds the same list or field
	AsEmbed   = "embed"   // a page of another site: kept as a link in a marked block
	AsMissing = "missing" // a marked block with the settings and the content
)

//go:embed mapping.json
var mappingJSON []byte

// MappingFile is the list of mappings with its version.
type MappingFile struct {
	Version string    `json:"version"`
	Entries []Mapping `json:"entries"`
}

// LoadMapping reads the built-in list and checks it.
func LoadMapping() (*MappingFile, map[string]*Mapping, error) {
	var f MappingFile
	if err := json.Unmarshal(mappingJSON, &f); err != nil {
		return nil, nil, fmt.Errorf("mapping: %w", err)
	}
	states := map[string]bool{"mapped": true, "partial": true, "design": true, "missing": true}
	ways := map[string]bool{AsHTML: true, AsDrop: true, AsGrid: true, AsButton: true, AsRaw: true, AsMacro: true, AsEmbed: true, AsMissing: true}
	by := map[string]*Mapping{}
	for i := range f.Entries {
		m := &f.Entries[i]
		switch {
		case m.Source == "" || by[m.Source] != nil:
			return nil, nil, fmt.Errorf("mapping: entry %d has no name or a name used twice (%q)", i, m.Source)
		case !states[m.State] || !ways[m.As]:
			return nil, nil, fmt.Errorf("mapping: %s has an unknown state or way", m.Source)
		case (m.As == AsMacro) != (m.Target != ""):
			return nil, nil, fmt.Errorf("mapping: %s: a target belongs to the way %q and only to it", m.Source, AsMacro)
		}
		by[m.Source] = m
	}
	return &f, by, nil
}
