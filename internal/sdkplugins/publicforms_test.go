package sdkplugins

import (
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

func bothLangs(s string) *pluginv1.LocalizedText {
	return &pluginv1.LocalizedText{Text: map[string]string{"en": s, "de": s + " (de)"}}
}

// formManifest is a plugin with one public form, one confirmation page and
// their public actions; change adjusts it for a case.
func formManifest(change func(*pluginv1.Manifest)) *pluginv1.Manifest {
	mf := &pluginv1.Manifest{Id: "acme.x",
		Actions: []*pluginv1.Action{
			{Id: "acme.x.signup", Method: "POST", Path: "lists/{list}/signup", Public: true},
			{Id: "acme.x.confirm", Method: "POST", Path: "confirm", Public: true},
		},
		PublicForms: []*pluginv1.PublicFormDef{{
			Name: "signup", Label: bothLangs("Sign-up"), Submit: bothLangs("Sign up"), Done: bothLangs("Check your mail"),
			Action: "acme.x.signup",
			Fields: &pluginv1.Schema{Json: `{"type": "object", "additionalProperties": false, "required": ["email"],
				"properties": {
					"email": {"type": "string", "format": "email", "maxLength": 254, "title": "E-mail", "x-ewiki-i18n": {"de": {"title": "E-Mail"}}},
					"consent": {"type": "boolean", "title": "I agree", "x-ewiki-i18n": {"de": {"title": "Ich stimme zu"}}}}}`},
			Settings: &pluginv1.Schema{Json: `{"type": "object", "required": ["list"], "properties": {"list": {"type": "string", "maxLength": 40}}}`},
		}},
		ConfirmPages: []*pluginv1.ConfirmPageDef{{
			Name: "confirm", Title: bothLangs("Confirm"), Text: bothLangs("Please confirm"), Button: bothLangs("Confirm"),
			Done: bothLangs("Confirmed"), Failed: bothLangs("The link is no longer valid"), Action: "acme.x.confirm",
		}},
	}
	if change != nil {
		change(mf)
	}
	return mf
}

// TestCheckPublicForms: a public form and a confirmation page call a public
// POST action of the plugin, carry English and German texts, have plain
// fields only, and every path parameter of the form's action is a setting.
func TestCheckPublicForms(t *testing.T) {
	forms, err := checkPublicForms(formManifest(nil))
	if err != nil {
		t.Fatalf("a plain form: %v", err)
	}
	f := forms["signup"]
	if len(f.field) != 2 || f.field[0].Name != "email" || f.field[0].Kind != "email" || !f.field[0].Required ||
		f.field[1].Kind != "bool" || f.field[1].Labels["de"] != "Ich stimme zu" {
		t.Fatalf("fields: %+v", f.field)
	}
	if err := CheckSupported(formManifest(nil)); err != nil {
		t.Fatalf("CheckSupported: %v", err)
	}
	form := func(c func(*pluginv1.PublicFormDef)) func(*pluginv1.Manifest) {
		return func(mf *pluginv1.Manifest) { c(mf.PublicForms[0]) }
	}
	page := func(c func(*pluginv1.ConfirmPageDef)) func(*pluginv1.Manifest) {
		return func(mf *pluginv1.Manifest) { c(mf.ConfirmPages[0]) }
	}
	fields := func(js string) func(*pluginv1.Manifest) {
		return form(func(d *pluginv1.PublicFormDef) { d.Fields = &pluginv1.Schema{Json: js} })
	}
	const de = `"x-ewiki-i18n": {"de": {"title": "T"}}`
	for name, change := range map[string]func(*pluginv1.Manifest){
		"name":               form(func(d *pluginv1.PublicFormDef) { d.Name = "Sign/up" }),
		"no German":          form(func(d *pluginv1.PublicFormDef) { d.Done = &pluginv1.LocalizedText{Text: map[string]string{"en": "x"}} }),
		"unknown action":     form(func(d *pluginv1.PublicFormDef) { d.Action = "acme.x.nothing" }),
		"not public":         func(mf *pluginv1.Manifest) { mf.Actions[0].Public = false },
		"with permission":    func(mf *pluginv1.Manifest) { mf.Actions[0].Permission = &pluginv1.Permission{Key: "acme.x.use"} },
		"GET":                func(mf *pluginv1.Manifest) { mf.Actions[0].Method = "GET" },
		"path not a setting": form(func(d *pluginv1.PublicFormDef) { d.Settings = nil }),
		"block of same name": func(mf *pluginv1.Manifest) { mf.Macros = []*pluginv1.MacroDef{{Name: "signup"}} },
		"twice":              func(mf *pluginv1.Manifest) { mf.PublicForms = append(mf.PublicForms, mf.PublicForms[0]) },
		"open fields":        fields(`{"type": "object", "properties": {"a": {"type": "boolean", "title": "A", ` + de + `}}}`),
		"no fields":          fields(`{"type": "object", "additionalProperties": false, "properties": {}}`),
		"number field":       fields(`{"type": "object", "additionalProperties": false, "properties": {"a": {"type": "integer", "title": "A", ` + de + `}}}`),
		"unbounded text":     fields(`{"type": "object", "additionalProperties": false, "properties": {"a": {"type": "string", "title": "A", ` + de + `}}}`),
		"too long text":      fields(`{"type": "object", "additionalProperties": false, "properties": {"a": {"type": "string", "maxLength": 1001, "title": "A", ` + de + `}}}`),
		"uri field":          fields(`{"type": "object", "additionalProperties": false, "properties": {"a": {"type": "string", "format": "uri", "maxLength": 9, "title": "A", ` + de + `}}}`),
		"no German title":    fields(`{"type": "object", "additionalProperties": false, "properties": {"a": {"type": "boolean", "title": "A"}}}`),
		"bad field name":     fields(`{"type": "object", "additionalProperties": false, "properties": {"A b": {"type": "boolean", "title": "A", ` + de + `}}}`),
		"page name":          page(func(d *pluginv1.ConfirmPageDef) { d.Name = "" }),
		"page no German": page(func(d *pluginv1.ConfirmPageDef) {
			d.Failed = &pluginv1.LocalizedText{Text: map[string]string{"en": "x"}}
		}),
		"page action":      page(func(d *pluginv1.ConfirmPageDef) { d.Action = "acme.x.nothing" }),
		"page path params": page(func(d *pluginv1.ConfirmPageDef) { d.Action = "acme.x.signup" }),
		"page twice":       func(mf *pluginv1.Manifest) { mf.ConfirmPages = append(mf.ConfirmPages, mf.ConfirmPages[0]) },
	} {
		if _, err := checkPublicForms(formManifest(change)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	many := `{"type": "object", "additionalProperties": false, "properties": {`
	for i := range maxFormFields + 1 {
		if i > 0 {
			many += ","
		}
		many += `"f` + string(rune('a'+i)) + `": {"type": "boolean", "title": "A", ` + de + `}`
	}
	if _, err := checkPublicForms(formManifest(fields(many + "}}"))); err == nil {
		t.Error("too many fields: accepted")
	}
}

// TestFormNotes: settings marked x-ewiki-show are texts the host shows with
// the form: bounded strings, a link with format uri and a title, a label
// only for a field of the form, each place once.
func TestFormNotes(t *testing.T) {
	settings := func(props string) func(*pluginv1.Manifest) {
		return func(mf *pluginv1.Manifest) {
			mf.PublicForms[0].Settings = &pluginv1.Schema{Json: `{"type": "object", "required": ["list"], "properties": {"list": {"type": "string", "maxLength": 40}` + props + `}}`}
		}
	}
	forms, err := checkPublicForms(formManifest(settings(`,
		"about": {"type": "string", "maxLength": 1000, "x-ewiki-show": "intro"},
		"privacy": {"type": "string", "maxLength": 4000, "x-ewiki-show": "notice"},
		"policy": {"type": "string", "format": "uri", "maxLength": 500, "title": "Privacy policy", "x-ewiki-i18n": {"de": {"title": "Datenschutzerklärung"}}, "x-ewiki-show": "link"},
		"consent_text": {"type": "string", "maxLength": 500, "x-ewiki-show": "label:consent"}`)))
	if err != nil {
		t.Fatal(err)
	}
	notes := forms["signup"].notes
	if len(notes) != 4 || notes[0].Setting != "about" || notes[0].Show != "intro" || notes[2].Show != "link" ||
		notes[2].Labels["de"] != "Datenschutzerklärung" || notes[3].Show != "label" || notes[3].Field != "consent" {
		t.Fatalf("notes: %+v", notes)
	}
	for name, props := range map[string]string{
		"unknown place":   `, "a": {"type": "string", "maxLength": 9, "x-ewiki-show": "footer"}`,
		"unbounded":       `, "a": {"type": "string", "x-ewiki-show": "intro"}`,
		"too long":        `, "a": {"type": "string", "maxLength": 4001, "x-ewiki-show": "intro"}`,
		"not text":        `, "a": {"type": "boolean", "x-ewiki-show": "intro"}`,
		"link no uri":     `, "a": {"type": "string", "maxLength": 9, "title": "L", "x-ewiki-show": "link"}`,
		"link no title":   `, "a": {"type": "string", "format": "uri", "maxLength": 9, "x-ewiki-show": "link"}`,
		"link too long":   `, "a": {"type": "string", "format": "uri", "maxLength": 1001, "title": "L", "x-ewiki-show": "link"}`,
		"label no field":  `, "a": {"type": "string", "maxLength": 9, "x-ewiki-show": "label:nothing"}`,
		"intro with name": `, "a": {"type": "string", "maxLength": 9, "x-ewiki-show": "intro:x"}`,
		"twice": `, "a": {"type": "string", "maxLength": 9, "x-ewiki-show": "intro"},
			"b": {"type": "string", "maxLength": 9, "x-ewiki-show": "intro"}`,
	} {
		if _, err := checkPublicForms(formManifest(settings(props))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
