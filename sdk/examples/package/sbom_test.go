package main

import (
	"debug/buildinfo"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestSBOMListsEveryModule: the bill of materials of the example lists
// every Go module compiled into its program, as the wiki demands when the
// package is handed in. A new dependency fails here first.
func TestSBOMListsEveryModule(t *testing.T) {
	prog := filepath.Join(t.TempDir(), "example.package")
	build := exec.Command("go", "build", "-o", prog, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	bi, err := buildinfo.ReadFile(prog)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("sbom.cdx.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Components []struct {
			Name string `json:"name"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, c := range doc.Components {
		listed[c.Name] = true
	}
	for _, d := range bi.Deps {
		if !listed[d.Path] {
			t.Errorf("sbom.cdx.json does not list %s", d.Path)
		}
	}
}
