package content

import "testing"

// TestEffectiveRetention: per value the rule that keeps more; the order all
// <= daily <= weekly holds; without thinning on the site a category does not
// start it; a maximum age of 0 in a category keeps for ever.
func TestEffectiveRetention(t *testing.T) {
	n := func(v int) *int { return &v }
	site := RetentionValues{AllDays: 30, DailyDays: 90, WeeklyDays: 365, KeepDays: 730, KeepMin: 5}
	for _, tc := range []struct {
		name string
		site RetentionValues
		rule *CategoryRetention
		want RetentionValues
	}{
		{"no rule", site, nil, site},
		{"keeps more", site, &CategoryRetention{AllDays: n(100)}, RetentionValues{AllDays: 100, DailyDays: 100, WeeklyDays: 365, KeepDays: 730, KeepMin: 5}},
		{"never less", site, &CategoryRetention{AllDays: n(1), DailyDays: n(2), WeeklyDays: n(3), KeepDays: n(10)}, site},
		{"order", site, &CategoryRetention{DailyDays: n(400)}, RetentionValues{AllDays: 30, DailyDays: 400, WeeklyDays: 400, KeepDays: 730, KeepMin: 5}},
		{"for ever", site, &CategoryRetention{KeepDays: n(0)}, RetentionValues{AllDays: 30, DailyDays: 90, WeeklyDays: 365, KeepDays: 0, KeepMin: 5}},
		{"thinning off on the site", RetentionValues{KeepMin: 5}, &CategoryRetention{AllDays: n(100), KeepDays: n(50)}, RetentionValues{KeepMin: 5}},
	} {
		if got := effectiveRetention(tc.site, tc.rule); got != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
}
