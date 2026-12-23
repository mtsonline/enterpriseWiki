package examplerun

import (
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"
)

// TestFill: the placeholders mean the same wherever examples run.
func TestFill(t *testing.T) {
	var ans any
	if err := json.Unmarshal([]byte(`{"id": 7, "name": "Plan", "tags": ["a", "b"], "items": [{"n": 1}, {"n": 2}]}`), &ans); err != nil {
		t.Fatal(err)
	}
	vars := map[string]any{"acme.x.create#default": ans, "acme.x.create#default" + RawSuffix: `{"raw":1}`}
	got, err := FillGiven(`{"id": ${given.acme.x.create#default.id}, "n": "${given.acme.x.create#default.name}", `+
		`"t": ${given.acme.x.create#default.tags}, "last": ${given.acme.x.create#default.items.-1.n}, "r": ${given.acme.x.create#default.$raw}}`, vars)
	if err != nil || got != `{"id": 7, "n": "Plan", "t": ["a","b"], "last": 2, "r": {"raw":1}}` {
		t.Fatalf("%s %v", got, err)
	}
	for _, bad := range []string{"${given.acme.y.create#default.id}", "${given.acme.x.create#default.none}", "${given.acme.x.create#default.items.5}"} {
		if _, err := FillGiven(bad, vars); err == nil {
			t.Errorf("%s: no error", bad)
		}
	}
	now := time.Date(2026, 12, 30, 23, 0, 0, 0, time.UTC)
	if got := FillDaysAhead("${days_ahead:2}", now); got != "2027-01-01T16:00:00Z" {
		t.Errorf("days ahead: %s", got)
	}
	var seq atomic.Int64
	if got := FillUnique("${unique}-${unique}-${unique_lang}", &seq); got != "x2-x3-qab" {
		t.Errorf("unique: %s", got)
	}
}

// TestSubset: objects partly, every wanted item somewhere in a list,
// everything else equal.
func TestSubset(t *testing.T) {
	var got any
	_ = json.Unmarshal([]byte(`{"a": 1, "b": {"c": "x", "d": true}, "l": [{"n": 1}, {"n": 2, "m": 3}]}`), &got)
	for want, ok := range map[string]bool{
		`{"a": 1}`:            true,
		`{"b": {"c": "x"}}`:   true,
		`{"l": [{"n": 2}]}`:   true,
		`{"a": 2}`:            false,
		`{"l": [{"n": 4}]}`:   false,
		`{"z": null}`:         true,
		`{"b": {"d": false}}`: false,
		`{"l": {"n": 1}}`:     false,
	} {
		var w any
		if err := json.Unmarshal([]byte(want), &w); err != nil {
			t.Fatal(err)
		}
		if Subset(w, got) != ok {
			t.Errorf("%s: want %v", want, ok)
		}
	}
}
