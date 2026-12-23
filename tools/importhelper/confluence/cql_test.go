package confluence

import (
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func TestParseCQL(t *testing.T) {
	cases := []struct {
		in       string
		want     []cqlFilter
		order    *cqlSort
		complete bool
	}{
		{`label = "meeting-notes" and space = currentSpace()`, []cqlFilter{{"tag", "=", []string{"meeting-notes"}, false}, {"category", "=", []string{"currentSpace()"}, false}}, nil, true},
		{`label in ("a","b and c") AND type = page and space not in (X, Y)`, []cqlFilter{{"tag", "=", []string{"a", "b and c"}, false}, {"type", "=", []string{"page"}, false}, {"category", "=", []string{"X", "Y"}, true}}, nil, true},
		{`title ~ "Plan \"A\"" and created >= "2024-01-01" and ancestor = 12345`, []cqlFilter{{"title", "~", []string{`Plan "A"`}, false}, {"created", ">=", []string{"2024-01-01"}, false}, {"below", "=", []string{"12345"}, false}}, nil, true},
		{`label != draft order by created desc`, []cqlFilter{{"tag", "=", []string{"draft"}, true}}, &cqlSort{"created", true}, true},
		{`label = a and (space = X or space = Y)`, []cqlFilter{{"tag", "=", []string{"a"}, false}}, nil, false},
		{`label = a or label = b`, nil, nil, false},
		{`unknownfield = 1 and label = "x"`, []cqlFilter{{"tag", "=", []string{"x"}, false}}, nil, false},
		{`label in "a"`, nil, nil, false},
		{`lastmodified >= now("-4w") and creator = currentUser() ORDER BY title`, []cqlFilter{{"updated", ">=", []string{`now("-4w")`}, false}, {"author", "=", []string{"currentUser()"}, false}}, &cqlSort{"title", false}, true},
		{`label = a order by created desc, title`, []cqlFilter{{"tag", "=", []string{"a"}, false}}, nil, false},
	}
	for _, tc := range cases {
		got, order, complete := parseCQL(tc.in)
		if !reflect.DeepEqual(got, tc.want) || !reflect.DeepEqual(order, tc.order) || complete != tc.complete {
			t.Errorf("%s:\n got %+v %+v %v\nwant %+v %+v %v", tc.in, got, order, complete, tc.want, tc.order, tc.complete)
		}
	}
}

func TestCQLShape(t *testing.T) {
	for in, want := range map[string]string{
		`label = "meeting-notes" and space = currentSpace()`:                             `label = x and space = currentspace()`,
		`label in ("secret-a", 'secret b', plain) AND type = page order by created DESC`: `label in (x, x, x) and type = "page" order by created desc`,
		`(space = SECRET or space.key = "S2") and not label = "x y"`:                     `(space = x or space.key = x) and not label = x`,
		`lastmodified >= now("-4w") and creator = currentUser()`:                         `lastmodified >= now("-4w") and creator = currentuser()`,
		`myapp.field ~ "secret" and title !~ "a \" b" and ancestor = 12345`:              `field ~ x and title !~ x and ancestor = x`,
		`label = "open quote and space = SECRET`:                                         `label = x`,
		`secret words without any operator`:                                              `x x x x x`,
		`label = label and space not in (space, title)`:                                  `label = x and space not in (x, x)`,
		``: ``,
	} {
		if got := cqlShape(in); got != want {
			t.Errorf("%s\n got %s\nwant %s", in, got, want)
		}
	}
	// nothing of a value is ever part of a shape
	for _, in := range []string{`label = "Geheim" and titel = Geheim`, `Geheim`, `"Geheim`, `label in (Geheim`, `x = 'Geheim' order by Geheim`} {
		if got := cqlShape(in); strings.Contains(strings.ToLower(got), "geheim") {
			t.Errorf("%s: the shape %q holds a value", in, got)
		}
	}
	long := cqlShape(strings.Repeat(`label = "a" and `, 200))
	if n := len(strings.Fields(long)); n > maxQueryTokens || !strings.HasSuffix(long, "= x") {
		t.Errorf("a long query is not cut after a value: %d words, …%s", n, long[len(long)-20:])
	}
	// the shape of a shape is the shape: the copy of an export gives the
	// same report as the export
	for _, in := range []string{long, `label in ("a", b) and (space = currentSpace() or creator = currentUser()) and x.y ~ "z" and created > now("-1d") order by created desc, title`} {
		if once, twice := cqlShape(in), cqlShape(cqlShape(in)); once != twice {
			t.Errorf("not stable:\n%s\n%s", once, twice)
		}
	}
}

// testValuer replaces every value by a fixed word per kind.
type testValuer struct{}

func (testValuer) value(k kind, v string) string {
	switch k {
	case kLabel:
		return "label-1"
	case kSpaceKey:
		return "SP1"
	case kTitle:
		return "title 1"
	case kMacroName, kParamName:
		return v
	}
	return "lorem"
}

// The report counts the queries of a macro by their build, and the copy
// of a body keeps the build and no value.
func TestQueryShapesInBodies(t *testing.T) {
	body := `<ac:structured-macro ac:name="detailssummary"><ac:parameter ac:name="cql">label = &quot;Geheim&quot; and space = currentSpace()</ac:parameter><ac:parameter ac:name="headings">Geheim</ac:parameter></ac:structured-macro>` +
		`<ac:structured-macro ac:name="detailssummary"><ac:parameter ac:name="cql"><![CDATA[label = "Anders" and space = currentSpace()]]></ac:parameter></ac:structured-macro>`
	facts := newBodyFacts()
	out, err := walkBody(body, testValuer{}, facts)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `label = &#34;label-1&#34; and space = currentspace()`) && !strings.Contains(out, `label = &quot;label-1&quot; and space = currentspace()`) || !strings.Contains(out, `<![CDATA[label = "label-1" and space = currentspace()]]>`) {
		t.Errorf("the copy does not ask the same with pseudonyms: %s", out)
	}
	shape := `label = x and space = currentspace()`
	if got := facts.Macros["detailssummary"].Queries; len(got) != 1 || got[shape] != 2 {
		t.Errorf("queries %v", got)
	}
	if strings.Contains(out, "Geheim") || strings.Contains(out, "Anders") || strings.Count(out, "label = ") != 2 {
		t.Errorf("the copy holds a value of a query or lost its build: %s", out)
	}
	again := newBodyFacts()
	if _, err := walkBody(out, nil, again); err != nil {
		t.Fatal(err)
	}
	if got := again.Macros["detailssummary"].Queries; len(got) != 1 || got[shape] != 2 {
		t.Errorf("queries of the copy %v", got)
	}
}

