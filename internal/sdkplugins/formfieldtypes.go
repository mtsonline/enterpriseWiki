package sdkplugins

import (
	"context"
	"fmt"
	"slices"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Form field types of SDK plugins (manifest: form_field_types; serves:
// FormFields). A field of this type is a single line of text in a form;
// when the form is submitted the wiki asks the plugin to check and
// normalise the value (ValidateField), without the person who submits.
// Options per field (config) are refused until the form editor offers
// them.

// ServesFormFields is the extension service of form field types.
const ServesFormFields = "FormFields"

// formFieldTypesMax is the most form field types a plugin declares.
const formFieldTypesMax = 20

// FormFieldType is a declared form field type of a usable plugin.
type FormFieldType struct {
	Plugin string
	Def    *pluginv1.NamedDef
}

// ID is the type of the field in a form.
func (t FormFieldType) ID() string { return t.Plugin + "." + t.Def.GetName() }

// checkFormFieldTypes: names once each (as property types), a label in
// English; config, output, patterns, icon and preview refused; serves:
// FormFields.
func checkFormFieldTypes(mf *pluginv1.Manifest) error {
	defs := mf.GetFormFieldTypes()
	if len(defs) == 0 {
		return nil
	}
	if len(defs) > formFieldTypesMax {
		return fmt.Errorf("form_field_types: at most %d", formFieldTypesMax)
	}
	if !slices.Contains(mf.GetServes(), ServesFormFields) {
		return fmt.Errorf("form_field_types need serves: [%s]", ServesFormFields)
	}
	seen := map[string]bool{}
	for _, d := range defs {
		name := d.GetName()
		switch {
		case !propertyTypeRe.MatchString(name):
			return fmt.Errorf("form field type %q: a name of lower-case letters, digits and _ (at most 40)", name)
		case seen[name]:
			return fmt.Errorf("form field type %s is listed twice", name)
		case d.GetLabel().GetText()["en"] == "":
			return fmt.Errorf("form field type %s: a label in English is required", name)
		case d.GetConfig().GetJson() != "" || d.GetOutput().GetJson() != "" || len(d.GetPatterns()) > 0 || d.GetIcon() != "" || d.GetPreview():
			return fmt.Errorf("form field type %s: options (config), output, patterns, icon and preview are not offered for form field types yet", name)
		}
		seen[name] = true
	}
	return nil
}

// FormFieldTypes lists the form field types of the usable plugins.
func (m *Manager) FormFieldTypes() []FormFieldType {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []FormFieldType
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, d := range e.manifest.GetFormFieldTypes() {
			out = append(out, FormFieldType{Plugin: e.info.ID, Def: d})
		}
	}
	return out
}

// ValidateField asks the plugin to check and normalise a value of one of
// its form field types, without a person.
func (m *Manager) ValidateField(ctx context.Context, pluginID string, req *pluginv1.ValidateFieldRequest) (*pluginv1.ValidateFieldResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.ValidateField(ctx, req)
}
