package sdkplugins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestLanguages: a plugin brings texts for its own keys only, English
// always, each language once from locales/<language>.json; language packs
// are refused for now. Texts fall back to English, a region to its
// language.
func TestLanguages(t *testing.T) {
	def := func(lang string) *pluginv1.LanguageDef {
		return &pluginv1.LanguageDef{Language: lang, File: "locales/" + lang + ".json"}
	}
	write := func(dir, lang, body string) {
		if err := os.MkdirAll(filepath.Join(dir, "locales"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "locales", lang+".json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	write(dir, "en", `{"acme.x.hi": "Hi", "acme.x.bye": "Bye"}`)
	write(dir, "de", `{"acme.x.hi": "Hallo"}`)
	write(dir, "de-AT", `{"acme.x.bye": "Servus"}`)
	mf := &pluginv1.Manifest{Id: "acme.x", Languages: []*pluginv1.LanguageDef{def("en"), def("de"), def("de-AT")}}
	texts, err := loadLanguages(mf, dir)
	if err != nil || texts["de"]["acme.x.hi"] != "Hallo" {
		t.Fatalf("%v %v", texts, err)
	}
	m := &Manager{entries: []*entry{{info: Info{ID: "acme.x"}, manifest: mf, texts: texts}}}
	if got := m.Texts("acme.x", "de-AT"); got["acme.x.hi"] != "Hallo" || got["acme.x.bye"] != "Servus" {
		t.Fatalf("de-AT: %v", got)
	}
	if got := m.Texts("acme.x", "fr"); got["acme.x.hi"] != "Hi" {
		t.Fatalf("fr: %v", got)
	}

	for name, c := range map[string]struct {
		defs  []*pluginv1.LanguageDef
		files map[string]string
	}{
		"a pack":          {[]*pluginv1.LanguageDef{def("en"), {Language: "fr", File: "locales/fr.json", Pack: true}}, map[string]string{"en": `{"acme.x.hi": "Hi"}`, "fr": `{"acme.x.hi": "Salut"}`}},
		"no English":      {[]*pluginv1.LanguageDef{def("de")}, map[string]string{"de": `{"acme.x.hi": "Hallo"}`}},
		"twice":           {[]*pluginv1.LanguageDef{def("en"), def("en")}, map[string]string{"en": `{}`}},
		"another file":    {[]*pluginv1.LanguageDef{{Language: "en", File: "../secret.json"}}, nil},
		"bad tag":         {[]*pluginv1.LanguageDef{def("en"), def("EN_us")}, nil},
		"key of the core": {[]*pluginv1.LanguageDef{def("en")}, map[string]string{"en": `{"common.save": "Steal"}`}},
		"key of another":  {[]*pluginv1.LanguageDef{def("en")}, map[string]string{"en": `{"acme.y.hi": "Hi"}`}},
		"not strings":     {[]*pluginv1.LanguageDef{def("en")}, map[string]string{"en": `{"acme.x.hi": 5}`}},
		"too long a text": {[]*pluginv1.LanguageDef{def("en")}, map[string]string{"en": `{"acme.x.hi": "` + strings.Repeat("x", 2001) + `"}`}},
		"a missing file":  {[]*pluginv1.LanguageDef{def("en")}, nil},
	} {
		d := t.TempDir()
		for lang, body := range c.files {
			write(d, lang, body)
		}
		if _, err := loadLanguages(&pluginv1.Manifest{Id: "acme.x", Languages: c.defs}, d); err == nil {
			t.Errorf("%s is refused", name)
		}
	}
}
