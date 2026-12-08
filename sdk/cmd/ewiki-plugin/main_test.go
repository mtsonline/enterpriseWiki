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

// TestSignFlow: keys made by keygen sign a package; check names the key;
// a partner signs with the project's endorsement of its key.
func TestSignFlow(t *testing.T) {
	raw, err := os.ReadFile("../../examples/hello/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.MkdirAll(filepath.Join(src, "bin", "linux-amd64"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(src, "plugin.yaml"), raw, 0o644)
	_ = os.WriteFile(filepath.Join(src, "bin", "linux-amd64", "example.hello"), []byte("\x7fELF"), 0o755)
	file := filepath.Join(dir, "hello.ewp")
	var log bytes.Buffer
	if err := run([]string{"pack", src, file}, &log); err != nil {
		t.Fatal(err)
	}
	project, partner := filepath.Join(dir, "project"), filepath.Join(dir, "partner")
	for _, k := range []string{project, partner} {
		if err := run([]string{"keygen", k}, &log); err != nil {
			t.Fatal(err)
		}
	}
	if st, err := os.Stat(project + ".key"); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("secret key file: %v %v", st.Mode(), err)
	}
	if err := run([]string{"keygen", project}, &log); err == nil {
		t.Fatal("keygen overwrote a key")
	}
	log.Reset()
	if err := run([]string{"check", file}, &log); err != nil || !strings.Contains(log.String(), "unsigned") {
		t.Fatalf("unsigned: %v %s", err, log.String())
	}
	if err := run([]string{"sign", file, project + ".key"}, &log); err != nil {
		t.Fatal(err)
	}
	log.Reset()
	if err := run([]string{"check", file}, &log); err != nil || !strings.Contains(log.String(), "signed with key") {
		t.Fatalf("signed: %v %s", err, log.String())
	}
	// the partner: endorsed for its namespace, then signs
	var e bytes.Buffer
	if err := run([]string{"endorse", project + ".key", partner + ".pub", "Example Partner", "2099-12-31", "example"}, &e); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "endorsement.json"), e.Bytes(), 0o644)
	if err := run([]string{"sign", file, partner + ".key", filepath.Join(dir, "endorsement.json")}, &log); err != nil {
		t.Fatal(err)
	}
	log.Reset()
	if err := run([]string{"check", file}, &log); err != nil || !strings.Contains(log.String(), "of Example Partner, endorsed until 2099-12-31") {
		t.Fatalf("partner: %v %s", err, log.String())
	}
	// an endorsement for another namespace: refused, the package unchanged
	var other bytes.Buffer
	_ = run([]string{"endorse", project + ".key", partner + ".pub", "Example Partner", "2099-12-31", "acme"}, &other)
	_ = os.WriteFile(filepath.Join(dir, "other.json"), other.Bytes(), 0o644)
	before, _ := os.ReadFile(file)
	if err := run([]string{"sign", file, partner + ".key", filepath.Join(dir, "other.json")}, &log); err == nil {
		t.Fatal("signed outside the endorsed namespace")
	}
	if after, _ := os.ReadFile(file); !bytes.Equal(before, after) {
		t.Fatal("a refused signing changed the package")
	}
}
