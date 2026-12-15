package content

import "context"

// Form field types of extensions (SDK plugins, manifest:
// form_field_types): a field of a form whose value the extension checks
// and normalises when a form is submitted. The forms plugin offers them
// as single-line text fields with the type "<plugin>.<name>".

// FormFieldType is a form field type of an extension.
type FormFieldType struct {
	ID     string            `json:"id"`
	Labels map[string]string `json:"labels"`
}

// FormFieldTypeSource gives the form field types of extensions and checks
// their values: norm is the value to keep, problems the reasons a value is
// refused (in the language lang); err when the extension does not answer.
type FormFieldTypeSource interface {
	FormFieldTypes() []FormFieldType
	ValidateFormField(ctx context.Context, typ, value, lang string) (norm string, problems []string, err error)
}

// SetFormFieldTypeSource sets the source of form field types of extensions.
func (s *Service) SetFormFieldTypeSource(src FormFieldTypeSource) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.formFieldTypes = src
}

// FormFieldTypeSource returns the source of form field types of
// extensions (nil: none).
func (s *Service) FormFieldTypeSource() FormFieldTypeSource {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.formFieldTypes
}
