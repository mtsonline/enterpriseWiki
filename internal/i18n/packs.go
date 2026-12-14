package i18n

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Language packs (decision of the project owner of 14.12.2026): the
// operator puts translation files into the folder locales of the data
// folder (storage.path); the wiki reads them at its start. They are not
// plugins: a plugin never changes the texts of the core or of others.

// maxPackBytes is the size of one pack file.
const maxPackBytes = 8 << 20

// packName is the name of a pack file: the language and the format.
var packName = regexp.MustCompile(`^([a-z]{2,3}(?:-[A-Za-z0-9]{1,8})?)\.(json|xlf|xliff|po)$`)

// Pack is a language pack read at the start.
type Pack struct {
	File    string `json:"file"`
	Lang    string `json:"lang"`
	Texts   int    `json:"texts"`   // texts taken
	Skipped int    `json:"skipped"` // keys the wiki does not know, and empty texts
}

// LoadPacks reads the language packs in dir (missing: none). Their texts
// count as shipped translations of their language and replace those of
// the program; translations made in the administration still come first.
// English is the reference of every translation and is never replaced. A
// file that cannot be read is skipped with a warning: the wiki starts
// with its own texts. Call it after every component registered its texts
// (only keys the wiki knows are taken).
func (s *Service) LoadPacks(dir string, log *slog.Logger) []Pack {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Warn("language packs not read", "dir", dir, "err", err)
		}
		return nil
	}
	var packs []Pack
	for _, e := range entries {
		m := packName.FindStringSubmatch(e.Name())
		switch {
		case e.IsDir():
			continue
		case m == nil:
			log.Warn("language pack skipped: the name is <language>.json, .xlf or .po", "file", e.Name())
			continue
		case m[1] == Reference:
			log.Warn("language pack skipped: English is the reference of every translation and is not replaced", "file", e.Name())
			continue
		}
		values, err := readPack(filepath.Join(dir, e.Name()), m[1], m[2])
		if err != nil {
			log.Warn("language pack skipped", "file", e.Name(), "err", err)
			continue
		}
		p := s.takePack(m[1], values)
		p.File = e.Name()
		packs = append(packs, p)
		log.Info("language pack read", "file", p.File, "lang", p.Lang, "texts", p.Texts, "skipped", p.Skipped)
	}
	sort.Slice(packs, func(i, j int) bool { return packs[i].File < packs[j].File })
	s.mu.Lock()
	s.packs = packs
	s.mu.Unlock()
	return packs
}

// readPack parses one pack file in the formats of the import.
func readPack(path, lang, ext string) (map[string]string, error) {
	st, err := os.Lstat(path)
	switch {
	case err != nil:
		return nil, err
	case !st.Mode().IsRegular():
		return nil, fmt.Errorf("not a file")
	case st.Size() > maxPackBytes:
		return nil, fmt.Errorf("larger than %d MB", maxPackBytes>>20)
	}
	data, err := os.ReadFile(path) // #nosec G304 -- a file of the operator's folder locales, name checked (packName)
	if err != nil {
		return nil, err
	}
	var values map[string]string
	switch ext {
	case "json":
		err = json.Unmarshal(data, &values)
	case "xlf", "xliff":
		values, err = parseXLIFF(lang, data)
	default:
		values, err = parsePO(data)
	}
	return values, err
}

// takePack puts the known, non-empty texts of a pack into the shipped
// texts of lang.
func (s *Service) takePack(lang string, values map[string]string) Pack {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := Pack{Lang: lang}
	if s.files[lang] == nil {
		s.files[lang] = map[string]string{}
	}
	for k, v := range values {
		if strings.TrimSpace(v) == "" || !s.knownKey(k) {
			p.Skipped++
			continue
		}
		s.files[lang][k] = v
		p.Texts++
	}
	s.cache = nil
	return p
}

// Packs are the language packs read at the start.
func (s *Service) Packs() []Pack {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]Pack(nil), s.packs...)
}
