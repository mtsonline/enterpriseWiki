package sdkplugins

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/mtsonline/enterprisewiki/internal/content"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// The plugin's own values on elements (manifest: element_data; plan
// plan-sdk-elementdaten-technik.md). The wiki keeps them as data of
// blocks (content/plugindata.go): one value per element and key, a flat
// JSON object. Its schema becomes the fields of a kind "<plugin>.<key>":
//
//	string                      text (long above 500 characters)
//	string with enum            choice
//	string, format date         day
//	string, format date-time    time
//	number, integer             number
//	boolean                     bool
//	array of strings            list
//	integer, x-ewiki-type       person or page (the number of an account or a page)
//
// A field with "x-ewiki-column" (state, day, at, person, num, ref, label)
// is also kept in that indexed column and shown in reports; the other
// fields are only the plugin's. "title" (English) and "x-ewiki-i18n"
// ({"de": {"title": …}}, as in the schemas of macros) name a field and the
// kind; the fields keep the order of the schema. What does not translate is
// refused when the plugin loads, so a value never holds more than its
// fields.

// elementKeyRe: the key of a value, also the last part of its kind.
var elementKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// elementDataMax is the most keys a plugin declares; elementFieldsMax the
// most fields of one key.
const (
	elementDataMax   = 20
	elementFieldsMax = 50
)

// elementDataDef is a checked key of element_data.
type elementDataDef struct {
	schema *jsonschema.Schema
	kind   content.DataKind
}

// i18nTitles are the titles of a schema by language (x-ewiki-i18n, as in
// the schemas of macros and element types).
type i18nTitles map[string]struct {
	Title string `json:"title"`
}

// schemaProp is the part of a JSON schema of a field that translates.
type schemaProp struct {
	Type      any        `json:"type"`
	Format    string     `json:"format"`
	Enum      []any      `json:"enum"`
	MaxLength int        `json:"maxLength"`
	Title     string     `json:"title"`
	I18n      i18nTitles `json:"x-ewiki-i18n"`
	EwikiType string     `json:"x-ewiki-type"`
	Column    string     `json:"x-ewiki-column"`
	Items     *struct {
		Type any `json:"type"`
	} `json:"items"`
}

// checkElementData checks the keys of element_data and translates their
// schemas into kinds of data.
func checkElementData(mf *pluginv1.Manifest) (map[string]elementDataDef, error) {
	defs := mf.GetElementData()
	if len(defs) > elementDataMax {
		return nil, fmt.Errorf("element_data: at most %d keys", elementDataMax)
	}
	out := map[string]elementDataDef{}
	for _, d := range defs {
		key := d.GetKey()
		if !elementKeyRe.MatchString(key) {
			return nil, fmt.Errorf("element_data %q: a key of lower-case letters, digits and _ (at most 40)", key)
		}
		if _, ok := out[key]; ok {
			return nil, fmt.Errorf("element_data %s is listed twice", key)
		}
		text := d.GetSchema().GetJson()
		s, err := compileSchema(text)
		if err != nil {
			return nil, fmt.Errorf("element_data %s: schema: %w", key, err)
		}
		if s == nil {
			return nil, fmt.Errorf("element_data %s: a schema is required", key)
		}
		k, err := elementKind(mf.GetId(), key, text)
		if err != nil {
			return nil, fmt.Errorf("element_data %s: %w", key, err)
		}
		k.Portable = d.GetPortable()
		if err := content.CheckPluginKind(mf.GetId(), &k); err != nil {
			return nil, fmt.Errorf("element_data %s: %w", key, err)
		}
		out[key] = elementDataDef{schema: s, kind: k}
	}
	return out, nil
}

