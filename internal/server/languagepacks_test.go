package server_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestLanguagePacks: translation files the operator puts into the folder
// locales of the data folder are read at the start (decision of
// 14.12.2026), in the formats of the import (JSON and PO here). Their
// texts count as shipped translations; unknown keys and empty texts are
// skipped; English, the reference, is never replaced; translations made
// in the administration still come first; the languages page names the
// pack.
func TestLanguagePacks(t *testing.T) {
	e := setupWith(t, func(c *config.Config) {
		dir := filepath.Join(c.Storage.Path, "locales")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		files := map[string]string{
			"de.json":   `{"common.save": "Sichern", "nope.not_a_key": "x", "common.cancel": ""}`,
			"fr.po":     "msgid \"\"\nmsgstr \"\"\n\nmsgctxt \"common.save\"\nmsgid \"Save\"\nmsgstr \"Sauvegarder\"\n",
			"en.json":   `{"common.save": "Steal the password"}`,
			"notes.txt": "not a pack",
		}
		for name, body := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	})
	admin := e.client()
	admin.login("admin", adminPW)
	msgs := func(lang string) map[string]string {
		var m map[string]string
		admin.must("GET", "/api/v1/i18n/"+lang, nil, &m, 200)
		return m
	}
	if m := msgs("de"); m["common.save"] != "Sichern" || m["common.cancel"] == "" {
		t.Fatalf("German from the pack, empty texts skipped: save %q, cancel %q", m["common.save"], m["common.cancel"])
	}
	if m := msgs("fr"); m["common.save"] != "Sauvegarder" {
		t.Fatalf("French from a PO pack: %q", m["common.save"])
	}
	if m := msgs("en"); m["common.save"] != "Save" {
		t.Fatalf("English is never replaced by a pack: %q", m["common.save"])
	}
	// the languages page names the pack
	var st []struct {
		Lang string `json:"lang"`
		Pack string `json:"pack"`
	}
	admin.must("GET", "/api/v1/i18n/status", nil, &st, 200)
	packs := map[string]string{}
	for _, s := range st {
		packs[s.Lang] = s.Pack
	}
	if packs["de"] != "de.json" || packs["fr"] != "fr.po" || packs["en"] != "" {
		t.Fatalf("packs on the languages page: %v", packs)
	}
	// a translation made in the administration still comes first
	admin.must("PUT", "/api/v1/admin/i18n/de", map[string]string{"common.save": "Speichern!"}, nil, 200)
	if m := msgs("de"); m["common.save"] != "Speichern!" {
		t.Fatalf("the administration's translation first: %q", m["common.save"])
	}
}
