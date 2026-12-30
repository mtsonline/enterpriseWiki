package app

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
)

// TestCheckFormFields: what a person types into a public form fits the
// schema, is a single line without control characters, and an e-mail
// address is a plain address (no name, nothing around it).
func TestCheckFormFields(t *testing.T) {
	const schema = `{"type": "object", "additionalProperties": false, "required": ["email"], "properties": {
		"email": {"type": "string", "maxLength": 254}, "name": {"type": "string", "maxLength": 20}, "ok": {"type": "boolean"}}}`
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(schema))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("f.json", doc); err != nil {
		t.Fatal(err)
	}
	s, err := c.Compile("f.json")
	if err != nil {
		t.Fatal(err)
	}
	f := sdkplugins.PublicForm{Fields: s, Field: []sdkplugins.FormField{{Name: "email", Kind: "email"}, {Name: "name", Kind: "text"}, {Name: "ok", Kind: "bool"}}}
	fields := func(js string) map[string]any {
		var m map[string]any
		if err := json.Unmarshal([]byte(js), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	if err := checkFormFields(f, fields(`{"email": "ada@example.com", "name": "Ada", "ok": true}`)); err != nil {
		t.Fatalf("plain fields: %v", err)
	}
	for _, bad := range []string{
		`{"name": "Ada"}`,
		`{"email": "ada@example.com", "other": 1}`,
		`{"email": "Ada <ada@example.com>"}`,
		`{"email": "ada@example.com, eve@example.com"}`,
		`{"email": " ada@example.com"}`,
		`{"email": "not an address"}`,
		`{"email": "ada@example.com", "name": "a\nb"}`,
		`{"email": "ada@example.com", "name": "a\u0000"}`,
		`{"email": "ada@example.com", "name": "` + strings.Repeat("x", 21) + `"}`,
		`{"email": "ada@example.com", "ok": "yes"}`,
	} {
		if err := checkFormFields(f, fields(bad)); err == nil {
			t.Errorf("accepted: %s", bad)
		}
	}
}

// TestFillPath: each setting fills exactly one segment of the path of the
// action; a value that would reach another path is refused.
func TestFillPath(t *testing.T) {
	got, err := fillPath("lists/{list}/signup", map[string]any{"list": "news", "other": "x"})
	if err != nil || got != "lists/news/signup" {
		t.Fatalf("fillPath: %q, %v", got, err)
	}
	if got, err := fillPath("n/{n}", map[string]any{"n": json.Number("7")}); err != nil || got != "n/7" {
		t.Fatalf("a number: %q, %v", got, err)
	}
	for _, v := range []any{"", ".", "..", "a/b", "a?b", "a#b", "a%2Fb", `a\b`, nil, 5} {
		if got, err := fillPath("lists/{list}/signup", map[string]any{"list": v}); err == nil {
			t.Errorf("%#v: accepted as %q", v, got)
		}
	}
}

// TestNoteLinkOK: a link shown with a public form leads to https or to a
// path of the wiki only.
func TestNoteLinkOK(t *testing.T) {
	for _, ok := range []string{"https://example.com/privacy", "/app/help", "/privacy#data"} {
		if !noteLinkOK(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"javascript:alert(1)", "http://example.com", "//evil.example.com", "/\\evil.example.com",
		"https://user:pw@example.com", "https:///path", "data:text/html,x", "mailto:a@example.com", "privacy"} {
		if noteLinkOK(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}
