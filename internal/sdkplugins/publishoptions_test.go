package sdkplugins

import (
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckPublishOptions: names once each with an English label, a form
// that describes an object; output, patterns, icon and preview refused.
func TestCheckPublishOptions(t *testing.T) {
	mf := func(f func(*pluginv1.NamedDef)) *pluginv1.Manifest {
		d := &pluginv1.NamedDef{Name: "as-news", Label: &pluginv1.LocalizedText{Text: map[string]string{"en": "As news"}},
			Config: &pluginv1.Schema{Json: `{"type": "object", "properties": {"days": {"type": "integer"}}}`}}
		if f != nil {
			f(d)
		}
		return &pluginv1.Manifest{Id: "example.test", PublishOptions: []*pluginv1.NamedDef{d}}
	}
	got, err := checkPublishOptions(mf(nil))
	if err != nil || got["as-news"] == nil {
		t.Fatalf("a good option: %v %v", got, err)
	}
	if got, err := checkPublishOptions(mf(func(d *pluginv1.NamedDef) { d.Config = nil })); err != nil || got["as-news"] != nil {
		t.Fatalf("an option without fields: %v %v", got, err)
	}
	for name, c := range map[string]struct {
		mf   *pluginv1.Manifest
		want string
	}{
		"no label":   {mf(func(d *pluginv1.NamedDef) { d.Label = nil }), "label in English"},
		"bad name":   {mf(func(d *pluginv1.NamedDef) { d.Name = "As News" }), "a name of"},
		"not object": {mf(func(d *pluginv1.NamedDef) { d.Config = &pluginv1.Schema{Json: `{"type": "string"}`} }), "describe an object"},
		"icon":       {mf(func(d *pluginv1.NamedDef) { d.Icon = "news.svg" }), "not offered"},
		"patterns":   {mf(func(d *pluginv1.NamedDef) { d.Patterns = []string{"x"} }), "not offered"},
		"listed twice": {func() *pluginv1.Manifest {
			m := mf(nil)
			m.PublishOptions = append(m.PublishOptions, m.PublishOptions[0])
			return m
		}(), "twice"},
	} {
		if _, err := checkPublishOptions(c.mf); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
