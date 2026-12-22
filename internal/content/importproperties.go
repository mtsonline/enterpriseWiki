package content

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
)

// ErrNoProperties is the answer of ImportProperties without the plugin of
// properties.
var ErrNoProperties = errors.New("properties are not available in this wiki")

// ImportedProperty is a property of an element of the full import, with
// its type found by the import (decisions of the project owner of
// 21.12.2026) and its value in the form of that type.
type ImportedProperty struct {
	Key   string
	Label string
	Group string
	Type  string
	Value json.RawMessage
	// Hidden: the source did not show it to readers; it is kept for the
	// editors of the page only (plugin_prop_hidden)
	Hidden bool
	// Choices of a status (Type "status"): all values of the key in the
	// category with their colours; the import defines the status there
	// with them (decision of 22.12.2026)
	Choices []ImportedChoice
}

// ImportedChoice is a value of an imported status with its colour (a
// colour of the palette or #rrggbb).
type ImportedChoice struct {
	Value string
	Color string
}

// ImportedProperties are the properties of one element of the import.
type ImportedProperties struct {
	Run        int64
	ElementID  int64 // 0 in the test run
	CategoryID int64
	Type       string // the element type
	// OwnCategory: the run created the category of the element, so free
	// properties are allowed there (decision of 21.12.2026)
	OwnCategory bool
	Props       []ImportedProperty
	Test        bool
}

// PropertyImporter writes the properties of an imported element.
type PropertyImporter func(ctx context.Context, in ImportedProperties) error

// propertyImporter is the writer of imported properties and its plugin.
type propertyImporter struct {
	pluginID string
	write    PropertyImporter
}

// SetPropertyImporter sets the writer of imported properties (the plugin
// of properties, when it starts).
func (s *Service) SetPropertyImporter(pluginID string, f PropertyImporter) {
	s.propertyImporter.Store(&propertyImporter{pluginID: pluginID, write: f})
}

// ImportProperties writes the properties of an imported element through
// the plugin of properties, with the checks of a value entered by hand and
// without anything sent outside.
func (s *Service) ImportProperties(ctx context.Context, in ImportedProperties) error {
	pi := s.propertyImporter.Load()
	if pi == nil || pi.write == nil || !s.pluginOn(pi.pluginID) {
		return ErrNoProperties
	}
	if in.Run == 0 {
		return apperr.BadRequest("imported properties need their run")
	}
	return pi.write(WithImporting(ctx, in.Run), in)
}
