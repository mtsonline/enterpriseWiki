package app_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	_ "github.com/mtsonline/enterprisewiki/internal/app" // kinds of the core
	"github.com/mtsonline/enterprisewiki/internal/mail"
	_ "github.com/mtsonline/enterprisewiki/plugins/all" // kinds of the core plugins
)

// Every kind of notification has its name and its help in German and
// English: the profile shows them as the switches of the e-mails
// (regression: the kind of exports of SDK plugins showed its raw key).
func TestNotificationKindTexts(t *testing.T) {
	files, err := filepath.Glob("../../plugins/*/locales/*.json")
	if err != nil {
		t.Fatal(err)
	}
	texts := map[string]map[string]string{"en": {}, "de": {}}
	for _, f := range append(files, "../i18n/locales/en.json", "../i18n/locales/de.json") {
		lang := filepath.Base(f[:len(f)-len(".json")])
		if texts[lang] == nil {
			continue
		}
		b, err := os.ReadFile(f) // #nosec G304 -- files of the repository
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]string{}
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for k, v := range m {
			texts[lang][k] = v
		}
	}
	labels, own := mail.KindLabels(), mail.KindTexts()
	for _, kind := range mail.NotificationKinds() {
		if own[kind] != nil {
			continue // a kind of an SDK plugin, named in its manifest
		}
		keys := []string{"notify." + kind, "notify." + kind + "_help"}
		if l := labels[kind]; l != "" {
			keys = []string{l} // its own label, shown without a help
		}
		for lang, m := range texts {
			for _, k := range keys {
				if m[k] == "" {
					t.Errorf("%s: kind %s has no text %q", lang, kind, k)
				}
			}
		}
	}
}
