package uitree

import (
	"encoding/json"
	"strings"
	"testing"
)

// mine: the actions of the test plugin; example.test.import takes a file
// in upload; example.test.item.* have the
// path items/{item}.
func mine(id string) ([]string, []string, bool) {
	if strings.HasPrefix(id, "example.test.item.") {
		return []string{"item"}, nil, true
	}
	if id == "example.test.import" {
		return nil, []string{"upload"}, true
	}
	return nil, nil, strings.HasPrefix(id, "example.test.")
}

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
		{"kind": "markdown", "source": "Some **Markdown** of the plugin"},
		{"kind": "form", "label": "Edit", "action": "example.test.save", "submit": "Save", "fields": [
			{"name": "title", "label": "Title", "type": "text", "required": true},
			{"name": "about", "label": "About", "type": "markdown", "value": "Some **bold** text"},
			{"name": "kind", "label": "Kind", "type": "select", "options": [{"value": "a", "label": "A"}]},
			{"name": "at", "label": "At", "type": "datetime", "value": "2027-01-02T09:30:00+01:00"},
			{"name": "until", "label": "Until", "type": "datetime"}]},
		{"kind": "button", "label": "Open", "action": "example.test.item.open", "params": {"item": "a-1"}},
		{"kind": "form", "label": "Rename", "action": "example.test.item.rename", "params": {"item": 7, "note": "x"}, "submit": "Save", "fields": [
			{"name": "title", "label": "Title", "type": "text"}]},
		{"kind": "form", "label": "Import", "action": "example.test.import", "submit": "Import", "fields": [
			{"name": "upload", "label": "File", "type": "file", "accept": [".csv", "text/csv", "image/*"], "required": true}]},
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
		"markdown empty":   {`{"kind": "markdown", "source": " "}`, "a source of 1 to"},
		"markdown html":    {`{"kind": "markdown", "source": "x", "html": "<script>alert(1)</script>"}`, "does not belong"},
		"row key":          {`{"kind": "table", "label": "t", "columns": [{"key": "a", "label": "A"}], "rows": [{"b": "x"}]}`, "is not a column"},
		"field type":       {`{"kind": "form", "label": "f", "action": "example.test.s", "submit": "s", "fields": [{"name": "a", "label": "A", "type": "color"}]}`, "not offered"},
		"datetime local":   {`{"kind": "form", "label": "f", "action": "example.test.s", "submit": "s", "fields": [{"name": "a", "label": "A", "type": "datetime", "value": "2027-01-02T09:30"}]}`, "RFC 3339"},
		"datetime text":    {`{"kind": "form", "label": "f", "action": "example.test.s", "submit": "s", "fields": [{"name": "a", "label": "A", "type": "datetime", "value": "tomorrow"}]}`, "RFC 3339"},
		"file elsewhere":   {`{"kind": "form", "label": "f", "action": "example.test.s", "submit": "s", "fields": [{"name": "a", "label": "A", "type": "file"}]}`, "takes a file"},
		"text in file":     {`{"kind": "form", "label": "f", "action": "example.test.import", "submit": "s", "fields": [{"name": "upload", "label": "A", "type": "text"}]}`, "takes a file"},
		"file value":       {`{"kind": "form", "label": "f", "action": "example.test.import", "submit": "s", "fields": [{"name": "upload", "label": "A", "type": "file", "value": "x"}]}`, "has no value"},
		"accept of text":   {`{"kind": "form", "label": "f", "action": "example.test.s", "submit": "s", "fields": [{"name": "a", "label": "A", "type": "text", "accept": [".csv"]}]}`, "accept only"},
		"accept pattern":   {`{"kind": "form", "label": "f", "action": "example.test.import", "submit": "s", "fields": [{"name": "upload", "label": "A", "type": "file", "accept": ["*"]}]}`, "accept lists"},
		"twice":            {`{"kind": "form", "label": "f", "action": "example.test.s", "submit": "s", "fields": [{"name": "a", "label": "A", "type": "text"}, {"name": "a", "label": "B", "type": "text"}]}`, "not unique"},
		"params array":     {`{"kind": "button", "label": "x", "action": "example.test.go", "params": [1]}`, "must be an object"},
		"path not filled":  {`{"kind": "button", "label": "x", "action": "example.test.item.open"}`, "needs a value of one segment"},
		"path step":        {`{"kind": "button", "label": "x", "action": "example.test.item.open", "params": {"item": "../admin"}}`, "needs a value of one segment"},
		"path dot":         {`{"kind": "button", "label": "x", "action": "example.test.item.open", "params": {"item": ".."}}`, "needs a value of one segment"},
		"path query":       {`{"kind": "button", "label": "x", "action": "example.test.item.open", "params": {"item": "a?b=1"}}`, "needs a value of one segment"},
		"path percent":     {`{"kind": "button", "label": "x", "action": "example.test.item.open", "params": {"item": "%2e%2e"}}`, "needs a value of one segment"},
		"path object":      {`{"kind": "button", "label": "x", "action": "example.test.item.open", "params": {"item": {"a": 1}}}`, "needs a value of one segment"},
		"path control":     {`{"kind": "button", "label": "x", "action": "example.test.item.open", "params": {"item": "a\u0000"}}`, "needs a value of one segment"},
		"form params":      {`{"kind": "form", "label": "f", "action": "example.test.item.s", "params": {"item": "a"}, "submit": "s", "fields": [{"name": "item", "label": "A", "type": "text"}]}`, "also a parameter"},
		"form path":        {`{"kind": "form", "label": "f", "action": "example.test.item.s", "submit": "s", "fields": [{"name": "item", "label": "A", "type": "text"}]}`, "needs a value of one segment"},
		"progress":         {`{"kind": "progress", "label": "x", "value": 11, "max": 10}`, "value <= max"},
		"two values":       {`{"kind": "text", "text": "x"} {}`, "more than one value"},
		"too large":        {`{"kind": "text", "text": "` + strings.Repeat("x", 300<<10) + `"}`, "larger than"},
	} {
		if _, err := Parse([]byte(c.tree), DefaultLimits, mine); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// TestPathParams: the parameters of a path are its {name} segments, and a
// value fills one only if it stays exactly one segment.
func TestPathParams(t *testing.T) {
	if got := PathParams("lists/{list}/issues/{issue}/send"); strings.Join(got, ",") != "list,issue" {
		t.Fatalf("PathParams: %v", got)
	}
	if got := PathParams("greetings"); len(got) != 0 {
		t.Fatalf("no parameters: %v", got)
	}
	for _, v := range []any{"news", "a-1_b.c~d", json.Number("12")} {
		if !PathValueOK(v) {
			t.Errorf("%v refused", v)
		}
	}
	for _, v := range []any{"", ".", "..", "a/b", "a?b", "a#b", "%2F", `a\b`, "a\tb", strings.Repeat("x", 201), true, nil, 1.5, map[string]any{}} {
		if PathValueOK(v) {
			t.Errorf("%#v accepted", v)
		}
	}
}