// elementKind translates the schema of a key into a kind of data.
func elementKind(pluginID, key, text string) (content.DataKind, error) {
	var top struct {
		Type       string                     `json:"type"`
		Title      string                     `json:"title"`
		I18n       i18nTitles                 `json:"x-ewiki-i18n"`
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
		Additional *bool                      `json:"additionalProperties"`
	}
	if err := json.Unmarshal([]byte(text), &top); err != nil || top.Type != "object" {
		return content.DataKind{}, fmt.Errorf("the schema must describe an object (\"type\": \"object\")")
	}
	if top.Additional == nil || *top.Additional {
		return content.DataKind{}, fmt.Errorf("the schema needs \"additionalProperties\": false (a value holds only its fields)")
	}
	if len(top.Properties) == 0 || len(top.Properties) > elementFieldsMax {
		return content.DataKind{}, fmt.Errorf("the schema has between 1 and %d properties", elementFieldsMax)
	}
	k := content.DataKind{Kind: pluginID + "." + key, Version: 1, Labels: labels(top.I18n, top.Title, key)}
	names, err := propertyOrder(text)
	if err != nil {
		return content.DataKind{}, err
	}
	for _, name := range names {
		var p schemaProp
		dec := json.NewDecoder(bytes.NewReader(top.Properties[name]))
		if err := dec.Decode(&p); err != nil {
			return content.DataKind{}, fmt.Errorf("property %s: %w", name, err)
		}
		f, err := elementField(name, p)
		if err != nil {
			return content.DataKind{}, fmt.Errorf("property %s: %w", name, err)
		}
		f.Required = slices.Contains(top.Required, name)
		k.Fields = append(k.Fields, f)
	}
	return k, nil
}

// elementField translates one property (see the table above).
func elementField(name string, p schemaProp) (content.DataField, error) {
	f := content.DataField{Key: name, Labels: labels(p.I18n, p.Title, name), Column: p.Column}
	typ, ok := p.Type.(string)
	if !ok {
		return f, fmt.Errorf("one type (string, number, integer, boolean or array)")
	}
	switch {
	case p.EwikiType != "":
		if typ != "integer" || (p.EwikiType != "person" && p.EwikiType != "page") {
			return f, fmt.Errorf("x-ewiki-type is person or page, on an integer")
		}
		f.Type = map[string]string{"person": content.DataPerson, "page": content.DataPage}[p.EwikiType]
	case typ == "string" && len(p.Enum) > 0:
		f.Type = content.DataChoice
		for _, v := range p.Enum {
			s, ok := v.(string)
			if !ok {
				return f, fmt.Errorf("enum holds texts")
			}
			f.Options = append(f.Options, s)
		}
	case typ == "string" && p.Format == "date":
		f.Type = content.DataDay
	case typ == "string" && p.Format == "date-time":
		f.Type = content.DataTime
	case typ == "string":
		switch {
		case p.MaxLength <= 0:
			return f, fmt.Errorf("a text needs maxLength (at most 10000)")
		case p.MaxLength > 10000:
			return f, fmt.Errorf("a text has a maxLength of at most 10000")
		case p.MaxLength > 500:
			f.Type = content.DataLong
		default:
			f.Type = content.DataText
		}
		f.Max = p.MaxLength
	case typ == "number" || typ == "integer":
		f.Type = content.DataNumber
	case typ == "boolean":
		f.Type = content.DataBool
	case typ == "array":
		if p.Items == nil || p.Items.Type != "string" {
			return f, fmt.Errorf("an array holds texts (\"items\": {\"type\": \"string\"})")
		}
		f.Type = content.DataList
	default:
		return f, fmt.Errorf("the type %q does not translate (string, number, integer, boolean or array of strings)", typ)
	}
	return f, nil
}

// labels are the names of a field or kind by language: the title (in
// English, else the key) and the titles of x-ewiki-i18n.
func labels(by i18nTitles, title, key string) map[string]string {
	if title == "" {
		title = key
	}
	out := map[string]string{"en": title}
	for lang, t := range by {
		if t.Title != "" && len(lang) <= 35 {
			out[lang] = t.Title
		}
	}
	return out
}

// propertyOrder returns the names of the properties of a schema in the
// order of the schema.
func propertyOrder(text string) ([]string, error) {
	var top struct {
		Properties json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal([]byte(text), &top); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(top.Properties))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, fmt.Errorf("properties is an object")
	}
	var out []string
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		name, _ := t.(string)
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, nil
}

// ElementDataKinds returns the kinds of element_data of the usable
// plugins; with all, also of plugins whose manifest was read but that
// failed to load afterwards (their values stay; erasing a person must
// still find them).
func (m *Manager) ElementDataKinds(all bool) []content.DataKind {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []content.DataKind
	for _, e := range m.entries {
		if e.manifest == nil || (!all && e.info.Error != "") {
			continue
		}
		for _, d := range e.elementData {
			k := d.kind
			s := d.schema
			k.Validate = func(raw []byte) error {
				v, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
				if err != nil {
					return err
				}
				return s.Validate(v)
			}
			out = append(out, k)
		}
	}
	return out
}
