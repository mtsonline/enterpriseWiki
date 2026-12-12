package core_tasks

import (
	"encoding/json"
	"slices"
	"testing"
)

// TestOthersChanged: only people other than oneself who are added or
// removed count as assigning (adding or removing oneself is always free).
func TestOthersChanged(t *testing.T) {
	raw := func(s string) json.RawMessage {
		if s == "" {
			return nil
		}
		return json.RawMessage(s)
	}
	for _, c := range []struct {
		old, new string
		want     []int64
	}{
		{"", "[7]", nil},
		{"[7]", "", nil},
		{"", "[7,8]", []int64{8}},
		{"[8]", "[7,8]", nil},
		{"[8]", "[7]", []int64{8}},
		{"[7,8]", "[8,7]", nil},
		{"8", "", []int64{8}},
		{"", "[9,10]", []int64{9, 10}},
	} {
		if got := othersChanged(raw(c.old), raw(c.new), 7); !slices.Equal(got, c.want) {
			t.Errorf("%s → %s: %v, want %v", c.old, c.new, got, c.want)
		}
	}
}
