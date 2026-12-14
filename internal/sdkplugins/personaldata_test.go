package sdkplugins

import (
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckPersonalData: personal_data exactly with serves: [Privacy],
// each kind with a key and its texts in English, nothing twice.
func TestCheckPersonalData(t *testing.T) {
	en := func(s string) *pluginv1.LocalizedText {
		return &pluginv1.LocalizedText{Text: map[string]string{"en": s}}
	}
	kind := func(name string) *pluginv1.PersonalDataDef {
		return &pluginv1.PersonalDataDef{Name: name, Label: en("Bookings"), What: en("What"), Purpose: en("Why"), Retention: en("90 days")}
	}
	ok := &pluginv1.Manifest{Id: "acme.x", Serves: []string{ServesPrivacy}, PersonalData: []*pluginv1.PersonalDataDef{kind("bookings")}}
	if err := checkPersonalData(ok); err != nil {
		t.Fatal(err)
	}
	noText := kind("bookings")
	noText.Purpose = nil
	for name, mf := range map[string]*pluginv1.Manifest{
		"without serves": {Id: "acme.x", PersonalData: []*pluginv1.PersonalDataDef{kind("bookings")}},
		"serves unused":  {Id: "acme.x", Serves: []string{ServesPrivacy}},
		"bad key":        {Id: "acme.x", Serves: []string{ServesPrivacy}, PersonalData: []*pluginv1.PersonalDataDef{kind("Bookings!")}},
		"twice":          {Id: "acme.x", Serves: []string{ServesPrivacy}, PersonalData: []*pluginv1.PersonalDataDef{kind("a"), kind("a")}},
		"no purpose":     {Id: "acme.x", Serves: []string{ServesPrivacy}, PersonalData: []*pluginv1.PersonalDataDef{noText}},
		"text too long":  {Id: "acme.x", Serves: []string{ServesPrivacy}, PersonalData: []*pluginv1.PersonalDataDef{{Name: "a", Label: en(strings.Repeat("x", 501)), What: en("w"), Purpose: en("p"), Retention: en("r")}}},
	} {
		if err := checkPersonalData(mf); err == nil {
			t.Errorf("%s is refused", name)
		}
	}
}
