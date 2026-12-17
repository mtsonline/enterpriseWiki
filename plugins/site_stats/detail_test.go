package site_stats

import (
	"testing"
	"time"
)

// TestSize: sizes are checked and rounded; nonsense is dropped.
func TestSize(t *testing.T) {
	for in, want := range map[[2]string]string{
		{"1920x1080", "1"}: "1920x1080", {"1283x717", "50"}: "1300x700", {"10x10", "50"}: "50x50",
		{"99999x1", "1"}: "", {"0x100", "1"}: "", {"1920*1080", "1"}: "", {"", "1"}: "", {"30000x200", "1"}: "",
	} {
		step := 1
		if in[1] == "50" {
			step = 50
		}
		if got := size(in[0], step); got != want {
			t.Errorf("size(%q, %d) = %q, want %q", in[0], step, got, want)
		}
	}
}

// TestRoundTime: down to whole hours of the chosen length, in UTC.
func TestRoundTime(t *testing.T) {
	at := time.Date(2026, 12, 13, 17, 45, 12, 0, time.FixedZone("CET", 3600))
	for hours, want := range map[int]string{1: "2026-12-13T16:00:00Z", 6: "2026-12-13T12:00:00Z", 24: "2026-12-13T00:00:00Z"} {
		if got := roundTime(at, hours).Format(time.RFC3339); got != want {
			t.Errorf("roundTime(%d) = %s, want %s", hours, got, want)
		}
	}
}

// TestCityName: the name with the country, cleaned and shortened.
func TestCityName(t *testing.T) {
	for in, want := range map[[2]string]string{
		{"Vienna", "AT"}: "Vienna, AT", {"  New\nYork ", "US"}: "New York, US", {"Somewhere", "x"}: "Somewhere", {"", "AT"}: "",
	} {
		if got := cityName(in[0], in[1]); got != want {
			t.Errorf("cityName(%q, %q) = %q, want %q", in[0], in[1], got, want)
		}
	}
}

// TestDecodeInstance: defaults for what is missing, unknown and invalid
// settings refused.
func TestDecodeInstance(t *testing.T) {
	s, err := decodeInstance([]byte(`{"guests":"off"}`))
	if err != nil || s.Guests != modeOff || s.Users != modeCount || !s.Visits || s.VisitHours != 1 || s.MinCount != 3 || s.DeviceProps != deviceConsent {
		t.Fatalf("defaults: %+v %v", s, err)
	}
	for _, raw := range []string{`{"nonsense":1}`, `{"guests":"maybe"}`, `{"visit_hours":5}`, `{"visit_days":0}`, `{"min_count":-1}`, `{"device_props":"sometimes"}`, `{"exclude_groups":[0]}`} {
		if _, err := decodeInstance([]byte(raw)); err == nil {
			t.Errorf("%s: accepted", raw)
		}
	}
}
