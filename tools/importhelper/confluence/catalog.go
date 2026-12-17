package confluence

import (
	_ "embed"
	"encoding/json"
)

// The catalog lists the macros that are known to exist in the source
// system, whether or not an export uses them: name in the storage format,
// title, kind of body, parameters and where this is documented. It is
// built from the public documentation of the vendor and from public sample
// exports (see the sources in the file) and tells the report whether a
// macro of an export is a documented one, one that others have met, or
// one nobody has described yet (an app or an in-house development).

//go:embed catalog/macros.json
var catalogJSON []byte

// Catalog is the content of catalog/macros.json.
type Catalog struct {
	System  string          `json:"system"`
	Version string          `json:"version"`
	Sources []CatalogSource `json:"sources"`
	Macros  []CatalogMacro  `json:"macros"`
	// Unresolved are documented macros whose name in the storage format is
	// not yet confirmed by a source.
	Unresolved []CatalogUnresolved `json:"unresolved"`
}

// CatalogSource is a document the catalog was built from.
type CatalogSource struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

// CatalogMacro describes one macro.
type CatalogMacro struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	// Origin: "builtin" (shipped with the product, documented), "app"
	// (from a named app) or "observed" (seen in public sample exports;
	// vendor and function not researched yet).
	Origin string `json:"origin"`
	// App names the app of a macro with the origin "app"; LikelyApp is an
	// assumption from the name for an "observed" macro.
	App       string `json:"app,omitempty"`
	LikelyApp string `json:"likely_app,omitempty"`
	Body      string `json:"body"` // none | rich-text | plain-text
	// Params are the documented parameters, ParamsSeen further ones that
	// occur in public sample exports.
	Params     []string `json:"params"`
	ParamsSeen []string `json:"params_seen"`
	Does       string   `json:"does"`
	// Listed says whether the current list of macros of the vendor still
	// names the macro.
	Listed bool   `json:"listed"`
	Source string `json:"source"`
}

// CatalogUnresolved is a documented macro without a confirmed name.
type CatalogUnresolved struct {
	Title string `json:"title"`
	Note  string `json:"note"`
}

// LoadCatalog returns the built-in catalog.
func LoadCatalog() (*Catalog, error) {
	var c Catalog
	if err := json.Unmarshal(catalogJSON, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Catalog) byName() map[string]*CatalogMacro {
	m := make(map[string]*CatalogMacro, len(c.Macros))
	for i := range c.Macros {
		m[c.Macros[i].Name] = &c.Macros[i]
	}
	return m
}

func (c *Catalog) sourceURL(id string) string {
	for _, s := range c.Sources {
		if s.ID == id {
			return s.URL
		}
	}
	return ""
}
