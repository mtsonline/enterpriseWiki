package app

import (
	"slices"
	"testing"
)

// TestCompareSemver: the precedence of Semantic Versioning 2.0.0 (its
// example chain, build metadata ignored).
func TestCompareSemver(t *testing.T) {
	chain := []string{"1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.0.1", "1.1.0", "1.10.0", "2.0.0"}
	for i := range chain {
		for j := range chain {
			want := cmpInt(i, j)
			if got := compareSemver(chain[i], chain[j]); got != want {
				t.Errorf("compare(%s, %s) = %d, want %d", chain[i], chain[j], got, want)
			}
		}
	}
	if compareSemver("1.2.3+build.1", "1.2.3+build.2") != 0 {
		t.Error("build metadata counts")
	}
}

// TestNewMigrations: only migration files the version before lacks.
func TestNewMigrations(t *testing.T) {
	view := func(paths ...string) *SDKPackageView {
		v := &SDKPackageView{}
		for _, p := range paths {
			v.Files = append(v.Files, SDKPackageFile{Path: p})
		}
		return v
	}
	from := view("plugin.yaml", "migrations/0001_a.sql")
	to := view("plugin.yaml", "migrations/0001_a.sql", "migrations/0002_b.sql", "docs/de/x.sql")
	if got := newMigrations(from, to); !slices.Equal(got, []string{"migrations/0002_b.sql"}) {
		t.Fatalf("new migrations: %v", got)
	}
	if got := newMigrations(to, to); len(got) != 0 {
		t.Fatalf("same version: %v", got)
	}
}
