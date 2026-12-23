package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/sdk/pkg"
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
		copyTexts(t, dir)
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
	// migrations without a database of its own would never run: refused
	withMigration := build("example.hello")
	if err := os.MkdirAll(filepath.Join(withMigration, "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(withMigration, "migrations", "0001_notes.sql"), []byte("CREATE TABLE notes (id bigint);\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"pack", withMigration, filepath.Join(t.TempDir(), "mig.ewp")}, &log); err == nil || !strings.Contains(err.Error(), "database: true") {
		t.Fatalf("migrations without database: true: %v", err)
	}
	// texts the manifest names must be in the package, and none it does not name
	noTexts := build("example.hello")
	if err := os.Remove(filepath.Join(noTexts, "locales", "de.json")); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"pack", noTexts, filepath.Join(t.TempDir(), "notexts.ewp")}, &log); err == nil || !strings.Contains(err.Error(), "locales/de.json") {
		t.Fatalf("named texts missing: %v", err)
	}
	extra := build("example.hello")
	if err := os.WriteFile(filepath.Join(extra, "locales", "fr.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"pack", extra, filepath.Join(t.TempDir(), "extra.ewp")}, &log); err == nil || !strings.Contains(err.Error(), "locales/fr.json") {
		t.Fatalf("texts the manifest does not name: %v", err)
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
	copyTexts(t, src)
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
	// the partner changes keys: the old and the new key sign the change,
	// the new key signs the package with it
	next := filepath.Join(dir, "next")
	if err := run([]string{"keygen", next}, &log); err != nil {
		t.Fatal(err)
	}
	var change bytes.Buffer
	if err := run([]string{"key-change", partner + ".key", next + ".key", "example.hello"}, &change); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "change.json"), change.Bytes(), 0o644)
	if err := run([]string{"sign", file, next + ".key", "--key-change", filepath.Join(dir, "change.json")}, &log); err != nil {
		t.Fatal(err)
	}
	log.Reset()
	if err := run([]string{"check", file}, &log); err != nil || !strings.Contains(log.String(), "the key follows key ") {
		t.Fatalf("key change: %v %s", err, log.String())
	}
	// a change for another key than the one that signs: refused
	if err := run([]string{"sign", file, project + ".key", "--key-change", filepath.Join(dir, "change.json")}, &log); err == nil {
		t.Fatal("signed with a key change for another key")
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

// TestRevoke: the project's revocation list from a file of entries; the
// SDK reads it back with the project's key.
func TestRevoke(t *testing.T) {
	dir := t.TempDir()
	project := filepath.Join(dir, "project")
	var log bytes.Buffer
	if err := run([]string{"keygen", project}, &log); err != nil {
		t.Fatal(err)
	}
	entries := filepath.Join(dir, "entries.json")
	_ = os.WriteFile(entries, []byte(`[{"plugin": "acme.board", "versions": ["1.0.0"], "reason": "broken"}]`), 0o644)
	var list bytes.Buffer
	if err := run([]string{"revoke", project + ".key", "7", entries}, &list); err != nil {
		t.Fatal(err)
	}
	pubText, _ := os.ReadFile(project + ".pub")
	pub, err := pkg.ParsePublicKey(string(pubText))
	if err != nil {
		t.Fatal(err)
	}
	r, err := pkg.ParseRevocations(list.Bytes(), []pkg.PublicKey{pub})
	if err != nil || r.Serial != 7 || len(r.Entries) != 1 {
		t.Fatalf("list: %v %+v", err, r)
	}
	_ = os.WriteFile(entries, []byte(`[{"plugin": "acme.board", "reason": "x", "extra": 1}]`), 0o644)
	if err := run([]string{"revoke", project + ".key", "8", entries}, &list); err == nil {
		t.Fatal("an entry with an unknown field was taken")
	}
}

// copyTexts copies the example's texts (manifest: languages) and the
// scripts and pictures of its views (manifest: ui) into dir.
func copyTexts(t *testing.T, dir string) {
	t.Helper()
	if err := os.CopyFS(filepath.Join(dir, "ui"), os.DirFS("../../examples/hello/ui")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "locales"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, lang := range []string{"en", "de"} {
		raw, err := os.ReadFile(filepath.Join("../../examples/hello/locales", lang+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "locales", lang+".json"), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
