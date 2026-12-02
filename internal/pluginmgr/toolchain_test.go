package pluginmgr

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// Building needs go and node; npm only where the frontend modules are
// missing. The full image brings the modules and no npm (issue #315).
func TestBuildNeedsNpmOnlyWithoutModules(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	tool := func(name string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o700); err != nil { // #nosec G306 -- an executable for the test
			t.Fatal(err)
		}
	}
	tool("go")
	tool("node")
	t.Setenv("PATH", bin)
	t.Setenv("EWIKI_IMAGE", "")
	st, err := config.Open(filepath.Join(t.TempDir(), "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	m := New(root, st, nil)
	if got := m.BuildUnavailable(); got != "toolchain" {
		t.Fatalf("without modules and without npm: %q", got)
	}
	if err := os.MkdirAll(filepath.Join(root, "web", "node_modules", "esbuild"), 0o750); err != nil {
		t.Fatal(err)
	}
	if got := m.BuildUnavailable(); got != "" {
		t.Fatalf("with the modules, without npm: %q", got)
	}
	if err := os.RemoveAll(filepath.Join(root, "web")); err != nil {
		t.Fatal(err)
	}
	tool("npm")
	if got := m.BuildUnavailable(); got != "" {
		t.Fatalf("without modules, with npm: %q", got)
	}
	// node is always needed (build.mjs)
	if err := os.Remove(filepath.Join(bin, "node")); err != nil {
		t.Fatal(err)
	}
	if got := m.BuildUnavailable(); got != "toolchain" {
		t.Fatalf("without node: %q", got)
	}
}
