package content

import (
	"context"
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
)

// Variables of templates (decision of the project owner of 22.12.2026):
// a page template marks places with the block variable; creating a page
// from it asks for their values and puts them in (FillTemplate). The body
// is the truth: a template has one variable per name its blocks use, in
// the order of their first place. What a template declares (type, the
// options of a list, whether a value is required) is kept by name; a
// block nobody declared asks for a line of text.

// VariableBody is implemented by element types whose bodies can hold the
// block variable (the Markdown of pages).
type VariableBody interface {
	// VariableNames lists the names of the variable blocks of a body,
	// each once, in the order of their first place.
	VariableNames(body json.RawMessage) ([]string, error)
	// FillVariables puts the values in the places of the blocks: value
	// gives the text of a name (plain text, the type escapes it); a name
	// without a value keeps its block.
	FillVariables(body json.RawMessage, value func(name string) (string, bool)) (json.RawMessage, error)
}

// Limits of variables (inputs of people, checked on the server).
const (
	maxVariableName    = 100   // characters of a name
	maxVariableOptions = 100   // options of a list
	maxVariableOption  = 200   // characters of an option
	maxTextValue       = 1000  // characters of a line of text
	maxTextareaValue   = 20000 // characters of several lines
	variableTypeText   = "text"
	variableTypeArea   = "textarea"
	variableTypeList   = "list"
)

// VariableBlock is the name of the block that marks a variable.
const VariableBlock = "variable"

// checkVariableName checks a name as people see it in the dialog.
func checkVariableName(n string) error {
	ok := n != "" && n == strings.TrimSpace(n) && utf8.ValidString(n) && utf8.RuneCountInString(n) <= maxVariableName
	for _, r := range n {
		ok = ok && !unicode.IsControl(r)
	}
	if !ok {
		return apperr.BadRequest("the name of a variable must have 1 to %d characters, without line breaks", maxVariableName)
	}
	return nil
}

// checkDeclared checks the declared variables of a template.
func checkDeclared(declared []TemplateVariable) (map[string]TemplateVariable, error) {
	if len(declared) > maxTemplateVariables {
		return nil, apperr.BadRequest("at most %d variables per template", maxTemplateVariables)
	}
	byName := make(map[string]TemplateVariable, len(declared))
	for _, v := range declared {
		if err := checkVariableName(v.Name); err != nil {
			return nil, err
		}
		if _, twice := byName[v.Name]; twice {
			return nil, apperr.BadRequest("the variable %q is named twice", v.Name)
		}
		switch v.Type {
		case variableTypeText, variableTypeArea:
			if len(v.Options) > 0 {
				return nil, apperr.BadRequest("variable %q: only a list has options", v.Name)
			}
		case variableTypeList:
			if len(v.Options) == 0 || len(v.Options) > maxVariableOptions {
				return nil, apperr.BadRequest("variable %q: a list needs 1 to %d options", v.Name, maxVariableOptions)
			}
			seen := map[string]bool{}
			for _, o := range v.Options {
				if strings.TrimSpace(o) == "" || strings.ContainsAny(o, "\r\n") || !utf8.ValidString(o) || utf8.RuneCountInString(o) > maxVariableOption {
					return nil, apperr.BadRequest("variable %q: each option needs 1 to %d characters on one line", v.Name, maxVariableOption)
				}
				if seen[o] {
					return nil, apperr.BadRequest("variable %q: the option %q is there twice", v.Name, o)
				}
				seen[o] = true
			}
		default:
			return nil, apperr.BadRequest("variable %q: the type must be text, textarea or list", v.Name)
		}
		byName[v.Name] = v
	}
	return byName, nil
}

// templateVariables gives the variables of a template body: one per name
// its blocks use, with the settings declared for it; a type without
// variable blocks has none (and declaring some is refused).
func templateVariables(t ElementType, body json.RawMessage, declared []TemplateVariable) ([]TemplateVariable, error) {
	byName, err := checkDeclared(declared)
	if err != nil {
		return nil, err
	}
	vb, ok := t.(VariableBody)
	if !ok {
		if len(declared) > 0 {
			return nil, apperr.BadRequest("templates of the type %q have no variables", t.TypeID())
		}
		return []TemplateVariable{}, nil
	}
	names, err := vb.VariableNames(body)
	if err != nil {
		return nil, apperr.BadRequest("invalid body: %v", err)
	}
	if len(names) > maxTemplateVariables {
		return nil, apperr.BadRequest("at most %d variables per template", maxTemplateVariables)
	}
	out := make([]TemplateVariable, 0, len(names))
	for _, n := range names {
		if err := checkVariableName(n); err != nil {
			return nil, err
		}
		v, ok := byName[n]
		if !ok {
			v = TemplateVariable{Name: n, Type: variableTypeText}
		}
		out = append(out, v)
	}
	return out, nil
}

// FillTemplate gives a page template with the values of its variables in
// their places, to create a page from it (the creating checks as usual).
// Unknown names, missing required values, values outside the options of
// a list and values that are too long are refused; a variable without a
// value leaves its place empty.
func (s *Service) FillTemplate(ctx context.Context, id int64, values map[string]string) (*Template, error) {
	list, err := s.Templates(ctx, "", id, 0)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, apperr.NotFound("template")
	}
	tpl := list[0]
	if tpl.Kind != "page" {
		return nil, apperr.BadRequest("only a template of a page has variables")
	}
	if len(values) > maxTemplateVariables {
		return nil, apperr.BadRequest("at most %d variables per template", maxTemplateVariables)
	}
	known := make(map[string]TemplateVariable, len(tpl.Variables))
	for _, v := range tpl.Variables {
		known[v.Name] = v
	}
	clean := make(map[string]string, len(tpl.Variables))
	for name, val := range values {
		v, ok := known[name]
		if !ok {
			return nil, apperr.BadRequest("the template has no variable %q", name)
		}
		val = strings.ReplaceAll(strings.ReplaceAll(val, "\r\n", "\n"), "\r", "\n")
		if !utf8.ValidString(val) {
			return nil, apperr.BadRequest("variable %q: the value is not valid text", name)
		}
		switch v.Type {
		case variableTypeText:
			if strings.Contains(val, "\n") || utf8.RuneCountInString(val) > maxTextValue {
				return nil, apperr.BadRequest("variable %q: up to %d characters on one line", name, maxTextValue)
			}
		case variableTypeArea:
			if utf8.RuneCountInString(val) > maxTextareaValue {
				return nil, apperr.BadRequest("variable %q: up to %d characters", name, maxTextareaValue)
			}
		case variableTypeList:
			if val != "" && !containsString(v.Options, val) {
				return nil, apperr.BadRequest("variable %q: choose one of its options", name)
			}
		}
		clean[name] = val
	}
	for _, v := range tpl.Variables {
		if v.Required && strings.TrimSpace(clean[v.Name]) == "" {
			return nil, apperr.BadRequest("the variable %q needs a value", v.Name)
		}
	}
	t := s.Type(tpl.Type)
	vb, ok := t.(VariableBody)
	if !ok || len(tpl.Variables) == 0 {
		return &tpl, nil
	}
	body, err := vb.FillVariables(tpl.Body, func(name string) (string, bool) {
		if _, declared := known[name]; !declared {
			return "", false
		}
		return clean[name], true
	})
	if err != nil {
		return nil, apperr.BadRequest("invalid body: %v", err)
	}
	tpl.Body = body
	return &tpl, nil
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
