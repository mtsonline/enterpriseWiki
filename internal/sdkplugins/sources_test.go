package sdkplugins

import (
	"fmt"
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckSourceKinds: names like those of blocks and not those of the
// plugin's own blocks, an English label, a configuration of an object,
// at most 20 kinds, serves SourceResolvers; nothing else of NamedDef.
func TestCheckSourceKinds(t *testing.T) {
	def := func(name string) *pluginv1.SourceKindDef {
		return &pluginv1.SourceKindDef{Kind: &pluginv1.NamedDef{Name: name, Label: &pluginv1.LocalizedText{Text: map[string]string{"en": name}},
			Config: &pluginv1.Schema{Json: `{"type": "object", "additionalProperties": false, "properties": {"project": {"type": "string"}}}`}}}
	}
	mf := func(f func(*pluginv1.Manifest)) *pluginv1.Manifest {
		m := &pluginv1.Manifest{Id: "example.test", Serves: []string{ServesSources}, SourceKinds: []*pluginv1.SourceKindDef{def("tickets")}}
		if f != nil {
			f(m)
		}
		return m
	}
	got, err := checkSourceKinds(mf(nil))
	if err != nil || got["tickets"] == nil {
		t.Fatalf("a good kind: %v %v", got, err)
	}
	if got, err := checkSourceKinds(mf(func(m *pluginv1.Manifest) { m.SourceKinds[0].Kind.Config = nil })); err != nil || got["tickets"] != nil {
		t.Fatalf("a kind without settings: %v %v", got, err)
	}
	if _, err := checkSourceKinds(mf(func(m *pluginv1.Manifest) { m.SourceKinds[0].CacheSuggestSeconds = 3600 })); err != nil {
		t.Fatalf("a suggestion to keep lists: %v", err)
	}
	if _, err := checkSourceKinds(mf(func(m *pluginv1.Manifest) {
		m.SourceKinds[0].SharedConnectionOk = true
		m.Connections = []*pluginv1.ConnectionDef{{Name: "wiki"}}
	})); err != nil {
		t.Fatalf("with the connection of the wiki: %v", err)
	}
	if got, err := checkSourceKinds(&pluginv1.Manifest{Id: "example.test"}); err != nil || len(got) != 0 {
		t.Fatalf("no kinds: %v %v", got, err)
	}
	many := make([]*pluginv1.SourceKindDef, sourceKindsMax+1)
	for i := range many {
		many[i] = def(fmt.Sprintf("k%d", i))
	}
	for name, c := range map[string]struct {
		mf   *pluginv1.Manifest
		want string
	}{
		"not served":   {mf(func(m *pluginv1.Manifest) { m.Serves = nil }), "serves: [SourceResolvers]"},
		"served alone": {mf(func(m *pluginv1.Manifest) { m.SourceKinds = nil }), "lists no source kind"},
		"too many":     {mf(func(m *pluginv1.Manifest) { m.SourceKinds = many }), "at most 20"},
		"bad name":     {mf(func(m *pluginv1.Manifest) { m.SourceKinds[0].Kind.Name = "Tickets" }), "a name of"},
		"long name":    {mf(func(m *pluginv1.Manifest) { m.Id = "example." + strings.Repeat("x", 50) }), "longer than 64"},
		"twice":        {mf(func(m *pluginv1.Manifest) { m.SourceKinds = append(m.SourceKinds, def("tickets")) }), "listed twice"},
		"a block's name": {mf(func(m *pluginv1.Manifest) {
			m.Macros = []*pluginv1.MacroDef{{Name: "tickets"}}
		}), "a block of the plugin has the same name"},
		"keep long":  {mf(func(m *pluginv1.Manifest) { m.SourceKinds[0].CacheSuggestSeconds = 30*24*3600 + 1 }), "from 0 to"},
		"keep minus": {mf(func(m *pluginv1.Manifest) { m.SourceKinds[0].CacheSuggestSeconds = -1 }), "from 0 to"},
		"shared alone": {mf(func(m *pluginv1.Manifest) {
			m.SourceKinds[0].SharedConnectionOk = true
			m.Connections = []*pluginv1.ConnectionDef{{Name: "mine", PerPerson: true}}
		}), "needs a connection of the instance"},
		"own connection setting": {mf(func(m *pluginv1.Manifest) {
			m.SourceKinds[0].Kind.Config = &pluginv1.Schema{Json: `{"type": "object", "properties": {"connection": {"type": "string"}}}`}
		}), "belongs to the wiki"},
		"no label": {mf(func(m *pluginv1.Manifest) { m.SourceKinds[0].Kind.Label = nil }), "label in English"},
		"output": {mf(func(m *pluginv1.Manifest) {
			m.SourceKinds[0].Kind.Output = &pluginv1.Schema{Json: `{"type": "object"}`}
		}), "not offered"},
		"patterns": {mf(func(m *pluginv1.Manifest) { m.SourceKinds[0].Kind.Patterns = []string{"x"} }), "not offered"},
		"icon":     {mf(func(m *pluginv1.Manifest) { m.SourceKinds[0].Kind.Icon = "a.svg" }), "not offered"},
		"preview":  {mf(func(m *pluginv1.Manifest) { m.SourceKinds[0].Kind.Preview = true }), "not offered"},
		"not object": {mf(func(m *pluginv1.Manifest) {
			m.SourceKinds[0].Kind.Config = &pluginv1.Schema{Json: `{"type": "string"}`}
		}), "describe an object"},
		"bad schema": {mf(func(m *pluginv1.Manifest) { m.SourceKinds[0].Kind.Config = &pluginv1.Schema{Json: `{"type": `} }), "configuration"},
	} {
		if _, err := checkSourceKinds(c.mf); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}
