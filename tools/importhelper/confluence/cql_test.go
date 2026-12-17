package confluence

import (
	"reflect"
	"testing"
)

func TestParseCQL(t *testing.T) {
	cases := []struct {
		in       string
		want     []cqlFilter
		complete bool
	}{
		{`label = "meeting-notes" and space = currentSpace()`, []cqlFilter{{"tag", "=", []string{"meeting-notes"}, false}, {"category", "=", []string{"currentSpace()"}, false}}, true},
		{`label in ("a","b and c") AND type = page and space not in (X, Y)`, []cqlFilter{{"tag", "=", []string{"a", "b and c"}, false}, {"type", "=", []string{"page"}, false}, {"category", "=", []string{"X", "Y"}, true}}, true},
		{`title ~ "Plan \"A\"" and created >= "2024-01-01" and ancestor = 12345`, []cqlFilter{{"title", "~", []string{`Plan "A"`}, false}, {"created", ">=", []string{"2024-01-01"}, false}, {"below", "=", []string{"12345"}, false}}, true},
		{`label != draft order by created desc`, []cqlFilter{{"tag", "=", []string{"draft"}, true}}, false},
		{`label = a and (space = X or space = Y)`, []cqlFilter{{"tag", "=", []string{"a"}, false}}, false},
		{`label = a or label = b`, nil, false},
		{`unknownfield = 1 and label = "x"`, []cqlFilter{{"tag", "=", []string{"x"}, false}}, false},
		{`label in "a"`, nil, false},
	}
	for _, tc := range cases {
		got, complete := parseCQL(tc.in)
		if !reflect.DeepEqual(got, tc.want) || complete != tc.complete {
			t.Errorf("%s:\n got %+v %v\nwant %+v %v", tc.in, got, complete, tc.want, tc.complete)
		}
	}
}
