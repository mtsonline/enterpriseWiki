package content

import (
	"context"
	"encoding/json"
)

// Property types of SDK plugins (plan-sdk-editorbefehle-eigenschaftstypen.md,
// part 1). The properties of pages (plugins/core_properties) offer them
// next to their own types; the source (internal/app/sdkproperties.go) asks
// the plugin to check a value and to give its text and sort key when it is
// saved. What it answers is kept with the value, so lists, filters and
// reports never ask the plugin again, and values stay readable when the
// plugin is gone.

// PropertyType is a property type of an SDK plugin.
type PropertyType struct {
	// ID is "<plugin>.<name>".
	ID           string            `json:"id"`
	Plugin       string            `json:"plugin"`
	Labels       map[string]string `json:"labels"`
	Descriptions map[string]string `json:"descriptions,omitempty"`
}

// PropertyValue is a value of a property type of an SDK plugin as kept:
// the value as the plugin normalised it, its text by language and the key
// it is sorted and filtered by.
type PropertyValue struct {
	Value json.RawMessage   `json:"value"`
	Text  map[string]string `json:"text"`
	Sort  string            `json:"sort"`
}

// PropertyTypeSource gives the property types of SDK plugins.
type PropertyTypeSource interface {
	PropertyTypes() []PropertyType
	// CheckProperty asks the plugin of type id to check and normalise a
	// value (as entered) and to give its text in each of langs and its
	// sort key; a value it refuses is a 400 with its reasons.
	CheckProperty(ctx context.Context, id string, value json.RawMessage, langs []string) (*PropertyValue, error)
}

// SetPropertyTypeSource sets the source of the property types of SDK
// plugins; nil: none.
func (s *Service) SetPropertyTypeSource(src PropertyTypeSource) {
	s.data.mu.Lock()
	defer s.data.mu.Unlock()
	s.data.props = src
}

// PropertyTypeSource returns the source of the property types of SDK
// plugins (nil: none).
func (s *Service) PropertyTypeSource() PropertyTypeSource {
	s.data.mu.RLock()
	defer s.data.mu.RUnlock()
	return s.data.props
}
