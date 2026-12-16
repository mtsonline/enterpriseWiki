package app

import (
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/content"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCommandMarkdown: what a command inserts. A block only of the plugin
// itself or of the core, with known parameters of the right form; never a
// block of another extension, an unknown block or a forged parameter.
func TestCommandMarkdown(t *testing.T) {
	macros := []content.MacroInfo{
		{Name: "panel", Plugin: "core_macros", HasBody: true, Params: []content.MacroParam{{Name: "type", Type: "select", Options: []string{"info", "warning"}}}},
		{Name: "date", Plugin: "core_macros", Inline: true, Params: []content.MacroParam{{Name: "value", Type: "date"}}},
		{Name: "example.hello.greeting", Plugin: "example.hello", Extension: true, Params: []content.MacroParam{{Name: "to", Type: "text"}}},
		{Name: "example.other.secret", Plugin: "example.other", Extension: true, Params: []content.MacroParam{{Name: "q", Type: "text"}}},
		{Name: "secret", Plugin: "example.other", Extension: true},
	}
	block := func(name, params, body string) *pluginv1.EditorInsert {
		return &pluginv1.EditorInsert{Insert: &pluginv1.EditorInsert_Macro{Macro: &pluginv1.MacroCall{Name: name, ParamsJson: params, Body: body}}}
	}
	for _, c := range []struct {
		name string
		in   *pluginv1.EditorInsert
		want string
		ok   bool
	}{
		{"markdown", &pluginv1.EditorInsert{Insert: &pluginv1.EditorInsert_Markdown{Markdown: "**x**"}}, "**x**", true},
		{"none", &pluginv1.EditorInsert{None: true}, "", true},
		{"own block", block("greeting", `{"to": "Ada"}`, ""), "::example.hello.greeting{to=Ada}\n", true},
		{"core block", block("panel", `{"type": "info"}`, "Text"), ":::panel{type=info}\nText\n:::\n", true},
		{"core inline", block("date", `{"value": "2026-12-15", "text": "today"}`, ""), ":date[today]{value=2026-12-15}", true},
		{"block of another extension", block("example.other.secret", `{}`, ""), "", false},
		{"short name of another extension", block("secret", `{}`, ""), "", false},
		{"unknown block", block("nothing", `{}`, ""), "", false},
		{"unknown parameter", block("panel", `{"onclick": "x"}`, ""), "", false},
		{"wrong option", block("panel", `{"type": "danger"}`, ""), "", false},
		{"object parameter", block("greeting", `{"to": {"a": 1}}`, ""), "", false},
		{"not JSON", block("greeting", `{`, ""), "", false},
	} {
		got, err := commandMarkdown("example.hello", c.in, macros)
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("%s: %q %v", c.name, got, err)
		}
	}
}
