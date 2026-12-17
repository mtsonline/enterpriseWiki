package app

import (
	"strings"
	"testing"
)

// TestCheckReport: a report of a plugin is shown only as a list of flat
// rows with the same keys, values text or numbers, within the limits.
func TestCheckReport(t *testing.T) {
	tb, err := checkReport(`[{"page": "Start", "views": 3}, {"page": "Plan", "views": 1.5}]`)
	if err != nil || strings.Join(tb.Columns, ",") != "page,views" || len(tb.Rows) != 2 || tb.Rows[1]["views"] != 1.5 || tb.Rows[0]["page"] != "Start" {
		t.Fatalf("a good report: %+v %v", tb, err)
	}
	if tb, err := checkReport(`[]`); err != nil || len(tb.Rows) != 0 {
		t.Fatalf("an empty report: %+v %v", tb, err)
	}
	var many, wide []string
	for i := range 1001 {
		many = append(many, `{"n": 1}`)
		if i < 21 {
			wide = append(wide, `"c`+strings.Repeat("x", i)+`": 1`)
		}
	}
	for name, raw := range map[string]string{
		"no list":           `{"page": "Start"}`,
		"other columns":     `[{"page": "a"}, {"title": "b"}]`,
		"a column too many": `[{"page": "a"}, {"page": "b", "views": 2}]`,
		"a nested value":    `[{"page": {"html": "<b>x</b>"}}]`,
		"a list as value":   `[{"page": ["a"]}]`,
		"a yes or no":       `[{"page": true}]`,
		"too many rows":     "[" + strings.Join(many, ",") + "]",
		"too many columns":  "[{" + strings.Join(wide, ",") + "}]",
		"too large":         `[{"page": "` + strings.Repeat("x", 300<<10) + `"}]`,
	} {
		if _, err := checkReport(raw); err == nil {
			t.Errorf("%s: shown", name)
		}
	}
}
