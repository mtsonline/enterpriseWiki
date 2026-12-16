package uitree

import (
	"strings"
	"testing"
)

func mine(id string) bool { return strings.HasPrefix(id, "example.test.") }

// TestParse: every kind with its fields is accepted; everything else is
// refused with a reason, also deep in the tree.
func TestParse(t *testing.T) {
	good := `{"kind": "stack", "children": [
		{"kind": "heading", "level": 2, "text": {"en": "Settings", "de": "Einstellungen"}},
		{"kind": "text", "text": "Plain <b>text</b>", "tone": "muted"},
		{"kind": "notice", "tone": "warning", "text": "Careful"},
		{"kind": "link", "text": "Help", "href": "https://example.com/help"},
		{"kind": "link", "text": "Home", "href": "/app/home"},
		{"kind": "list", "items": ["a", {"en": "b"}]},
		{"kind": "table", "label": "Things", "columns": [{"key": "name", "label": "Name"}], "rows": [{"name": "x"}]},
		{"kind": "section", "title": "More", "children": [{"kind": "columns", "children": [{"kind": "text", "text": "1"}, {"kind": "text", "text": "2"}]}]},
		{"kind": "button", "label": "Go", "action": "example.test.go", "params": {"n": 1}, "variant": "primary"},
		{"kind": "form", "label": "Edit", "action": "example.test.save", "submit": "Save", "fields": [
			{"name": "title", "label": "Title", "type": "text", "required": true},
			{"name": "kind", "label": "Kind", "type": "select", "options": [{"value": "a", "label": "A"}]}]},
		{"kind": "tabs", "label": "Views", "tabs": [{"title": "One", "children": [{"kind": "text", "text": "x"}]}]},
		{"kind": "progress", "label": "Done", "value": 3, "max": 10}]}`
	n, err := Parse([]byte(good), DefaultLimits, mine)
	if err != nil {
		t.Fatal(err)
	}
	if n.Children[0].Text.In("de") != "Einstellungen" || n.Children[1].Text.In("de") != "Plain <b>text</b>" {
		t.Fatalf("texts: %+v", n.Children[0].Text)
	}
	deep := `{"kind": "stack", "children": [`
	for range 25 {
		deep += `{"kind": "stack", "children": [`
	}
	deep += `{"kind": "text", "text": "x"}` + strings.Repeat("]}", 26)
	many := `{"kind": "stack", "children": [` + strings.TrimSuffix(strings.Repeat(`{"kind": "text", "text": "x"},`, 2001), ",") + `]}`
	for name, c := range map[string]struct{ tree, want string }{
		"unknown kind":     {`{"kind": "html", "text": "<script>"}`, "not offered"},
		"unknown field":    {`{"kind": "text", "text": "x", "onclick": "y"}`, "unknown field"},
		"field of another": {`{"kind": "text", "text": "x", "href": "/a"}`, "does not belong"},
		"no text":          {`{"kind": "text"}`, "a text is required"},
		"blank text":       {`{"kind": "text", "text": "  "}`, "a text is required"},
		"bad language":     {`{"kind": "text", "text": {"EN!": "x"}}`, "not a language"},
		"javascript link":  {`{"kind": "link", "text": "x", "href": "javascript:alert(1)"}`, "only https"},
		"other host path":  {`{"kind": "link", "text": "x", "href": "//evil.example.com"}`, "not a path"},
		"foreign action":   {`{"kind": "button", "label": "x", "action": "other.plugin.go"}`, "not an action of the plugin"},
		"bad tone":         {`{"kind": "notice", "text": "x", "tone": "loud"}`, "tone"},
		"empty stack":      {`{"kind": "stack"}`, "no children"},
		"too deep":         {deep, "deeper than"},
		"too many":         {many, "more than 2000 nodes"},
		"heading level":    {`{"kind": "heading", "level": 1, "text": "x"}`, "level 2 to 4"},
		"row key":          {`{"kind": "table", "label": "t", "columns": [{"key": "a", "label": "A"}], "rows": [{"b": "x"}]}`, "is not a column"},
		"field type":       {`{"kind": "form", "label": "f", "action": "example.test.s", "submit": "s", "fields": [{"name": "a", "label": "A", "type": "file"}]}`, "not offered"},
		"twice":            {`{"kind": "form", "label": "f", "action": "example.test.s", "submit": "s", "fields": [{"name": "a", "label": "A", "type": "text"}, {"name": "a", "label": "B", "type": "text"}]}`, "not unique"},
		"params array":     {`{"kind": "button", "label": "x", "action": "example.test.go", "params": [1]}`, "must be an object"},
		"progress":         {`{"kind": "progress", "label": "x", "value": 11, "max": 10}`, "value <= max"},
		"two values":       {`{"kind": "text", "text": "x"} {}`, "more than one value"},
		"too large":        {`{"kind": "text", "text": "` + strings.Repeat("x", 300<<10) + `"}`, "larger than"},
	} {
		if _, err := Parse([]byte(c.tree), DefaultLimits, mine); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}