// The copy of an export keeps how the query of a list is built and none
// of its values, also when the same value stands elsewhere in the export;
// the report of the copy counts the same builds as the report of the
// export.
func TestAnonymizedCopyKeepsTheBuildOfQueries(t *testing.T) {
	query := `<ac:structured-macro ac:name="detailssummary"><ac:parameter ac:name="cql">label = &quot;secret-label&quot; and space = SECRETKEY and title ~ &quot;SECRET Page&quot; order by created desc</ac:parameter></ac:structured-macro>`
	entities := strings.Replace(testEntities(), testBody, testBody+query, 1)
	if !strings.Contains(entities, "secret-label") {
		t.Fatal("the test export does not hold the query")
	}
	file := writeTestExport(t, entities)
	out, _ := anonymizeFile(t, file, AnonymizeOptions{})
	shape := `label = x and space = x and title ~ x order by created desc`
	copied := regexp.MustCompile(`label = (?:&#34;|&quot;|")label-[0-9a-f]+(?:&#34;|&quot;|") and space = (?:&#34;|&quot;|")SP[0-9A-F]+(?:&#34;|&quot;|") and title ~ (?:&#34;|&quot;|")[Tt]itle [0-9a-f]+(?:&#34;|&quot;|") order by created desc`)
	found := false
	for name, content := range readZip(t, out) {
		all := strings.ReplaceAll(name+"\n"+content, "inhouse-secretproject-macro", "")
		if m := secret.FindStringIndex(all); m != nil {
			t.Errorf("%s: content near %q", name, all[max(0, m[0]-80):min(len(all), m[1]+40)])
		}
		found = found || copied.MatchString(content)
	}
	if !found {
		t.Error("the copy does not hold the build of the query")
	}
	// the list of the copy asks what the list of the export asks: label,
	// space and title of the query are the pseudonyms of the copy, so the
	// query is understood in full from both
	for _, f := range []string{file, out} {
		e, err := Open(f, DefaultLimits())
		if err != nil {
			t.Fatal(err)
		}
		built := filepath.Join(t.TempDir(), "out.ewikiimport")
		if _, err := Build(e, built, true); err != nil {
			t.Fatal(err)
		}
		e.Close()
		m, _, _ := readImport(t, built)
		for _, l := range m.Losses {
			if strings.Contains(l.What, "list ") {
				t.Errorf("%s: %s", f, l.What)
			}
		}
		if all := readZip(t, built)["content.jsonl"]; !strings.Contains(all, "properties") || !strings.Contains(all, "+tag:") {
			t.Errorf("%s: no list with a label as its source in the import file", f)
		}
	}
	for _, f := range []string{file, out} {
		r := analyzeFile(t, f)
		m := macro(r, "detailssummary")
		if m == nil || len(m.Queries) != 1 || m.Queries[shape] != 1 {
			t.Errorf("%s: queries of the report: %+v", f, m)
		}
	}
}

// The words of a fixed choice that the conversion of lists reads stay in
// the copy; any other value of the same parameters is replaced.
func TestCopyKeepsWordsOfAFixedChoice(t *testing.T) {
	body := `<ac:structured-macro ac:name="contentbylabel"><ac:parameter ac:name="sort">modified</ac:parameter><ac:parameter ac:name="operator">AND</ac:parameter><ac:parameter ac:name="title">modified</ac:parameter></ac:structured-macro>` +
		`<ac:structured-macro ac:name="other"><ac:parameter ac:name="sort">Geheim</ac:parameter></ac:structured-macro>`
	out, err := walkBody(body, testValuer{}, newBodyFacts())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `ac:name="sort">modified<`) || !strings.Contains(out, `ac:name="operator">AND<`) {
		t.Errorf("the words of a fixed choice are gone: %s", out)
	}
	if strings.Contains(out, "Geheim") || strings.Contains(out, `ac:name="title">modified<`) {
		t.Errorf("another value stayed: %s", out)
	}
}
