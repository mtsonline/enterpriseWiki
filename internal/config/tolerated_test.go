package config

import (
	"strings"
	"testing"
)

// TestValidateTolerated: tolerated migrations need a version, the name of
// a migration file and a SHA-256 sum.
func TestValidateTolerated(t *testing.T) {
	sum := strings.Repeat("a", 64)
	if err := ValidateTolerated([]ToleratedMigration{{Version: 2, Name: "0002_more.sql", Sum: sum}}); err != nil {
		t.Fatal(err)
	}
	for name, m := range map[string]ToleratedMigration{
		"no version":     {Name: "0002_more.sql", Sum: sum},
		"no file name":   {Version: 2, Name: "../x.sql", Sum: sum},
		"short sum":      {Version: 2, Name: "0002_more.sql", Sum: "abc"},
		"upper case sum": {Version: 2, Name: "0002_more.sql", Sum: strings.Repeat("A", 64)},
	} {
		if ValidateTolerated([]ToleratedMigration{m}) == nil {
			t.Errorf("%s accepted", name)
		}
	}
	many := make([]ToleratedMigration, 101)
	for i := range many {
		many[i] = ToleratedMigration{Version: i + 1, Name: "0001_x.sql", Sum: sum}
	}
	if ValidateTolerated(many) == nil {
		t.Error("101 accepted")
	}
}
