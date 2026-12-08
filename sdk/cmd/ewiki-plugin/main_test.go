package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPackCheck: the example plugin's manifest with a program packs and
// checks; a program named after another plugin is refused and leaves no
// package behind.
func TestPackCheck(t *testing.T) {
	raw, err := os.ReadFile("../../examples/hello/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	build := func(program string) string {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), raw, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "bin", "linux-amd64"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "bin", "linux-amd64", program), []byte("\x7fELF"), 0o755); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	out := filepath.Join(t.TempDir(), "hello.ewp")
	var log bytes.Buffer
	if err := run([]string{"pack", build("example.hello"), out}, &log); err != nil {
		t.Fatal(err)
	}
	log.Reset()
	if err := run([]string{"check", out}, &log); err != nil || !strings.Contains(log.String(), "example.hello 1.0.0") {
		t.Fatalf("check: %v %s", err, log.String())
	}
	bad := filepath.Join(t.TempDir(), "bad.ewp")
	if err := run([]string{"pack", build("example.other"), bad}, &log); err == nil {
		t.Fatal("a program named after another plugin was packed")
	}
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Fatal("a refused package was left behind")
	}
	if err := run([]string{"unpack"}, &log); err == nil {
		t.Fatal("an unknown command")
	}
}
