package wordpress

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"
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
	// Params of a shortcode: setting of the wiki block (or role of the
	// way: text, link, title, image, ids, address) -> names of the settings
	// of the source that can hold it, divided by "|"; the first one set wins.
	Params map[string]string `json:"params,omitempty"`
	// Parts names the shortcodes inside that are the parts of this one
	// (columns of a row, panels of an accordion), divided by "|".
	Parts string `json:"parts,omitempty"`
	// EditorsOnly marks a block whose settings may name what only editors
	// saw in the source (the recipients of a form): the marked block it
	// stays is shown to editors only until a person has decided.
	EditorsOnly bool `json:"editors_only,omitempty"`
	// Inline marks a shortcode that stands in the middle of a sentence (a
	// decorated word, a hidden e-mail address).
	Inline bool   `json:"inline,omitempty"`
	Note   string `json:"note,omitempty"`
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
	// ways of shortcodes only
	AsRestricted = "restricted" // limits who sees its content: a marked block shown to editors only
	AsHeading    = "heading"    // a heading from a setting
	AsTitled     = "titled"     // a title from a setting, then the content
	AsImage      = "image"      // a picture of the media library by number or address
	AsGallery    = "gallery"    // pictures of the media library by their numbers
	AsParts      = "parts"      // a block of the wiki with parts (tabs, accordion) from the shortcodes inside
	AsCode       = "code"       // its content is code, shown as it is written
	AsMath       = "math"       // its content is a formula in the notation of TeX
	AsColumn     = "column"     // a column without a container: neighbours become the parts of a grid
)

//go:embed mapping.json
var mappingJSON []byte

// MappingFile is the list of mappings with its version.
type MappingFile struct {
	Version string    `json:"version"`
	Entries []Mapping `json:"entries"`
}

// LoadMapping returns the built-in list, checked.
func LoadMapping() (*MappingFile, map[string]*Mapping, error) {
	l := loadedMapping()
	return l.file, l.by, l.err
}

type mappingResult struct {
	file *MappingFile
	by   map[string]*Mapping
	err  error
}

var loadedMapping = sync.OnceValue(func() mappingResult {
	f, by, err := readMapping()
	return mappingResult{f, by, err}
})

func readMapping() (*MappingFile, map[string]*Mapping, error) {
	var f MappingFile
	if err := json.Unmarshal(mappingJSON, &f); err != nil {
		return nil, nil, fmt.Errorf("mapping: %w", err)
	}
	states := map[string]bool{"mapped": true, "partial": true, "design": true, "missing": true}
	ways := map[string]bool{AsHTML: true, AsDrop: true, AsGrid: true, AsButton: true, AsRaw: true, AsMacro: true, AsEmbed: true, AsMissing: true,
		AsRestricted: true, AsHeading: true, AsTitled: true, AsImage: true, AsGallery: true, AsParts: true, AsMath: true, AsColumn: true, AsCode: true}
	by := map[string]*Mapping{}
	for i := range f.Entries {
		m := &f.Entries[i]
		switch {
		case m.Source == "" || by[m.Source] != nil:
			return nil, nil, fmt.Errorf("mapping: entry %d has no name or a name used twice (%q)", i, m.Source)
		case !states[m.State] || !ways[m.As]:
			return nil, nil, fmt.Errorf("mapping: %s has an unknown state or way", m.Source)
		case (m.As == AsMacro || m.As == AsParts) != (m.Target != ""):
			return nil, nil, fmt.Errorf("mapping: %s: a target belongs to the ways %q and %q and only to them", m.Source, AsMacro, AsParts)
		case m.As == AsGrid && m.Source[0] != '[':
			// a row of blocks: its columns are the block "column" unless parts names others
		case (m.As == AsParts || m.As == AsGrid) != (m.Parts != ""):
			return nil, nil, fmt.Errorf("mapping: %s: parts belong to a shortcode with the way %q or %q", m.Source, AsParts, AsGrid)
		}
		by[m.Source] = m
	}
	return &f, by, nil
}
