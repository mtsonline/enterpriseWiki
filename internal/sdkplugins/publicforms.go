package sdkplugins

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Public forms and confirmation pages of SDK plugins (plan
// plan-sdk-oeffentliche-formulare-technik.md). A public form is a block of
// pages for everyone, guests too, that the host draws itself from a schema
// of plain fields; a confirmation page is a page of the host for a link in
// an e-mail, with a button. Both call a public action of the plugin, never
// with code of the plugin in the browser and never showing text of the
// plugin to the reader: the host's own texts from the manifest.

// maxFormFields bounds the fields of a public form.
const maxFormFields = 10

// maxFormFieldLength is the longest text a field of a public form takes.
const maxFormFieldLength = 1000

// PublicForm is a public form of a usable plugin with its schemas.
type PublicForm struct {
	Plugin   string
	Def      *pluginv1.PublicFormDef
	Fields   *jsonschema.Schema
	Settings *jsonschema.Schema
	// Field is the plain description of each field, in the order of the
	// schema, for drawing the form.
	Field []FormField
	// Action is the public action the form calls.
	Action *pluginv1.Action
	// Notes are the settings of the block the host shows with the form
	// (x-ewiki-show), in the order of the schema.
	Notes []FormNote
}

// FormNote is a setting of a public form's block that the host shows with
// the form when it is not empty, so each block can carry its own texts
// (for example the legal notes of a newsletter sign-up):
//
//   - "intro": a paragraph below the description of the form;
//   - "notice": a paragraph above the button;
//   - "link": a link above the button (https or a path of the wiki), its
//     text the title of the setting;
//   - "label:<field>": the label of that field instead of the manifest's.
//
// Each is plain text, never markup. The plugin gets the settings with
// every submission, so it knows which texts were shown.
type FormNote struct {
	Setting string
	Show    string // "intro", "notice", "link" or "label"
	Field   string // for "label": the field
	Labels  map[string]string
}

const (
	maxNoteLength  = 4000 // characters of a shown setting
	maxNoteLinkLen = 1000 // characters of a link setting
)

// FormField is one field of a public form as the host draws it.
type FormField struct {
	Name     string
	Kind     string // "text", "email" or "bool"
	Required bool
	Max      int
	Labels   map[string]string
	Help     map[string]string
}

// ConfirmPage is a confirmation page of a usable plugin.
type ConfirmPage struct {
	Plugin string
	Def    *pluginv1.ConfirmPageDef
	Action *pluginv1.Action
}

type publicFormEntry struct {
	fields, settings *jsonschema.Schema
	field            []FormField
	notes            []FormNote
}

// checkPublicForms checks the public forms and confirmation pages: names
// in the plugin's namespace, texts in English and German, a public action
// of the plugin, plain fields only, and no path parameter of a form's
// action that the settings do not name.
func checkPublicForms(mf *pluginv1.Manifest) (map[string]publicFormEntry, error) {
	actions := map[string]*pluginv1.Action{}
	for _, a := range mf.GetActions() {
		actions[a.GetId()] = a
	}
	publicAction := func(what, id string) (*pluginv1.Action, error) {
		a := actions[id]
		switch {
		case a == nil:
			return nil, fmt.Errorf("%s: action %q is not an action of the plugin", what, id)
		case !a.GetPublic() || a.GetPermission().GetKey() != "" || a.GetInbound() != nil:
			return nil, fmt.Errorf("%s: action %s must be public (public: true, no permission)", what, id)
		case a.GetMethod() != "POST":
			return nil, fmt.Errorf("%s: action %s must take POST", what, id)
		}
		return a, nil
	}
	texts := func(what string, ts ...*pluginv1.LocalizedText) error {
		for _, t := range ts {
			if t.GetText()["en"] == "" || t.GetText()["de"] == "" {
				return fmt.Errorf("%s: every text needs English and German", what)
			}
		}
		return nil
	}
	out := map[string]publicFormEntry{}
	for _, d := range mf.GetPublicForms() {
		name := d.GetName()
		what := "public form " + name
		switch {
		case !macroLocalRe.MatchString(name):
			return nil, fmt.Errorf("public form %q: a name of lower-case letters, digits, - and _ (at most 31)", name)
		case len(MacroName(mf.GetId(), name)) > 64:
			return nil, fmt.Errorf("%s: the name with the plugin id is longer than 64 characters", what)
		case out[name].fields != nil:
			return nil, fmt.Errorf("%s is listed twice", what)
		}
		for _, m := range mf.GetMacros() {
			if m.GetName() == name {
				return nil, fmt.Errorf("%s: a block of the plugin has the same name", what)
			}
		}
		if err := texts(what, d.GetLabel(), d.GetSubmit(), d.GetDone()); err != nil {
			return nil, err
		}
		a, err := publicAction(what, d.GetAction())
		if err != nil {
			return nil, err
		}
		fields, field, err := formFields(d.GetFields().GetJson())
		if err != nil {
			return nil, fmt.Errorf("%s: fields: %w", what, err)
		}
		settings, err := compileSchema(d.GetSettings().GetJson())
		if err != nil {
			return nil, fmt.Errorf("%s: settings: %w", what, err)
		}
		if err := checkInstanceSettings(mf, what, d.GetSettings().GetJson()); err != nil {
			return nil, err
		}
		named := map[string]bool{}
		for _, p := range schemaParamNames(d.GetSettings().GetJson()) {
			named[p] = true
		}
		for _, p := range pathParamNames(a.GetPath()) {
			if !named[p] {
				return nil, fmt.Errorf("%s: the path parameter %s of action %s is no setting of the form", what, p, a.GetId())
			}
		}
		if settings == nil {
			settings, _ = compileSchema(`{"type": "object", "additionalProperties": false}`)
		}
		notes, err := formNotes(d.GetSettings().GetJson(), field)
		if err != nil {
			return nil, fmt.Errorf("%s: settings: %w", what, err)
		}
		out[name] = publicFormEntry{fields: fields, settings: settings, field: field, notes: notes}
	}
	seen := map[string]bool{}
	for _, d := range mf.GetConfirmPages() {
		name := d.GetName()
		what := "confirmation page " + name
		switch {
		case !macroLocalRe.MatchString(name):
			return nil, fmt.Errorf("confirmation page %q: a name of lower-case letters, digits, - and _ (at most 31)", name)
		case seen[name]:
			return nil, fmt.Errorf("%s is listed twice", what)
		}
		seen[name] = true
		if err := texts(what, d.GetTitle(), d.GetText(), d.GetButton(), d.GetDone(), d.GetFailed()); err != nil {
			return nil, err
		}
		a, err := publicAction(what, d.GetAction())
		if err != nil {
			return nil, err
		}
		if len(pathParamNames(a.GetPath())) > 0 {
			return nil, fmt.Errorf("%s: action %s must have no path parameters (it gets only the token)", what, a.GetId())
		}
	}
	return out, nil
}

// formNotes reads the settings marked x-ewiki-show: each a string with a
// maxLength within the limits (a link with format uri), shown once per
// place and field.
func formNotes(text string, fields []FormField) ([]FormNote, error) {
	if text == "" {
		return nil, nil
	}
	var doc struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, f := range fields {
		known[f.Name] = true
	}
	seen := map[string]bool{}
	var out []FormNote
	for _, name := range schemaParamNames(text) {
		var p struct {
			Type      string `json:"type"`
			Format    string `json:"format"`
			MaxLength *int   `json:"maxLength"`
			Show      string `json:"x-ewiki-show"`
			Title     string `json:"title"`
			I18n      map[string]struct {
				Title string `json:"title"`
			} `json:"x-ewiki-i18n"`
		}
		if err := json.Unmarshal(doc.Properties[name], &p); err != nil {
			return nil, fmt.Errorf("setting %s: %w", name, err)
		}
		if p.Show == "" {
			continue
		}
		show, field, _ := strings.Cut(p.Show, ":")
		limit := maxNoteLength
		switch {
		case show == "label" && !known[field]:
			return nil, fmt.Errorf("setting %s: x-ewiki-show %q names no field of the form", name, p.Show)
		case show == "link":
			limit = maxNoteLinkLen
			if p.Format != "uri" || p.Title == "" {
				return nil, fmt.Errorf("setting %s: a link needs format uri and a title (its text)", name)
			}
		case show != "intro" && show != "notice" && show != "label":
			return nil, fmt.Errorf("setting %s: x-ewiki-show is intro, notice, link or label:<field>", name)
		case show != "label" && field != "":
			return nil, fmt.Errorf("setting %s: x-ewiki-show %q takes no field", name, p.Show)
		}
		switch {
		case p.Type != "string" || p.MaxLength == nil || *p.MaxLength > limit:
			return nil, fmt.Errorf("setting %s: a shown setting is a string with maxLength of at most %d", name, limit)
		case seen[p.Show]:
			return nil, fmt.Errorf("setting %s: x-ewiki-show %q is used twice", name, p.Show)
		}
		seen[p.Show] = true
		labels := map[string]string{"en": p.Title}
		for lang, t := range p.I18n {
			if t.Title != "" {
				labels[lang] = t.Title
			}
		}
		out = append(out, FormNote{Setting: name, Show: show, Field: field, Labels: labels})
	}
	return out, nil
}

// formFields compiles the schema of a public form's fields and describes
// each field: an object of at most maxFormFields properties, each a string
// (format email allowed, at most maxFormFieldLength long) or a boolean.
func formFields(text string) (*jsonschema.Schema, []FormField, error) {
	var doc struct {
		Type       string                     `json:"type"`
		Required   []string                   `json:"required"`
		Properties map[string]json.RawMessage `json:"properties"`
		Additional *bool                      `json:"additionalProperties"`
	}
	if err := json.Unmarshal([]byte(text), &doc); err != nil || doc.Type != "object" || len(doc.Properties) == 0 {
		return nil, nil, fmt.Errorf("a JSON schema of an object with properties")
	}
	if doc.Additional == nil || *doc.Additional {
		return nil, nil, fmt.Errorf("additionalProperties must be false")
	}
	if len(doc.Properties) > maxFormFields {
		return nil, nil, fmt.Errorf("at most %d fields", maxFormFields)
	}
	required := map[string]bool{}
	for _, r := range doc.Required {
		required[r] = true
	}
	var out []FormField
	for _, name := range schemaParamNames(text) {
		var p struct {
			Type        string `json:"type"`
			Format      string `json:"format"`
			MaxLength   *int   `json:"maxLength"`
			Title       string `json:"title"`
			Description string `json:"description"`
			I18n        map[string]struct {
				Title       string `json:"title"`
				Description string `json:"description"`
			} `json:"x-ewiki-i18n"`
		}
		if err := json.Unmarshal(doc.Properties[name], &p); err != nil {
			return nil, nil, fmt.Errorf("field %s: %w", name, err)
		}
		if !macroLocalRe.MatchString(name) {
			return nil, nil, fmt.Errorf("field %q: a name of lower-case letters, digits, - and _", name)
		}
		f := FormField{Name: name, Required: required[name],
			Labels: map[string]string{"en": p.Title, "de": p.I18n["de"].Title},
			Help:   map[string]string{"en": p.Description, "de": p.I18n["de"].Description}}
		switch {
		case p.Type == "string" && (p.Format == "" || p.Format == "email"):
			if p.MaxLength == nil || *p.MaxLength < 1 || *p.MaxLength > maxFormFieldLength {
				return nil, nil, fmt.Errorf("field %s: maxLength from 1 to %d", name, maxFormFieldLength)
			}
			f.Kind, f.Max = "text", *p.MaxLength
			if p.Format == "email" {
				f.Kind = "email"
			}
		case p.Type == "boolean":
			f.Kind = "bool"
		default:
			return nil, nil, fmt.Errorf("field %s: only text, e-mail and yes/no", name)
		}
		if p.Title == "" || p.I18n["de"].Title == "" {
			return nil, nil, fmt.Errorf("field %s: a title in English and German (x-ewiki-i18n.de.title)", name)
		}
		out = append(out, f)
	}
	s, err := compileSchema(text)
	return s, out, err
}

// pathParamNames are the names of the parameters of an action's path.
func pathParamNames(path string) []string {
	var out []string
	for _, seg := range strings.Split(path, "/") {
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			out = append(out, strings.TrimSuffix(strings.TrimPrefix(seg, "{"), "}"))
		}
	}
	return out
}

// PublicForms are the public forms of the usable plugins.
func (m *Manager) PublicForms() []PublicForm {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []PublicForm
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, d := range e.manifest.GetPublicForms() {
			pf := e.forms[d.GetName()]
			out = append(out, PublicForm{Plugin: e.info.ID, Def: d, Fields: pf.fields, Settings: pf.settings, Field: pf.field, Notes: pf.notes,
				Action: actionOf(e.manifest, d.GetAction())})
		}
	}
	return out
}

// ConfirmPages are the confirmation pages of the usable plugins.
func (m *Manager) ConfirmPages() []ConfirmPage {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ConfirmPage
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, d := range e.manifest.GetConfirmPages() {
			out = append(out, ConfirmPage{Plugin: e.info.ID, Def: d, Action: actionOf(e.manifest, d.GetAction())})
		}
	}
	return out
}

func actionOf(mf *pluginv1.Manifest, id string) *pluginv1.Action {
	for _, a := range mf.GetActions() {
		if a.GetId() == id {
			return a
		}
	}
	return nil
}

// schemaParamNames are the properties of a schema in their order, or none.
func schemaParamNames(text string) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	names, err := propertyOrder(text)
	if err != nil {
		return nil
	}
	return names
}
