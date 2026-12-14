package sdkplugins

import (
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckPersonData: each key of person_data is described as personal
// data of the same name, listed once, with a schema of an object.
func TestCheckPersonData(t *testing.T) {
	en := func(s string) *pluginv1.LocalizedText {
		return &pluginv1.LocalizedText{Text: map[string]string{"en": s}}
	}
	kind := func(name string) *pluginv1.PersonalDataDef {
		return &pluginv1.PersonalDataDef{Name: name, Label: en("Prefs"), What: en("What"), Purpose: en("Why"), Retention: en("While the account exists")}
	}
	data := func(key, schema string) *pluginv1.DataDef {
		return &pluginv1.DataDef{Key: key, Schema: &pluginv1.Schema{Json: schema}}
	}
	object := `{"type": "object", "properties": {"theme": {"type": "string"}}}`
	mf := func(defs ...*pluginv1.DataDef) *pluginv1.Manifest {
		return &pluginv1.Manifest{Id: "acme.x", Serves: []string{ServesPrivacy}, PersonalData: []*pluginv1.PersonalDataDef{kind("prefs")}, PersonData: defs}
	}
	got, err := checkPersonData(mf(data("prefs", object)))
	if err != nil || got["prefs"] == nil {
		t.Fatalf("a described key: %v", err)
	}
	portable := data("prefs", object)
	portable.Portable = true
	for name, m := range map[string]*pluginv1.Manifest{
		"not described": mf(data("other", object)),
		"bad key":       mf(data("Prefs!", object)),
		"twice":         mf(data("prefs", object), data("prefs", object)),
		"no schema":     mf(data("prefs", "")),
		"not an object": mf(data("prefs", `{"type": "string"}`)),
		"broken schema": mf(data("prefs", `{"type": 7}`)),
		"portable":      mf(portable),
	} {
		if _, err := checkPersonData(m); err == nil {
			t.Errorf("%s is refused", name)
		}
	}
}
