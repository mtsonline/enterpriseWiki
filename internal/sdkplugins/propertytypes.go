package sdkplugins

import (
	"context"
	"fmt"
	"regexp"
	"slices"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Property types of SDK plugins (manifest: property_types; plan
// plan-sdk-editorbefehle-eigenschaftstypen.md, part 1): the plugin checks
// and normalises a value (ValidateValue) and gives its text and sort key
// (FormatValue). The wiki asks when a value is saved, without a person,
// and keeps what the plugin answered, so lists, filters and reports never
// ask the plugin again.

// ServesPropertyTypes is the extension service of property types.
const ServesPropertyTypes = "PropertyTypes"

// propertyTypesMax is the most property types a plugin declares.
const propertyTypesMax = 20

// propertyTypeRe: the name of a type, the last part of its id
// "<plugin>.<name>".
var propertyTypeRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// PropertyType is a declared property type of a usable plugin.
type PropertyType struct {
	Plugin string
	Def    *pluginv1.NamedDef
}

// ID is the id of the type in the wiki.
func (t PropertyType) ID() string { return t.Plugin + "." + t.Def.GetName() }

// checkPropertyTypes: names once each, a label in English, no options
// (config: not offered yet); serves: PropertyTypes.
func checkPropertyTypes(mf *pluginv1.Manifest) (map[string]bool, error) {
	defs := mf.GetPropertyTypes()
	if len(defs) == 0 {
		return nil, nil
	}
	if len(defs) > propertyTypesMax {
		return nil, fmt.Errorf("property_types: at most %d", propertyTypesMax)
	}
	if !slices.Contains(mf.GetServes(), ServesPropertyTypes) {
		return nil, fmt.Errorf("property_types need serves: [%s]", ServesPropertyTypes)
	}
	out := map[string]bool{}
	for _, d := range defs {
		name := d.GetName()
		if !propertyTypeRe.MatchString(name) {
			return nil, fmt.Errorf("property type %q: a name of lower-case letters, digits and _ (at most 40)", name)
		}
		if out[name] {
			return nil, fmt.Errorf("property type %s is listed twice", name)
		}
		if d.GetLabel().GetText()["en"] == "" {
			return nil, fmt.Errorf("property type %s: a label in English is required", name)
		}
		if d.GetConfig().GetJson() != "" || d.GetOutput().GetJson() != "" || len(d.GetPatterns()) > 0 {
			return nil, fmt.Errorf("property type %s: options (config), output and patterns are not offered for property types yet", name)
		}
		out[name] = true
	}
	return out, nil
}

// PropertyTypes lists the property types of the usable plugins.
func (m *Manager) PropertyTypes() []PropertyType {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []PropertyType
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, d := range e.manifest.GetPropertyTypes() {
			out = append(out, PropertyType{Plugin: e.info.ID, Def: d})
		}
	}
	return out
}

// ValidateValue asks the plugin to check and normalise a value.
func (m *Manager) ValidateValue(ctx context.Context, pluginID string, req *pluginv1.ValidateValueRequest) (*pluginv1.ValidateValueResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.ValidateValue(ctx, req)
}

// FormatValue asks the plugin for the text and the sort key of a value.
func (m *Manager) FormatValue(ctx context.Context, pluginID string, req *pluginv1.FormatValueRequest) (*pluginv1.FormatValueResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.FormatValue(ctx, req)
}
