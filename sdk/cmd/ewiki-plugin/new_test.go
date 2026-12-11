package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// prepare makes a new plugin ready to build without the network: the
// scaffold needs no module the SDK does not need itself, so the checksums
// of the SDK are enough and the module cache of the SDK tests has them.
// (go mod tidy would also look for the modules of the tests of every
// dependency, which are not in the cache.)
func prepare(t *testing.T, dir string) {
	t.Helper()
	sum, err := os.ReadFile("../../go.sum")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.sum"), sum, 0o644); err != nil {
		t.Fatal(err)
	}
}

// goIn runs a command of Go in dir. The modules come from the cache; the
// go.sum of the SDK (see prepare) pins every version, so a module missing
// in the cache (such as the go.mod of an old test dependency that only the
// new plugin's module graph needs) is fetched and checked against it.
func goIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod")
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, b)
	}
	return string(b)
}

// TestNewPlugin: a new plugin builds, passes its own tests and lint with
// the rules of the project (--strict), and packs like the wiki reads it.
func TestNewPlugin(t *testing.T) {
	sdk, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "sheet")
	var log bytes.Buffer
	if err := run([]string{"new", "--sdk", sdk, "--author", "Example", "acme.time-sheet", dir}, &log); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"plugin.yaml", "main.go", "main_test.go", "go.mod", "README.md"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	prepare(t, dir)
	if out := goIn(t, dir, "test", "./..."); !strings.Contains(out, "ok") {
		t.Fatalf("go test: %s", out)
	}
	log.Reset()
	if err := run([]string{"lint", "--strict", dir}, &log); err != nil {
		t.Fatalf("lint of a new plugin: %v\n%s", err, log.String())
	}
	// the program and the manifest pack as the README says
	dist := filepath.Join(t.TempDir(), "dist")
	if err := os.MkdirAll(filepath.Join(dist, "bin", "linux-amd64"), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "plugin.yaml"))
	if err := os.WriteFile(filepath.Join(dist, "plugin.yaml"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-trimpath", "-o", filepath.Join(dist, "bin", "linux-amd64", "acme.time-sheet"), ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOPROXY=off", "CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, b)
	}
	if err := run([]string{"pack", dist, filepath.Join(t.TempDir(), "p.ewp")}, &log); err != nil {
		t.Fatalf("pack: %v", err)
	}
}

// TestNewRefuses: no plugin with an id outside the rules, none of the
// core, and nothing written into a directory that is not empty.
func TestNewRefuses(t *testing.T) {
	full := t.TempDir()
	if err := os.WriteFile(filepath.Join(full, "keep.txt"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"one part":        {"new", "timesheet", filepath.Join(t.TempDir(), "a")},
		"upper case":      {"new", "Acme.Sheet", filepath.Join(t.TempDir(), "b")},
		"the core's":      {"new", "core.sheet", filepath.Join(t.TempDir(), "c")},
		"not empty":       {"new", "acme.sheet", full},
		"no SDK at --sdk": {"new", "--sdk", t.TempDir(), "acme.sheet", filepath.Join(t.TempDir(), "d")},
	} {
		if err := run(args, &bytes.Buffer{}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(full, "keep.txt")); string(b) != "mine" {
		t.Fatal("a file in the directory was changed")
	}
	if entries, _ := os.ReadDir(full); len(entries) != 1 {
		t.Fatalf("files were written into a directory that was not empty: %d", len(entries))
	}
}
