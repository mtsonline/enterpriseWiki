package manifest

import (
	"os"
	"path/filepath"
	"testing"
)

// TestExampleManifests: the manifest of every example plugin loads (a
// comma in a YAML flow map once broke one without any other test noticing).
func TestExampleManifests(t *testing.T) {
	files, err := filepath.Glob("../examples/*/plugin.yaml")
	if err != nil || len(files) < 3 {
		t.Fatalf("example manifests: %v %v", files, err)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f) // #nosec G304 -- files of the repository
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Load(raw); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}
