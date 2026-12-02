package content

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// TestReservedCoversRoutes: every first segment of an address of the
// interface (routes of web/src and of the plugins) is reserved, so no page,
// category or short URL of the top level can hide it (or be hidden by it).
func TestReservedCoversRoutes(t *testing.T) {
	files, err := filepath.Glob("../../web/src/*.ts")
	if err != nil {
		t.Fatal(err)
	}
	plugins, _ := filepath.Glob("../../plugins/*/web/*.ts")
	files = append(files, plugins...)
	route := regexp.MustCompile(`(?:route|registerRoute)\('/([a-z0-9.-]+)`)
	seen := 0
	for _, f := range files {
		b, err := os.ReadFile(f) // #nosec G304 -- source files of the repository
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range route.FindAllStringSubmatch(string(b), -1) {
			seen++
			if !Reserved(m[1]) {
				t.Errorf("%s: the route /%s is not reserved (content.reserved)", f, m[1])
			}
		}
	}
	if seen < 10 {
		t.Fatalf("found only %d routes: the pattern no longer fits web/src/main.ts", seen)
	}
}
