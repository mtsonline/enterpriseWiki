package actions

import (
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// TestCategoryRightsHaveTheParts: every part of manage is a category right
// of the register, and every named right of the register is a part.
func TestCategoryRightsHaveTheParts(t *testing.T) {
	parts := perm.ManageParts()
	if len(parts) == 0 {
		t.Fatal("no parts of manage declared")
	}
	for _, p := range parts {
		if !CategoryRights[p] {
			t.Errorf("part %s is missing in CategoryRights", p)
		}
	}
	for k := range CategoryRights {
		if strings.HasPrefix(k, "core.category.") {
			continue // the access bits
		}
		if d, ok := perm.Lookup(k); !ok || !d.ManagePart {
			t.Errorf("CategoryRights names %s, which is no part of manage", k)
		}
	}
}
