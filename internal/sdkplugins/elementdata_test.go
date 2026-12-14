package sdkplugins

import (
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/content"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestCheckElementData: the schema of a key becomes the fields of a kind
// of data; columns only where the type fits; what does not translate is
// refused when the plugin loads.
func TestCheckElementData(t *testing.T) {
	mf := func(key, schema string) *pluginv1.Manifest {
		return &pluginv1.Manifest{Id: "example.test", ElementData: []*pluginv1.DataDef{{Key: key, Portable: true, Schema: &pluginv1.Schema{Json: schema}}}}
	}
	good := `{"type": "object", "additionalProperties": false, "required": ["state"], "properties": {
		"state": {"type": "string", "enum": ["a", "b"], "x-ewiki-column": "state", "title": "State", "x-ewiki-i18n": {"de": {"title": "Stand"}}},
		"who": {"type": "integer", "x-ewiki-type": "person", "x-ewiki-column": "person"},
		"when": {"type": "string", "format": "date", "x-ewiki-column": "day"},
		"note": {"type": "string", "maxLength": 800},
		"tags": {"type": "array", "items": {"type": "string"}},
		"n": {"type": "number"}, "ok": {"type": "boolean"}}}`
	defs, err := checkElementData(mf("review", good))
	if err != nil {
		t.Fatal(err)
	}
	k := defs["review"].kind
	if k.Kind != "example.test.review" || !k.Portable || len(k.Fields) != 7 {
		t.Fatalf("kind: %+v", k)
	}
	// the order of the schema; the titles by language (x-ewiki-i18n)
	if f := k.Fields[0]; f.Key != "state" || f.Labels["en"] != "State" || f.Labels["de"] != "Stand" || k.Fields[6].Key != "ok" || k.Fields[1].Labels["en"] != "who" {
		t.Fatalf("order and labels: %+v", k.Fields)
	}
	want := map[string][2]string{"state": {content.DataChoice, "state"}, "who": {content.DataPerson, "person"}, "when": {content.DataDay, "day"},
		"note": {content.DataLong, ""}, "tags": {content.DataList, ""}, "n": {content.DataNumber, ""}, "ok": {content.DataBool, ""}}
	for _, f := range k.Fields {
		if w := want[f.Key]; f.Type != w[0] || f.Column != w[1] || f.Required != (f.Key == "state") {
			t.Fatalf("field %s: %+v", f.Key, f)
		}
	}
	for _, c := range []struct{ key, schema, want string }{
		{"Bad-Key", good, "a key of"},
		{"review", `{"type": "object", "properties": {"a": {"type": "boolean"}}}`, "additionalProperties"},
		{"review", `{"type": "array"}`, "an object"},
		{"review", `{"type": "object", "additionalProperties": false, "properties": {"a": {"type": "object"}}}`, "does not translate"},
		{"review", `{"type": "object", "additionalProperties": false, "properties": {"a": {"type": "string"}}}`, "maxLength"},
		{"review", `{"type": "object", "additionalProperties": false, "properties": {"a": {"type": ["string", "null"], "maxLength": 5}}}`, "one type"},
		{"review", `{"type": "object", "additionalProperties": false, "properties": {"a": {"type": "string", "x-ewiki-type": "person"}}}`, "x-ewiki-type"},
		{"review", `{"type": "object", "additionalProperties": false, "properties": {"a": {"type": "boolean", "x-ewiki-column": "num"}}}`, "column"},
		{"review", `{"type": "object", "additionalProperties": false, "properties": {"a": {"type": "number", "x-ewiki-column": "num"}, "b": {"type": "number", "x-ewiki-column": "num"}}}`, "column"},
		{"review", `{"type": "object", "additionalProperties": false, "properties": {"a": {"type": "array", "items": {"type": "integer"}}}}`, "array holds texts"},
	} {
		if _, err := checkElementData(mf(c.key, c.schema)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %s: %v, want %q", c.key, c.schema, err, c.want)
		}
	}
	twice := mf("review", good)
	twice.ElementData = append(twice.ElementData, twice.ElementData[0])
	if _, err := checkElementData(twice); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("a key twice: %v", err)
	}
}
