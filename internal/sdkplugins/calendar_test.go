package sdkplugins

import (
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckCalendarProviders: calendars need serves CalendarProvider, an
// English label and a connection per person of the same name (the account
// the plugin writes with).
func TestCheckCalendarProviders(t *testing.T) {
	label := &pluginv1.LocalizedText{Text: map[string]string{"en": "Calendar"}}
	mf := func(change func(*pluginv1.Manifest)) *pluginv1.Manifest {
		m := &pluginv1.Manifest{Id: "acme.cal", Serves: []string{ServesCalendarProvider},
			Connections:       []*pluginv1.ConnectionDef{{Name: "office", PerPerson: true}, {Name: "wiki"}},
			CalendarProviders: []*pluginv1.NamedDef{{Name: "office", Label: label}}}
		if change != nil {
			change(m)
		}
		return m
	}
	if err := checkCalendarProviders(mf(nil)); err != nil {
		t.Fatalf("a calendar: %v", err)
	}
	for name, c := range map[string]struct {
		change func(*pluginv1.Manifest)
		want   string
	}{
		"no service":    {func(m *pluginv1.Manifest) { m.Serves = nil }, "need serves"},
		"service, none": {func(m *pluginv1.Manifest) { m.CalendarProviders = nil }, "needs calendar_providers"},
		"no connection": {func(m *pluginv1.Manifest) { m.CalendarProviders[0].Name = "other" }, "connection per person"},
		"of the wiki":   {func(m *pluginv1.Manifest) { m.CalendarProviders[0].Name = "wiki" }, "connection per person"},
		"no label":      {func(m *pluginv1.Manifest) { m.CalendarProviders[0].Label = nil }, "in English"},
		"twice":         {func(m *pluginv1.Manifest) { m.CalendarProviders = append(m.CalendarProviders, m.CalendarProviders[0]) }, "unique name"},
		"config":        {func(m *pluginv1.Manifest) { m.CalendarProviders[0].Config = &pluginv1.Schema{Json: "{}"} }, "only name"},
	} {
		err := checkCalendarProviders(mf(c.change))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}
