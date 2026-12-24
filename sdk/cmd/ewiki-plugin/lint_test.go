package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// scaffoldManifest is the manifest of a new plugin (without Go code, so
// the tests of the rules run without building).
func scaffoldManifest(t *testing.T) (dir string, manifest string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "p")
	if err := run([]string{"new", "acme.sheet", dir}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"go.mod", "main.go", "main_test.go"} {
		if err := os.Remove(filepath.Join(dir, f)); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return dir, string(raw)
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestLintRules: each rule finds exactly its problem; a warning fails
// only with --strict, an error always.
func TestLintRules(t *testing.T) {
	for _, tc := range []struct {
		name    string
		change  func(t *testing.T, dir, manifest string)
		want    string
		warning bool
	}{
		{"no German name", func(t *testing.T, dir, m string) {
			write(t, filepath.Join(dir, "plugin.yaml"), strings.Replace(m, "name:\n  text: {en: Sheet, de: Sheet}", "name:\n  text: {en: Sheet}", 1))
		}, "name: needs an English and a German text", true},
		{"no German label of a permission", func(t *testing.T, dir, m string) {
			write(t, filepath.Join(dir, "plugin.yaml"), strings.Replace(m, ", de: Sheet nutzen}", "}", 1))
		}, "permissions[0].label: needs an English and a German text", true},
		{"no German title of a setting", func(t *testing.T, dir, m string) {
			write(t, filepath.Join(dir, "plugin.yaml"), m+"settings:\n  json: '{\"type\": \"object\", \"properties\": {\"color\": {\"type\": \"string\", \"title\": \"Colour\"}}}'\n")
		}, "settings.color: needs a German title", true},
		{"a licence that is not permissive", func(t *testing.T, dir, m string) {
			write(t, filepath.Join(dir, "plugin.yaml"), strings.Replace(m, "license: Apache-2.0", "license: GPL-3.0-only", 1))
		}, `license "GPL-3.0-only" is not one of the permissive licences`, true},
		{"an action outside the namespace", func(t *testing.T, dir, m string) {
			write(t, filepath.Join(dir, "plugin.yaml"), strings.Replace(m, "- id: acme.sheet.hello", "- id: other.hello", 1))
		}, "other.hello", false},
		{"migrations without a database", func(t *testing.T, dir, m string) {
			write(t, filepath.Join(dir, "migrations", "0001_sheets.sql"), "CREATE TABLE sheets (id bigint);")
		}, "migrations need a database of their own", false},
		{"a gap in the migrations", func(t *testing.T, dir, m string) {
			write(t, filepath.Join(dir, "plugin.yaml"), m+"database: true\n")
			write(t, filepath.Join(dir, "migrations", "0001_sheets.sql"), "CREATE TABLE sheets (id bigint);")
			write(t, filepath.Join(dir, "migrations", "0003_more.sql"), "ALTER TABLE sheets ADD x int;")
		}, "0002 is missing", false},
		{"a badly named migration", func(t *testing.T, dir, m string) {
			write(t, filepath.Join(dir, "plugin.yaml"), m+"database: true\n")
			write(t, filepath.Join(dir, "migrations", "1_Sheets.sql"), "CREATE TABLE sheets (id bigint);")
		}, "a migration is named NNNN_name.sql", false},
		{"a private key in a file", func(t *testing.T, dir, m string) {
			write(t, filepath.Join(dir, "testdata", "conf.txt"), "-----BEGIN PRIVATE KEY-----\nMC4CAQAwBQYDK2VwBCIEI\n-----END PRIVATE KEY-----\n")
		}, "testdata/conf.txt: error: looks like a secret key or token", false},
		{"a key file", func(t *testing.T, dir, m string) {
			write(t, filepath.Join(dir, "signing.key"), "x")
		}, "signing.key: error: a key file does not belong", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, m := scaffoldManifest(t)
			tc.change(t, dir, m)
			var log bytes.Buffer
			err := run([]string{"lint", dir}, &log)
			if !strings.Contains(log.String(), tc.want) {
				t.Fatalf("want %q in\n%s", tc.want, log.String())
			}
			if tc.warning {
				if err != nil || !strings.Contains(log.String(), "warning: ") {
					t.Fatalf("a warning must not fail without --strict: %v\n%s", err, log.String())
				}
				if err := run([]string{"lint", "--strict", dir}, &bytes.Buffer{}); err == nil {
					t.Fatal("--strict: the warning did not fail")
				}
			} else if err == nil {
				t.Fatalf("an error did not fail:\n%s", log.String())
			}
		})
	}
}

// TestLintClean: the manifest of a new plugin has no finding.
func TestLintClean(t *testing.T) {
	dir, _ := scaffoldManifest(t)
	var log bytes.Buffer
	if err := run([]string{"lint", "--strict", dir}, &log); err != nil || !strings.Contains(log.String(), "ok (0 warning(s))") {
		t.Fatalf("%v\n%s", err, log.String())
	}
}

// TestLintOwnLicense: with --license the plugin must have exactly that
// licence (the Pro plugins), and a permissive one is then refused.
func TestLintOwnLicense(t *testing.T) {
	dir, m := scaffoldManifest(t)
	write(t, filepath.Join(dir, "plugin.yaml"), strings.Replace(m, "license: Apache-2.0", "license: LicenseRef-Example-Pro", 1))
	if err := run([]string{"lint", "--strict", "--license", "LicenseRef-Example-Pro", dir}, &bytes.Buffer{}); err != nil {
		t.Fatalf("the named licence: %v", err)
	}
	if err := run([]string{"lint", "--strict", dir}, &bytes.Buffer{}); err == nil {
		t.Fatal("without --license the licence must be permissive")
	}
	write(t, filepath.Join(dir, "plugin.yaml"), m)
	var log bytes.Buffer
	if err := run([]string{"lint", "--license", "LicenseRef-Example-Pro", dir}, &log); err == nil || !strings.Contains(log.String(), `license "Apache-2.0" is not "LicenseRef-Example-Pro"`) {
		t.Fatalf("another licence than the named one: %v\n%s", err, log.String())
	}
}

// TestLintGo: code that is not formatted is named.
func TestLintGo(t *testing.T) {
	sdk, _ := filepath.Abs("../..")
	dir := filepath.Join(t.TempDir(), "p")
	if err := run([]string{"new", "--sdk", sdk, "acme.sheet", dir}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	prepare(t, dir)
	write(t, filepath.Join(dir, "extra.go"), "package main\nfunc   extra( )  {}\n")
	var log bytes.Buffer
	if err := run([]string{"lint", dir}, &log); err == nil || !strings.Contains(log.String(), "extra.go: error: not formatted") {
		t.Fatalf("%v\n%s", err, log.String())
	}
}
