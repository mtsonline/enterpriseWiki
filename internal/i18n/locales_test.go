package i18n

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/limits"
)

// The translations of the core and of all plugins: English and German have
// the same keys, and every permission and limit (expert setting) has its
// label in both languages.

func readLocale(t *testing.T, path string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(path) // #nosec G304 -- files of the repository
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]string{}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return m
}

// TestLocaleKeysOwned: a key has one text in all translations together. The
// texts of the core and of all plugins share one table in the browser, so a
// plugin that names a key of the core (or of another plugin) with another
// text changes that text everywhere (a template of the core was saved with
// the plugin's "Saved (version {version})").
func TestLocaleKeysOwned(t *testing.T) {
	dirs, _ := filepath.Glob("../../plugins/*/locales")
	dirs = append(dirs, "locales")
	for _, lang := range []string{"en", "de"} {
		seen := map[string]string{} // key: directory of its first text
		texts := map[string]string{}
		for _, dir := range dirs {
			for k, v := range readLocale(t, filepath.Join(dir, lang+".json")) {
				if first, ok := seen[k]; ok && texts[k] != v {
					t.Errorf("%s: the key %q has another text in %s and in %s", lang, k, first, dir)
					continue
				}
				seen[k], texts[k] = dir, v
			}
		}
	}
}

func TestLocaleParity(t *testing.T) {
	all := map[string]map[string]string{"en": {}, "de": {}}
	dirs, _ := filepath.Glob("../../plugins/*/locales")
	dirs = append(dirs, "locales")
	for _, dir := range dirs {
		en, de := readLocale(t, filepath.Join(dir, "en.json")), readLocale(t, filepath.Join(dir, "de.json"))
		var missing []string
		for k := range en {
			if _, ok := de[k]; !ok {
				missing = append(missing, "de:"+k)
			}
		}
		for k := range de {
			if _, ok := en[k]; !ok {
				missing = append(missing, "en:"+k)
			}
		}
		sort.Strings(missing)
		if len(missing) > 0 {
			t.Errorf("%s: missing translations %v", dir, missing)
		}
		for k, v := range en {
			all["en"][k] = v
		}
		for k, v := range de {
			all["de"][k] = v
		}
	}
	need := map[string]bool{}
	manifests, _ := filepath.Glob("../../plugins/*/plugin.json")
	for _, f := range manifests {
		raw, err := os.ReadFile(f) // #nosec G304 -- files of the repository
		if err != nil {
			t.Fatal(err)
		}
		var m struct {
			Permissions []struct{ Key string } `json:"permissions"`
			Limits      []limits.Def           `json:"limits"`
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for _, p := range m.Permissions {
			need["perm."+p.Key], need["perm."+p.Key+"_help"] = true, true
		}
		for _, d := range m.Limits {
			need["limit."+d.Key], need["limit."+d.Key+".help"], need["limits.group."+d.Group] = true, true, true
		}
	}
	for _, d := range limits.List() { // the limits of the core
		need["limit."+d.Key], need["limit."+d.Key+".help"], need["limits.group."+d.Group] = true, true, true
	}
	// keys written literally in the sources: t('key'), tr("key")
	call := regexp.MustCompile("\\b(?:tr|t)\\(\\s*['\"`]([a-z][a-zA-Z0-9_\\-]*(?:\\.[a-zA-Z0-9_\\-]+)+)['\"`]")
	for _, root := range []string{"../../web/src", "../../plugins", "../../internal"} {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				if d != nil && d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			ext := filepath.Ext(path)
			if (ext != ".ts" && ext != ".go") || strings.HasSuffix(path, "_test.go") || strings.Contains(path, ".test.") {
				return nil
			}
			raw, err := os.ReadFile(path) // #nosec G304 -- files of the repository
			if err != nil {
				return err
			}
			for _, m := range call.FindAllSubmatch(raw, -1) {
				k := string(m[1])
				if _, ok := all["en"][k+"_other"]; ok { // plural forms
					continue
				}
				need[k] = true
			}
			return nil
		})
	}
	for lang, keys := range all {
		for k := range need {
			if _, ok := keys[k]; !ok {
				t.Errorf("%s: no translation for %s", lang, k)
			}
		}
	}
}

// TestGermanFormal: German texts address the reader with "Sie" (CLAUDE.md,
// section 9), in the interface, the server's messages and the demo.
func TestGermanFormal(t *testing.T) {
	informal := regexp.MustCompile(`(?i)(^|[^{\pL])(du|dein|deine|deinen|deinem|deiner|deines|dich|dir)([^}\pL]|$)`)
	files, _ := filepath.Glob("../../plugins/*/locales/de.json")
	files = append(files, "locales/de.json", "../apperr/locales/de.json")
	for _, f := range files {
		for k, v := range readLocale(t, f) {
			if informal.MatchString(v) {
				t.Errorf("%s: %s addresses the reader with du: %q", f, k, v)
			}
		}
	}
	// the German texts of the demo (strings in the code)
	raw, err := os.ReadFile("../server/demo_content.go")
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(string(raw), "\n") {
		if informal.MatchString(line) {
			t.Errorf("demo_content.go:%d addresses the reader with du: %q", i+1, strings.TrimSpace(line))
		}
	}
}

// TestHelpExplanations: the explanations that a person can hide
// (web/src/core/helptexts.ts) exist in both languages.
func TestHelpExplanations(t *testing.T) {
	raw, err := os.ReadFile("../../web/src/core/helptexts.ts")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	start := strings.Index(src, "HIDE_HELP_KEYS = [")
	end := strings.Index(src[start:], "];")
	if start < 0 || end < 0 {
		t.Fatal("HIDE_HELP_KEYS not found")
	}
	keys := regexp.MustCompile(`'([a-z0-9_.]+)'`).FindAllStringSubmatch(src[start:start+end], -1)
	if len(keys) < 100 {
		t.Fatalf("only %d keys", len(keys))
	}
	for _, lang := range []string{"en", "de"} {
		all := map[string]string{}
		files, _ := filepath.Glob("../../plugins/*/locales/" + lang + ".json")
		for _, f := range append(files, "locales/"+lang+".json") {
			for k, v := range readLocale(t, f) {
				all[k] = v
			}
		}
		for _, k := range keys {
			if _, ok := all[k[1]]; !ok {
				t.Errorf("%s: explanation %s has no text", lang, k[1])
			}
		}
	}
}
