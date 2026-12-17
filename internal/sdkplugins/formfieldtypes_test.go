package sdkplugins

import (
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckFormFieldTypes: names once each with an English label, served
// FormFields; options (config) and the rest refused.
func TestCheckFormFieldTypes(t *testing.T) {
	mf := func(f func(*pluginv1.NamedDef)) *pluginv1.Manifest {
		d := &pluginv1.NamedDef{Name: "isbn", Label: &pluginv1.LocalizedText{Text: map[string]string{"en": "ISBN"}}}
		if f != nil {
			f(d)
		}
		return &pluginv1.Manifest{Id: "example.test", Serves: []string{ServesFormFields}, FormFieldTypes: []*pluginv1.NamedDef{d}}
	}
	if err := checkFormFieldTypes(mf(nil)); err != nil {
		t.Fatalf("a good type: %v", err)
	}
	for name, c := range map[string]struct {
		mf   *pluginv1.Manifest
		want string
	}{
		"no label":   {mf(func(d *pluginv1.NamedDef) { d.Label = nil }), "label in English"},
		"bad name":   {mf(func(d *pluginv1.NamedDef) { d.Name = "is-bn" }), "a name of"},
		"config":     {mf(func(d *pluginv1.NamedDef) { d.Config = &pluginv1.Schema{Json: `{"type": "object"}`} }), "not offered"},
		"not served": {func() *pluginv1.Manifest { m := mf(nil); m.Serves = nil; return m }(), "serves"},
		"listed twice": {func() *pluginv1.Manifest {
			m := mf(nil)
			m.FormFieldTypes = append(m.FormFieldTypes, m.FormFieldTypes[0])
			return m
		}(), "twice"},
	} {
		if err := checkFormFieldTypes(c.mf); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
