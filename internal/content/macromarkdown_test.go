package content

import "testing"

// TestMacroMarkdown: blocks written as the editor writes them.
func TestMacroMarkdown(t *testing.T) {
	for _, c := range []struct {
		name          string
		params        map[string]string
		body          string
		hasBody, line bool
		want          string
	}{
		{"toc", nil, "", false, false, "::toc\n"},
		{"status", map[string]string{"title": "In review", "color": "blue"}, "", false, false, "::status{color=blue title=\"In review\"}\n"},
		{"panel", map[string]string{"type": "info"}, "Text\n\n", true, false, ":::panel{type=info}\nText\n:::\n"},
		{"date", map[string]string{"value": "2026-12-15", "text": "a [day]"}, "", false, true, ":date[a day]{value=2026-12-15}"},
		{"x", map[string]string{"q": `say "hi"} \ now`, "bad key": "1"}, "", false, false, "::x{q=\"say \\\"hi\\\"} \\\\ now\"}\n"},
	} {
		if got := MacroMarkdown(c.name, c.params, c.body, c.hasBody, c.line); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// TestCheckMacroParams: values from a command are checked like the dialog writes them.
func TestCheckMacroParams(t *testing.T) {
	params := []MacroParam{
		{Name: "type", Type: "select", Options: []string{"info", "warning"}, Required: true},
		{Name: "open", Type: "bool"}, {Name: "n", Type: "number"}, {Name: "on", Type: "date"}, {Name: "at", Type: "time"}, {Name: "title", Type: "text"},
	}
	for _, c := range []struct {
		v  map[string]string
		ok bool
	}{
		{map[string]string{"type": "info", "open": "true", "n": "2.5", "on": "2026-12-15", "at": "09:30", "title": "x"}, true},
		{map[string]string{"type": "danger"}, false},
		{map[string]string{"type": "info", "open": "yes"}, false},
		{map[string]string{"type": "info", "n": "two"}, false},
		{map[string]string{"type": "info", "on": "15.12.2026"}, false},
		{map[string]string{"type": "info", "at": "9 am"}, false},
		{map[string]string{"type": "info", "onclick": "x"}, false},
		{map[string]string{"open": "true"}, false},
	} {
		if err := CheckMacroParams(params, c.v); (err == nil) != c.ok {
			t.Errorf("%v: %v", c.v, err)
		}
	}
}
