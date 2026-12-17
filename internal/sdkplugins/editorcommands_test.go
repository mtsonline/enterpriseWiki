package sdkplugins

import (
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckEditorCommands: only commands of the "/" menu, each once, with
// an English label and a form that describes an object; the extension
// service must be served. What the host does not offer yet is refused,
// never accepted and left without effect.
func TestCheckEditorCommands(t *testing.T) {
	en := &pluginv1.LocalizedText{Text: map[string]string{"en": "Greeting"}}
	cmd := func(f func(*pluginv1.EditorCommandDef)) *pluginv1.Manifest {
		d := &pluginv1.EditorCommandDef{Name: "greeting", Label: en, Kind: pluginv1.EditorCommandDef_KIND_SLASH,
			Params: &pluginv1.Schema{Json: `{"type": "object", "properties": {"to": {"type": "string"}}}`}}
		if f != nil {
			f(d)
		}
		return &pluginv1.Manifest{Id: "example.test", Serves: []string{ServesEditorCommands}, EditorCommands: []*pluginv1.EditorCommandDef{d}}
	}
	got, err := checkEditorCommands(cmd(nil))
	if err != nil || got["greeting"] == nil {
		t.Fatalf("a good command: %v %v", got, err)
	}
	if got, err := checkEditorCommands(cmd(func(d *pluginv1.EditorCommandDef) { d.Params = nil })); err != nil || got["greeting"] != nil {
		t.Fatalf("a command without a form: %v %v", got, err)
	}
	for name, c := range map[string]struct {
		mf   *pluginv1.Manifest
		want string
	}{
		"toolbar":    {cmd(func(d *pluginv1.EditorCommandDef) { d.Kind = pluginv1.EditorCommandDef_KIND_TOOLBAR }), "only KIND_SLASH"},
		"no kind":    {cmd(func(d *pluginv1.EditorCommandDef) { d.Kind = pluginv1.EditorCommandDef_KIND_UNSPECIFIED }), "only KIND_SLASH"},
		"patterns":   {cmd(func(d *pluginv1.EditorCommandDef) { d.Patterns = []string{"https://x.example.com/*"} }), "not offered yet"},
		"shortcut":   {cmd(func(d *pluginv1.EditorCommandDef) { d.Shortcut = "Mod-g" }), "not offered yet"},
		"no label":   {cmd(func(d *pluginv1.EditorCommandDef) { d.Label = nil }), "label in English"},
		"bad name":   {cmd(func(d *pluginv1.EditorCommandDef) { d.Name = "Greet me" }), "a name of"},
		"not object": {cmd(func(d *pluginv1.EditorCommandDef) { d.Params = &pluginv1.Schema{Json: `{"type": "string"}`} }), "describe an object"},
		"bad schema": {cmd(func(d *pluginv1.EditorCommandDef) { d.Params = &pluginv1.Schema{Json: `{`} }), "params"},
		"not served": {func() *pluginv1.Manifest { m := cmd(nil); m.Serves = nil; return m }(), "serves"},
		"listed twice": {func() *pluginv1.Manifest {
			m := cmd(nil)
			m.EditorCommands = append(m.EditorCommands, m.EditorCommands[0])
			return m
		}(), "twice"},
	} {
		if _, err := checkEditorCommands(c.mf); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
