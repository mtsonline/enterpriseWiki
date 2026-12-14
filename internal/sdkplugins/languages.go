package sdkplugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Limits of the texts a plugin brings (manifest: languages).
const (
	maxLanguages    = 50
	maxLocaleBytes  = 256 << 10 // one file
	maxLocaleKeys   = 2000      // keys of one file
	maxLocaleText   = 2000      // characters of one text
	localeReference = "en"      // every plugin with texts brings English: the fallback
)

var languageTag = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{1,8})?$`)

// checkLanguageDefs checks the languages of the manifest without reading
// the files (also for a package before it is installed): each language
// once, its file locales/<language>.json (where packages keep texts),
// English among them, and no language packs: a pack would change the
// texts of the core and of other plugins, which a plugin never does
// (decision of 14.12.2026); packs go into the folder locales of the data
// folder.
func checkLanguageDefs(mf *pluginv1.Manifest) error {
	defs := mf.GetLanguages()
	if len(defs) == 0 {
		return nil
	}
	if len(defs) > maxLanguages {
		return fmt.Errorf("languages: at most %d", maxLanguages)
	}
	seen := map[string]bool{}
	for _, d := range defs {
		lang := d.GetLanguage()
		switch {
		case d.GetPack():
			return fmt.Errorf("languages: %s is a language pack; plugins bring only their own texts, language packs go into the folder locales of the wiki's data folder", lang)
		case !languageTag.MatchString(lang):
			return fmt.Errorf("languages: %q is not a language tag", lang)
		case seen[lang]:
			return fmt.Errorf("languages: %s is listed twice", lang)
		case d.GetFile() != "locales/"+lang+".json":
			return fmt.Errorf("languages: the texts of %s are in locales/%s.json", lang, lang)
		}
		seen[lang] = true
	}
	if !seen[localeReference] {
		return errors.New("languages: the plugin's texts in English (locales/en.json) are required, as the fallback")
	}
	return nil
}

// loadLanguages reads the texts of the plugin from the directory of its
// manifest: only the plugin's own keys ("<plugin-id>.…"), plain strings,
// within the limits. Returns the texts by language.
func loadLanguages(mf *pluginv1.Manifest, dir string) (map[string]map[string]string, error) {
	if err := checkLanguageDefs(mf); err != nil {
		return nil, err
	}
	out := map[string]map[string]string{}
	prefix := mf.GetId() + "."
	for _, d := range mf.GetLanguages() {
		// built from the checked language tag, not from the manifest's text:
		// always locales/<tag>.json below the plugin's own directory
		path := filepath.Join(dir, "locales", d.GetLanguage()+".json")
		st, err := os.Lstat(path) // #nosec G703 -- a checked language tag (languageTag) below the plugin's directory
		switch {
		case err != nil:
			return nil, fmt.Errorf("languages: %s: %w", d.GetFile(), err)
		case !st.Mode().IsRegular():
			return nil, fmt.Errorf("languages: %s is not a file", d.GetFile())
		case st.Size() > maxLocaleBytes:
			return nil, fmt.Errorf("languages: %s is larger than %d KB", d.GetFile(), maxLocaleBytes>>10)
		}
		raw, err := os.ReadFile(path) // #nosec G304 G703 -- a checked language tag (languageTag) below the plugin's directory, a regular file
		if err != nil {
			return nil, fmt.Errorf("languages: %s: %w", d.GetFile(), err)
		}
		texts := map[string]string{}
		if err := json.Unmarshal(raw, &texts); err != nil {
			return nil, fmt.Errorf("languages: %s is not an object of keys and texts", d.GetFile())
		}
		if len(texts) > maxLocaleKeys {
			return nil, fmt.Errorf("languages: %s has more than %d texts", d.GetFile(), maxLocaleKeys)
		}
		for k, v := range texts {
			switch {
			case !strings.HasPrefix(k, prefix) || len(k) > 200:
				return nil, fmt.Errorf("languages: %s: the key %q is not one of the plugin (%s…)", d.GetFile(), k, prefix)
			case len([]rune(v)) > maxLocaleText:
				return nil, fmt.Errorf("languages: %s: the text of %s is longer than %d characters", d.GetFile(), k, maxLocaleText)
			}
		}
		out[d.GetLanguage()] = texts
	}
	return out, nil
}

// Texts are the plugin's own texts in lang, with English for what lang
// lacks (a language with a region, "de-AT", first falls back to "de").
// Nil: the plugin brings no texts.
func (m *Manager) Texts(id, lang string) map[string]string {
	e := m.entry(id)
	if e == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if e.texts == nil {
		return nil
	}
	out := maps.Clone(e.texts[localeReference])
	if base, _, ok := strings.Cut(lang, "-"); ok {
		maps.Copy(out, e.texts[base])
	}
	maps.Copy(out, e.texts[lang])
	return out
}
